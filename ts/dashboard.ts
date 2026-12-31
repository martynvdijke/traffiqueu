import { api, apiErrorMessage, ApiError } from './api';
import { renderChart, type ChartPoint } from './chart';
import type {
    Config,
    DashboardData,
    DashboardStatus,
    Direction,
    PairAggregate,
    PairSummary,
    Run,
    RunNowResponse,
    RunStatus,
    RunTrigger,
    SeriesPoint,
} from './types';
import {
    addDaysISO,
    clearAlert,
    durationAria,
    escapeHtml,
    formatDateTime,
    formatDayLong,
    formatDayShort,
    formatDuration,
    formatTimeOnly,
    isValidISODate,
    qs,
    requireEl,
    showAlert,
    showToast,
    todayInTimeZone,
} from './ui';

interface PivotRow {
    date: string;
    morning: SeriesPoint | null;
    evening: SeriesPoint | null;
}

const DIRECTION_LABEL: Record<Direction, string> = {
    morning: 'Morning',
    evening: 'Evening',
};

const STATUS_LABEL: Record<RunStatus, string> = {
    running: 'Running',
    ok: 'OK',
    partial: 'Partial',
    failed: 'Failed',
};

const TRIGGER_LABEL: Record<RunTrigger, string> = {
    manual: 'Manual',
    schedule: 'Schedule',
};

function triggerLabel(trigger: RunTrigger | string | null | undefined): string | null {
    if (trigger === 'manual' || trigger === 'schedule') return TRIGGER_LABEL[trigger];
    return null;
}

function pairKey(originIndex: number, destinationIndex: number): string {
    return `${originIndex}-${destinationIndex}`;
}

interface DeltaInfo {
    text: string;
    tone: 'none' | 'slower' | 'faster' | 'neutral';
}

function dayNumber(dateStr: string): number {
    const ms = Date.parse(`${dateStr}T00:00:00Z`);
    if (!Number.isFinite(ms)) return NaN;
    return Math.round(ms / 86400000);
}

/**
 * Compares the latest non-null daily average for a direction against the
 * average of that direction's non-null daily averages from the previous seven
 * calendar days. Positive percentages mean slower driving (worse traffic).
 */
function computeDelta(series: SeriesPoint[], direction: Direction): DeltaInfo {
    const points = series.filter(
        (p) =>
            p.direction === direction &&
            p.avg_duration_seconds !== null &&
            p.avg_duration_seconds !== undefined &&
            Number.isFinite(p.avg_duration_seconds),
    );
    if (points.length === 0) return { text: 'Not enough history', tone: 'none' };

    let latest = points[0];
    for (const point of points) {
        if (point.date > latest.date) latest = point;
    }
    const latestDay = dayNumber(latest.date);
    const latestAvg = latest.avg_duration_seconds as number;
    if (!Number.isFinite(latestDay)) return { text: 'Not enough history', tone: 'none' };

    const baseline = points.filter((p) => {
        if (p.date >= latest.date) return false;
        const diff = latestDay - dayNumber(p.date);
        return Number.isFinite(diff) && diff >= 1 && diff <= 7;
    });
    if (baseline.length === 0) return { text: 'Not enough history', tone: 'none' };

    const baselineAvg =
        baseline.reduce((sum, p) => sum + (p.avg_duration_seconds as number), 0) / baseline.length;
    if (!Number.isFinite(baselineAvg) || baselineAvg <= 0) {
        return { text: 'Not enough history', tone: 'none' };
    }

    const pct = ((latestAvg - baselineAvg) / baselineAvg) * 100;
    const rounded = Math.round(pct);
    const latestText = formatDuration(latestAvg);
    if (rounded === 0) {
        return { text: `Latest ${latestText} · in line with prior 7-day avg`, tone: 'neutral' };
    }
    if (rounded > 0) {
        return { text: `Latest ${latestText} · ${Math.abs(rounded)}% slower than prior 7-day avg`, tone: 'slower' };
    }
    return { text: `Latest ${latestText} · ${Math.abs(rounded)}% faster than prior 7-day avg`, tone: 'faster' };
}

function setText(selector: string, text: string): void {
    const el = qs(selector);
    if (el) el.textContent = text;
}

function pivotSeries(series: SeriesPoint[]): PivotRow[] {
    const byDate = new Map<string, PivotRow>();
    for (const point of series) {
        let row = byDate.get(point.date);
        if (!row) {
            row = { date: point.date, morning: null, evening: null };
            byDate.set(point.date, row);
        }
        if (point.direction === 'morning') row.morning = point;
        else if (point.direction === 'evening') row.evening = point;
    }
    return Array.from(byDate.values()).sort((a, b) => a.date.localeCompare(b.date));
}

/**
 * The backend only reports pairs that have measurements. Before any run has
 * happened we still show the config's canonical origin→destination pairs with
 * zero counts, so the page explains what will be measured.
 */
function effectivePairs(res: DashboardData): PairSummary[] {
    const pairs = Array.isArray(res.pairs) ? res.pairs : [];
    if (pairs.length > 0) return pairs;
    const cfg = res.config;
    if (!cfg) return [];
    const origins = Array.isArray(cfg.origins) ? cfg.origins : [];
    const destinations = Array.isArray(cfg.destinations) ? cfg.destinations : [];
    if (origins.length === 0 || destinations.length === 0) return [];
    const emptyAggregate: PairAggregate = { avg_duration_seconds: null, ok_count: 0, failed_count: 0 };
    const out: PairSummary[] = [];
    origins.forEach((origin, originIndex) => {
        destinations.forEach((destination, destinationIndex) => {
            out.push({
                origin_index: originIndex,
                destination_index: destinationIndex,
                origin_label: origin.label,
                destination_label: destination.label,
                morning: { ...emptyAggregate },
                evening: { ...emptyAggregate },
            });
        });
    });
    return out;
}

function toChartPoints(rows: PivotRow[]): ChartPoint[] {
    return rows.map((row) => ({
        label: formatDayShort(row.date),
        title: formatDayLong(row.date),
        morning: row.morning?.avg_duration_seconds ?? null,
        evening: row.evening?.avg_duration_seconds ?? null,
    }));
}

export function initDashboard(): void {
    const loadingEl = requireEl('#dashboard-loading');
    const errorEl = requireEl('#dashboard-error');
    const emptyEl = requireEl('#dashboard-empty');
    const mainEl = requireEl('#dashboard-main');

    const configSelect = requireEl<HTMLSelectElement>('#config-select');
    const fromInput = requireEl<HTMLInputElement>('#range-from');
    const toInput = requireEl<HTMLInputElement>('#range-to');
    const applyBtn = qs<HTMLButtonElement>('#apply-range');
    const rangeNote = requireEl('#range-note');
    const editLink = qs<HTMLAnchorElement>('#edit-config-link');
    const exportRaw = qs<HTMLAnchorElement>('#export-raw');
    const exportSummary = qs<HTMLAnchorElement>('#export-summary');
    const exportNote = qs('#export-note');
    const runNowBtn = qs<HTMLButtonElement>('#run-now');
    const statusStrip = qs('#status-strip');
    const statusApi = qs('#status-api');
    const statusLast = qs('#status-last');
    const statusNext = qs('#status-next');
    const statusHint = qs('#status-hint');
    const mainChart = requireEl<HTMLElement>('#main-chart');
    const mainTable = requireEl('#main-chart-table');
    const pairsList = requireEl('#pairs-list');
    const pairsEmpty = qs('#pairs-empty');
    const pairTitle = qs('#pair-title');
    const pairSub = qs('#pair-sub');
    const pairChart = requireEl<HTMLElement>('#pair-chart');
    const pairTableWrap = qs('#pair-table-wrap');
    const pairTable = qs('#pair-table');
    const runsTable = requireEl('#runs-table');
    const runsEmpty = qs('#runs-empty');
    const failedCard = qs('#stat-failed-card');
    const presetButtons = Array.from(document.querySelectorAll<HTMLButtonElement>('[data-range]'));

    let configs: Config[] = [];
    let currentConfigId = 0;
    let currentFrom = '';
    let currentTo = '';
    let data: DashboardData | null = null;
    let selectedPairKey: string | null = null;
    let autoSelectPair = true;
    let requestSeq = 0;

    function activeTimezone(): string {
        if (data?.range?.timezone) return data.range.timezone;
        const cfg = configs.find((c) => c.id === currentConfigId);
        return cfg?.timezone || 'Europe/Amsterdam';
    }

    function syncUrl(): void {
        const params = new URLSearchParams();
        if (currentConfigId > 0) params.set('config', String(currentConfigId));
        if (currentFrom) params.set('from', currentFrom);
        if (currentTo) params.set('to', currentTo);
        const query = params.toString();
        window.history.replaceState(null, '', query ? `${window.location.pathname}?${query}` : window.location.pathname);
    }

    function syncPresetButtons(): void {
        const today = todayInTimeZone(activeTimezone());
        let matched: string | null = null;
        if (!currentFrom && !currentTo) {
            matched = 'all';
        } else if (currentFrom === today && currentTo === today) {
            matched = 'today';
        } else if (currentTo === today) {
            for (const days of [7, 30, 90]) {
                if (currentFrom === addDaysISO(today, -(days - 1))) {
                    matched = String(days);
                    break;
                }
            }
        }
        presetButtons.forEach((btn) => {
            const active = btn.dataset.range === matched;
            btn.classList.toggle('active', active);
            btn.setAttribute('aria-pressed', active ? 'true' : 'false');
        });
    }

    function populateConfigSelect(): void {
        configSelect.innerHTML = configs
            .map((c) => `<option value="${c.id}">${escapeHtml(c.name)}${c.enabled ? '' : ' (paused)'}</option>`)
            .join('');
        if (currentConfigId > 0) configSelect.value = String(currentConfigId);
    }

    function applyPreset(days: string, reload = true): void {
        if (days === 'all') {
            currentFrom = '';
            currentTo = '';
        } else if (days === 'today') {
            const today = todayInTimeZone(activeTimezone());
            currentFrom = today;
            currentTo = today;
        } else {
            const count = Number(days) || 30;
            const today = todayInTimeZone(activeTimezone());
            currentTo = today;
            currentFrom = addDaysISO(today, -(count - 1));
        }
        fromInput.value = currentFrom;
        toInput.value = currentTo;
        syncPresetButtons();
        if (reload) void loadDashboard();
    }

    function renderStatus(res: DashboardData, cfg: Config | null): void {
        const status: DashboardStatus | undefined = res.status;
        if (!status || !statusStrip) {
            statusStrip?.classList.add('d-none');
            return;
        }
        statusStrip.classList.remove('d-none');
        const tz = res.range?.timezone || cfg?.timezone || 'Europe/Amsterdam';

        if (statusApi) {
            const configured = Boolean(status.google_api_configured);
            statusApi.textContent = configured ? 'Google API key configured' : 'Google API key not configured';
            statusApi.className = `status-value status-api ${configured ? 'is-ok' : 'is-warn'}`;
        }

        if (statusLast) {
            const run = status.last_run;
            if (!run) {
                statusLast.textContent = 'No runs yet';
            } else {
                const dir: Direction = run.direction === 'evening' ? 'evening' : 'morning';
                const runStatus: RunStatus = run.status in STATUS_LABEL ? run.status : 'ok';
                const icon = dir === 'morning' ? 'fa-sun' : 'fa-moon';
                const trigger = triggerLabel(run.trigger);
                const parts = [
                    `<span class="dir-badge ${dir}"><i class="fa-solid ${icon}" aria-hidden="true"></i>${DIRECTION_LABEL[dir]}</span>`,
                    `<span class="status-badge status-${runStatus}">${STATUS_LABEL[runStatus]}</span>`,
                ];
                if (trigger) parts.push(`<span class="trigger-tag">${trigger}</span>`);
                parts.push(`<span class="mono">${escapeHtml(formatDateTime(run.scheduled_at, tz))}</span>`);
                if (run.error) parts.push(`<span class="run-error">${escapeHtml(run.error)}</span>`);
                statusLast.innerHTML = parts.join('');
            }
        }

        if (statusNext) {
            const next = status.next_run;
            if (cfg && !cfg.enabled) {
                statusNext.innerHTML = '<span class="status-badge status-muted">Paused</span><span class="muted-dash">Enable this config to resume scheduled runs.</span>';
            } else if (!next) {
                statusNext.textContent = 'No upcoming weekday slot';
            } else {
                const dir: Direction = next.direction === 'evening' ? 'evening' : 'morning';
                const icon = dir === 'morning' ? 'fa-sun' : 'fa-moon';
                const when = formatDateTime(next.scheduled_at, tz);
                statusNext.innerHTML = `<span class="dir-badge ${dir}"><i class="fa-solid ${icon}" aria-hidden="true"></i>${DIRECTION_LABEL[dir]}</span><span class="mono" title="${escapeHtml(next.local_date)}">${escapeHtml(when)}</span>`;
            }
        }

        if (statusHint) {
            if (!cfg) {
                statusHint.textContent = 'No config yet — create a config to schedule morning and evening measurements.';
                statusHint.classList.remove('d-none');
            } else {
                statusHint.textContent = '';
                statusHint.classList.add('d-none');
            }
        }
    }

    async function loadStatusOnly(): Promise<void> {
        try {
            const res = await api<DashboardData>('/api/dashboard');
            renderStatus(res, null);
        } catch {
            statusStrip?.classList.add('d-none');
        }
    }

    function syncExportLinks(): void {
        const cfg = data?.config ?? configs.find((c) => c.id === currentConfigId) ?? null;
        if (!cfg) return;
        const pair =
            data && selectedPairKey
                ? effectivePairs(data).find((p) => pairKey(p.origin_index, p.destination_index) === selectedPairKey) ?? null
                : null;
        const params = new URLSearchParams();
        params.set('config_id', String(cfg.id));
        if (currentFrom) params.set('from', currentFrom);
        if (currentTo) params.set('to', currentTo);
        if (pair) {
            params.set('origin_index', String(pair.origin_index));
            params.set('destination_index', String(pair.destination_index));
        }
        const query = params.toString();
        const suffix = pair ? ' (selected pair)' : '';
        if (exportRaw) {
            exportRaw.href = `/api/export/raw.csv?${query}`;
            exportRaw.setAttribute('aria-label', `Export raw CSV${suffix}`);
            exportRaw.title = `Export raw CSV${suffix}`;
        }
        if (exportSummary) {
            exportSummary.href = `/api/export/summary.csv?${query}`;
            exportSummary.setAttribute('aria-label', `Export summary CSV${suffix}`);
            exportSummary.title = `Export summary CSV${suffix}`;
        }
        if (exportNote) {
            if (pair) {
                exportNote.textContent = `CSV exports are filtered to the selected pair: ${pair.origin_label} → ${pair.destination_label}.`;
                exportNote.classList.remove('d-none');
            } else {
                exportNote.textContent = '';
                exportNote.classList.add('d-none');
            }
        }
    }

    async function loadConfigsAndInit(): Promise<void> {
        loadingEl.classList.remove('d-none');
        mainEl.classList.add('d-none');
        emptyEl.classList.add('d-none');
        clearAlert(errorEl);
        configs = [];
        data = null;
        selectedPairKey = null;
        autoSelectPair = true;

        try {
            const res = await api<{ configs: Config[] }>('/api/configs');
            configs = Array.isArray(res.configs) ? res.configs : [];
        } catch (err) {
            loadingEl.classList.add('d-none');
            showAlert(errorEl, apiErrorMessage(err), 'danger');
            return;
        }
        loadingEl.classList.add('d-none');

        if (configs.length === 0) {
            emptyEl.classList.remove('d-none');
            await loadStatusOnly();
            return;
        }

        mainEl.classList.remove('d-none');
        const params = new URLSearchParams(window.location.search);
        const urlConfig = Number(params.get('config') ?? '');
        currentConfigId = configs.some((c) => c.id === urlConfig) ? urlConfig : configs[0].id;
        populateConfigSelect();

        const urlFrom = params.get('from') ?? '';
        const urlTo = params.get('to') ?? '';
        const validFrom = isValidISODate(urlFrom);
        const validTo = isValidISODate(urlTo);
        if (validFrom && validTo && urlFrom <= urlTo) {
            currentFrom = urlFrom;
            currentTo = urlTo;
        } else if (validFrom || validTo) {
            currentFrom = validFrom ? urlFrom : '';
            currentTo = validTo ? urlTo : '';
        } else {
            applyPreset('30', false);
        }
        fromInput.value = currentFrom;
        toInput.value = currentTo;
        syncPresetButtons();
        await loadDashboard();
    }

    async function loadDashboard(): Promise<void> {
        const seq = ++requestSeq;
        clearAlert(errorEl);
        mainEl.classList.add('is-loading');
        mainEl.setAttribute('aria-busy', 'true');

        const params = new URLSearchParams();
        params.set('config_id', String(currentConfigId));
        if (currentFrom) params.set('from', currentFrom);
        if (currentTo) params.set('to', currentTo);

        try {
            const res = await api<DashboardData>(`/api/dashboard?${params.toString()}`);
            if (seq !== requestSeq) return;
            if (!res.config) {
                await loadConfigsAndInit();
                return;
            }
            data = res;
            if (res.config.id && res.config.id !== currentConfigId) {
                currentConfigId = res.config.id;
                configSelect.value = String(currentConfigId);
            }
            syncUrl();
            render(res);
        } catch (err) {
            if (seq !== requestSeq) return;
            showAlert(errorEl, apiErrorMessage(err), 'danger');
        } finally {
            if (seq === requestSeq) {
                mainEl.classList.remove('is-loading');
                mainEl.removeAttribute('aria-busy');
            }
        }
    }

    function render(res: DashboardData): void {
        const cfg = res.config;
        if (!cfg) return;
        const tz = res.range?.timezone || cfg.timezone || 'Europe/Amsterdam';

        if (editLink) editLink.href = `/configs/${cfg.id}/edit`;
        if (configSelect.value !== String(cfg.id)) configSelect.value = String(cfg.id);
        renderStatus(res, cfg);

        const shownFrom = res.range?.from || currentFrom;
        const shownTo = res.range?.to || currentTo;
        if (shownFrom && shownTo) {
            rangeNote.textContent = `Showing ${shownFrom} → ${shownTo} · ${cfg.name} · ${tz}`;
        } else {
            rangeNote.textContent = `Showing all available measurements · ${cfg.name} · ${tz}`;
        }

        // Summary cards
        const summary = res.summary;
        const total = summary?.total_measurements ?? 0;
        const ok = summary?.ok_measurements ?? 0;
        const failed = summary?.failed_measurements ?? 0;
        const days = new Set((res.series ?? []).map((p) => p.date)).size;

        setText('#stat-total', String(total));
        setText('#stat-ok', String(ok));
        setText('#stat-failed', String(failed));
        setText('#stat-morning', formatDuration(summary?.avg_morning_seconds));
        setText('#stat-evening', formatDuration(summary?.avg_evening_seconds));

        setText('#stat-total-meta', days > 0 ? `across ${days} measurement ${days === 1 ? 'day' : 'days'}` : 'recorded in this range');
        setText('#stat-ok-meta', total > 0 ? `${Math.round((ok / total) * 100)}% success rate` : 'completed routes');
        setText('#stat-failed-meta', failed > 0 ? 'see recent runs for details' : 'no failures in this range');
        failedCard?.classList.toggle('is-alert', failed > 0);

        const morningValue = qs('#stat-morning');
        const eveningValue = qs('#stat-evening');
        if (morningValue) {
            morningValue.setAttribute('aria-label', `Average morning trip time: ${durationAria(summary?.avg_morning_seconds)}`);
            morningValue.setAttribute('title', `Average morning trip time: ${durationAria(summary?.avg_morning_seconds)}`);
        }
        if (eveningValue) {
            eveningValue.setAttribute('aria-label', `Average evening trip time: ${durationAria(summary?.avg_evening_seconds)}`);
            eveningValue.setAttribute('title', `Average evening trip time: ${durationAria(summary?.avg_evening_seconds)}`);
        }

        const morningDelta = computeDelta(res.series ?? [], 'morning');
        const eveningDelta = computeDelta(res.series ?? [], 'evening');
        const morningDeltaEl = qs('#delta-morning');
        const eveningDeltaEl = qs('#delta-evening');
        if (morningDeltaEl) {
            morningDeltaEl.textContent = morningDelta.text;
            morningDeltaEl.className = `metric-delta is-${morningDelta.tone}`;
        }
        if (eveningDeltaEl) {
            eveningDeltaEl.textContent = eveningDelta.text;
            eveningDeltaEl.className = `metric-delta is-${eveningDelta.tone}`;
        }

        // Main chart
        const rows = pivotSeries(res.series ?? []);
        renderChart(mainChart, toChartPoints(rows), {
            ariaLabel: `Average trip time by day across ${rows.length} ${rows.length === 1 ? 'day' : 'days'}. Morning average ${durationAria(summary?.avg_morning_seconds)}, evening average ${durationAria(summary?.avg_evening_seconds)}.`,
            emptyMessage: 'No measurements in this range yet. Data appears here after a scheduled morning or evening run completes.',
        });

        if (rows.length === 0) {
            mainTable.innerHTML = '<tr><td colspan="4" class="text-center muted-dash py-3">No measurements in this range.</td></tr>';
        } else {
            mainTable.innerHTML = rows
                .map((row) => {
                    const okCount = (row.morning?.ok_count ?? 0) + (row.evening?.ok_count ?? 0);
                    const failCount = (row.morning?.failed_count ?? 0) + (row.evening?.failed_count ?? 0);
                    return `<tr>
                        <td><span class="mono">${escapeHtml(row.date)}</span></td>
                        <td><span class="mono">${formatDuration(row.morning?.avg_duration_seconds ?? null)}</span></td>
                        <td><span class="mono">${formatDuration(row.evening?.avg_duration_seconds ?? null)}</span></td>
                        <td><span class="mono">${okCount} / ${failCount}</span></td>
                    </tr>`;
                })
                .join('');
        }

        // Pairs list
        const pairs = effectivePairs(res);
        if (pairs.length === 0) {
            pairsList.innerHTML = '';
            pairsEmpty?.classList.remove('d-none');
            selectedPairKey = null;
        } else {
            pairsEmpty?.classList.add('d-none');
            pairsList.innerHTML = pairs
                .map((p) => {
                    const key = pairKey(p.origin_index, p.destination_index);
                    return `<button type="button" class="pair-card" data-pair="${key}" aria-pressed="false">
                        <span class="pair-route"><i class="fa-solid fa-route" aria-hidden="true"></i><span>${escapeHtml(p.origin_label)} → ${escapeHtml(p.destination_label)}</span></span>
                        <span class="pair-metrics">
                            <span class="pair-metric morning"><span class="tag">AM</span>${formatDuration(p.morning?.avg_duration_seconds ?? null)}</span>
                            <span class="pair-metric evening"><span class="tag">PM</span>${formatDuration(p.evening?.avg_duration_seconds ?? null)}</span>
                        </span>
                        <span class="pair-count">${p.morning?.ok_count ?? 0} ok · ${p.morning?.failed_count ?? 0} failed AM · ${p.evening?.ok_count ?? 0} ok · ${p.evening?.failed_count ?? 0} failed PM</span>
                    </button>`;
                })
                .join('');
            const stillExists = Boolean(
                selectedPairKey && pairs.some((p) => pairKey(p.origin_index, p.destination_index) === selectedPairKey),
            );
            if (!stillExists) {
                selectedPairKey = autoSelectPair ? pairKey(pairs[0].origin_index, pairs[0].destination_index) : null;
            }
        }

        renderPairSelection(res);
        renderRuns(res, tz);
    }

    function renderPairSelection(res: DashboardData): void {
        pairsList.querySelectorAll<HTMLButtonElement>('.pair-card').forEach((btn) => {
            btn.setAttribute('aria-pressed', btn.dataset.pair === selectedPairKey ? 'true' : 'false');
        });

        const pairs = effectivePairs(res);
        const pair = pairs.find((p) => pairKey(p.origin_index, p.destination_index) === selectedPairKey) ?? null;

        if (!pair) {
            if (pairTitle) pairTitle.textContent = 'Pair detail';
            if (pairSub) pairSub.textContent = 'Select a route pair to inspect morning and evening times.';
            pairTableWrap?.classList.add('d-none');
            if (pairTable) pairTable.innerHTML = '';
            pairChart.innerHTML = '<div class="chart-empty"><i class="fa-solid fa-hand-pointer" aria-hidden="true"></i><p>Select a route pair from the list to see its trend.</p></div>';
            pairChart.setAttribute('aria-label', 'No route pair selected');
            syncExportLinks();
            return;
        }

        if (pairTitle) pairTitle.textContent = `${pair.origin_label} → ${pair.destination_label}`;
        if (pairSub) {
            pairSub.textContent = `Morning avg ${formatDuration(pair.morning?.avg_duration_seconds ?? null)} · Evening avg ${formatDuration(pair.evening?.avg_duration_seconds ?? null)}`;
        }

        const filtered = (res.pair_series ?? []).filter(
            (p) => p.origin_index === pair.origin_index && p.destination_index === pair.destination_index,
        );
        const rows = pivotSeries(filtered);

        renderChart(pairChart, toChartPoints(rows), {
            ariaLabel: `Average trip time for ${pair.origin_label} to ${pair.destination_label} by day. Morning average ${durationAria(pair.morning?.avg_duration_seconds ?? null)}, evening average ${durationAria(pair.evening?.avg_duration_seconds ?? null)}.`,
            emptyMessage: 'No per-day measurements for this pair yet.',
        });

        if (pairTableWrap && pairTable) {
            if (rows.length === 0) {
                pairTableWrap.classList.add('d-none');
                pairTable.innerHTML = '';
            } else {
                pairTableWrap.classList.remove('d-none');
                pairTable.innerHTML = rows
                    .map((row) => `<tr>
                        <td><span class="mono">${escapeHtml(row.date)}</span></td>
                        <td><span class="mono">${formatDuration(row.morning?.avg_duration_seconds ?? null)}</span></td>
                        <td><span class="mono">${formatDuration(row.evening?.avg_duration_seconds ?? null)}</span></td>
                    </tr>`)
                    .join('');
            }
        }
        syncExportLinks();
    }

    function renderRuns(res: DashboardData, tz: string): void {
        const runs = Array.isArray(res.recent_runs) ? res.recent_runs : [];
        const tableWrap = runsTable.closest('.table-responsive');

        if (runs.length === 0) {
            runsTable.innerHTML = '';
            tableWrap?.classList.add('d-none');
            runsEmpty?.classList.remove('d-none');
            return;
        }

        tableWrap?.classList.remove('d-none');
        runsEmpty?.classList.add('d-none');
        runsTable.innerHTML = runs
            .map((run) => {
                const status: RunStatus = run.status in STATUS_LABEL ? run.status : 'ok';
                const dir: Direction = run.direction === 'evening' ? 'evening' : 'morning';
                const when = formatDateTime(run.scheduled_at, tz);
                const started = run.started_at ? formatTimeOnly(run.started_at, tz) : '—';
                const finished = run.finished_at ? formatTimeOnly(run.finished_at, tz) : '—';
                const windowText = run.started_at || run.finished_at ? `${started} → ${finished}` : '—';
                const errorHtml = run.error
                    ? `<span class="run-error">${escapeHtml(run.error)}</span>`
                    : '<span class="muted-dash">—</span>';
                const icon = dir === 'morning' ? 'fa-sun' : 'fa-moon';
                const trigger = triggerLabel(run.trigger);
                const triggerHtml = trigger ? `<span class="trigger-tag">${trigger}</span>` : '<span class="muted-dash">—</span>';
                return `<tr class="run-row-${status}">
                    <td data-label="Scheduled"><span class="mono">${escapeHtml(when)}</span></td>
                    <td data-label="Direction"><span class="dir-badge ${dir}"><i class="fa-solid ${icon}" aria-hidden="true"></i>${DIRECTION_LABEL[dir]}</span></td>
                    <td data-label="Status"><span class="status-badge status-${status}">${STATUS_LABEL[status]}</span></td>
                    <td data-label="Trigger">${triggerHtml}</td>
                    <td data-label="Window"><span class="mono">${escapeHtml(windowText)}</span></td>
                    <td data-label="Error">${errorHtml}</td>
                </tr>`;
            })
            .join('');
    }

    // --- Events -------------------------------------------------------------

    configSelect.addEventListener('change', () => {
        const id = Number(configSelect.value);
        if (!Number.isFinite(id) || id <= 0) return;
        currentConfigId = id;
        selectedPairKey = null;
        autoSelectPair = true;
        void loadDashboard();
    });

    runNowBtn?.addEventListener('click', async () => {
        if (!currentConfigId || runNowBtn.disabled) return;
        const originalHtml = runNowBtn.innerHTML;
        runNowBtn.disabled = true;
        runNowBtn.setAttribute('aria-busy', 'true');
        runNowBtn.innerHTML = '<span class="spinner-border spinner-border-sm me-1" aria-hidden="true"></span>Running…';
        clearAlert(errorEl);
        try {
            const res = await api<RunNowResponse>(`/api/configs/${currentConfigId}/run`, { method: 'POST' });
            const count = Array.isArray(res?.runs) ? res.runs.length : 0;
            showToast(`Run queued${count ? ` (${count} ${count === 1 ? 'run' : 'runs'})` : ''}.`, 'success');
            await loadDashboard();
        } catch (err) {
            showAlert(errorEl, apiErrorMessage(err), 'danger');
            showToast(apiErrorMessage(err), 'danger');
        } finally {
            runNowBtn.disabled = false;
            runNowBtn.removeAttribute('aria-busy');
            runNowBtn.innerHTML = originalHtml;
        }
    });

    presetButtons.forEach((btn) => {
        btn.addEventListener('click', () => {
            const range = btn.dataset.range;
            if (range) applyPreset(range);
        });
    });

    const applyDateRange = (): void => {
        const from = fromInput.value;
        const to = toInput.value;
        if (from && to && from > to) {
            showToast('The start date must be on or before the end date.', 'danger');
            return;
        }
        currentFrom = from;
        currentTo = to;
        syncPresetButtons();
        void loadDashboard();
    };

    applyBtn?.addEventListener('click', applyDateRange);

    [fromInput, toInput].forEach((input) => {
        input.addEventListener('keydown', (ev) => {
            if (ev.key === 'Enter') {
                ev.preventDefault();
                applyDateRange();
            }
        });
    });

    pairsList.addEventListener('click', (ev) => {
        const target = (ev.target as Element | null)?.closest<HTMLButtonElement>('.pair-card');
        if (!target || !data) return;
        const key = target.dataset.pair;
        if (!key) return;
        if (selectedPairKey === key) {
            selectedPairKey = null;
            autoSelectPair = false;
        } else {
            selectedPairKey = key;
            autoSelectPair = true;
        }
        renderPairSelection(data);
    });

    void loadConfigsAndInit();
}
