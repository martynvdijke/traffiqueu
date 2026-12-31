import { escapeHtml, formatDuration } from './ui';

export interface ChartPoint {
    /** Short x-axis label, e.g. "Dec 5". */
    label: string;
    /** Full label for the tooltip, e.g. "Fri, Dec 5". */
    title: string;
    morning: number | null;
    evening: number | null;
}

export interface ChartOptions {
    ariaLabel: string;
    emptyMessage?: string;
}

interface ChartState {
    points: ChartPoint[];
    options: ChartOptions;
    width: number;
}

const chartStates = new WeakMap<HTMLElement, ChartState>();
let sharedObserver: ResizeObserver | null = null;

function observeContainer(container: HTMLElement): void {
    if (typeof ResizeObserver === 'undefined') return;
    if (!sharedObserver) {
        sharedObserver = new ResizeObserver((entries) => {
            for (const entry of entries) {
                const el = entry.target as HTMLElement;
                const state = chartStates.get(el);
                if (!state) continue;
                if (Math.abs(el.clientWidth - state.width) > 24) {
                    renderChart(el, state.points, state.options);
                }
            }
        });
    }
    sharedObserver.observe(container);
}

function formatAxis(value: number): string {
    const total = Math.max(0, Math.round(value));
    const mins = Math.floor(total / 60);
    const secs = total % 60;
    return `${mins}:${String(secs).padStart(2, '0')}`;
}

function niceStep(range: number, targetTicks: number): number {
    if (range <= 0) return 60;
    const raw = range / Math.max(1, targetTicks);
    const magnitude = Math.pow(10, Math.floor(Math.log10(Math.max(raw, 1))));
    const normalised = raw / magnitude;
    const step = normalised <= 1 ? 1 : normalised <= 2 ? 2 : normalised <= 5 ? 5 : 10;
    return step * magnitude;
}

function buildSeriesPath(values: (number | null)[], xs: number[], yFor: (v: number) => number): string {
    let d = '';
    let penDown = false;
    values.forEach((value, i) => {
        if (value === null || !Number.isFinite(value)) {
            penDown = false;
            return;
        }
        d += `${penDown ? 'L' : 'M'}${xs[i].toFixed(2)} ${yFor(value).toFixed(2)} `;
        penDown = true;
    });
    return d.trim();
}

function xLabelIndices(count: number, maxLabels: number): number[] {
    if (count <= maxLabels + 2) return Array.from({ length: count }, (_, i) => i);
    const step = Math.ceil(count / maxLabels);
    const indices: number[] = [];
    for (let i = 0; i < count; i += step) indices.push(i);
    const last = count - 1;
    const previous = indices[indices.length - 1] ?? 0;
    if (previous !== last && last - previous >= Math.max(1, Math.floor(step * 0.5))) indices.push(last);
    return indices;
}

/**
 * Renders a responsive SVG line chart with two series (morning/evening) and a
 * hover tooltip. The drawing area matches the container width so axis labels
 * stay readable on small screens; it re-renders when the container is resized.
 */
export function renderChart(container: HTMLElement, points: ChartPoint[], options: ChartOptions): void {
    container.innerHTML = '';
    container.classList.add('chart-host');
    container.setAttribute('aria-label', options.ariaLabel);

    const values: number[] = [];
    for (const p of points) {
        if (p.morning !== null && Number.isFinite(p.morning)) values.push(p.morning);
        if (p.evening !== null && Number.isFinite(p.evening)) values.push(p.evening);
    }

    if (points.length === 0 || values.length === 0) {
        const empty = document.createElement('div');
        empty.className = 'chart-empty';
        empty.innerHTML = `<i class="fa-solid fa-chart-line" aria-hidden="true"></i><p>${escapeHtml(options.emptyMessage ?? 'No measurements in this range yet.')}</p>`;
        container.appendChild(empty);
        chartStates.delete(container);
        return;
    }

    const width = container.clientWidth;
    const vbW = width > 0 ? Math.max(320, Math.min(820, Math.round(width))) : 820;
    const compact = vbW < 520;
    const vbH = compact ? 270 : 300;
    const mLeft = compact ? 44 : 58;
    const mRight = compact ? 12 : 18;
    const mTop = 16;
    const mBottom = compact ? 32 : 38;
    const plotW = vbW - mLeft - mRight;
    const plotH = vbH - mTop - mBottom;

    chartStates.set(container, { points, options, width });
    observeContainer(container);

    const minValue = Math.min(...values);
    const maxValue = Math.max(...values);
    const spread = maxValue - minValue;
    const padding = spread > 0 ? spread * 0.12 : Math.max(30, maxValue * 0.08);
    const rawMin = Math.max(0, minValue - padding);
    const rawMax = maxValue + padding;
    const step = niceStep(rawMax - rawMin, compact ? 3 : 4);
    const yMin = Math.floor(rawMin / step) * step;
    const yMax = Math.max(yMin + step, Math.ceil(rawMax / step) * step);

    const n = points.length;
    const xs = points.map((_, i) => (n === 1 ? mLeft + plotW / 2 : mLeft + (i / (n - 1)) * plotW));
    const yFor = (v: number): number => mTop + plotH - ((v - yMin) / (yMax - yMin)) * plotH;

    const svgParts: string[] = [];
    svgParts.push(`<svg class="chart-svg" viewBox="0 0 ${vbW} ${vbH}" role="img" aria-label="${escapeHtml(options.ariaLabel)}" preserveAspectRatio="xMidYMid meet">`);

    // Horizontal grid + y-axis labels
    for (let v = yMin; v <= yMax + step * 0.001; v += step) {
        const y = yFor(v);
        svgParts.push(`<line class="chart-grid-line" x1="${mLeft}" y1="${y.toFixed(2)}" x2="${vbW - mRight}" y2="${y.toFixed(2)}"></line>`);
        svgParts.push(`<text class="chart-axis-text" x="${mLeft - 8}" y="${(y + 3.5).toFixed(2)}" text-anchor="end">${formatAxis(v)}</text>`);
    }
    svgParts.push(`<line class="chart-axis-line" x1="${mLeft}" y1="${mTop + plotH}" x2="${vbW - mRight}" y2="${mTop + plotH}"></line>`);

    // X-axis labels
    const anchorFor = (index: number): string => {
        if (n === 1) return 'middle';
        if (index === 0) return 'start';
        if (index === n - 1) return 'end';
        return 'middle';
    };
    for (const i of xLabelIndices(n, compact ? 4 : 6)) {
        svgParts.push(`<text class="chart-axis-text" x="${xs[i].toFixed(2)}" y="${vbH - 12}" text-anchor="${anchorFor(i)}">${escapeHtml(points[i].label)}</text>`);
    }

    // Series paths
    const morningValues = points.map((p) => p.morning);
    const eveningValues = points.map((p) => p.evening);
    const eveningPath = buildSeriesPath(eveningValues, xs, yFor);
    const morningPath = buildSeriesPath(morningValues, xs, yFor);
    if (eveningPath) svgParts.push(`<path class="chart-series evening" d="${eveningPath}"></path>`);
    if (morningPath) svgParts.push(`<path class="chart-series morning" d="${morningPath}"></path>`);

    // Point markers when the series is not too dense
    if (n <= 31) {
        const series: Array<['morning' | 'evening', (number | null)[]]> = [
            ['evening', eveningValues],
            ['morning', morningValues],
        ];
        for (const [key, vals] of series) {
            vals.forEach((v, i) => {
                if (v === null || !Number.isFinite(v)) return;
                svgParts.push(`<circle class="chart-dot ${key}" cx="${xs[i].toFixed(2)}" cy="${yFor(v).toFixed(2)}" r="${compact ? 2.6 : 3.2}"></circle>`);
            });
        }
    }

    // Hover guide + focus rings + hit area
    svgParts.push(`<line class="chart-cursor" x1="0" y1="${mTop}" x2="0" y2="${mTop + plotH}" style="display:none"></line>`);
    svgParts.push(`<circle class="chart-focus-ring morning" r="${compact ? 4.8 : 5.5}" cx="0" cy="0" style="display:none"></circle>`);
    svgParts.push(`<circle class="chart-focus-ring evening" r="${compact ? 4.8 : 5.5}" cx="0" cy="0" style="display:none"></circle>`);
    svgParts.push(`<rect class="chart-hit" x="${mLeft}" y="${mTop}" width="${plotW}" height="${plotH}" aria-hidden="true"></rect>`);
    svgParts.push('</svg>');

    container.innerHTML = svgParts.join('');

    const svg = container.querySelector<SVGSVGElement>('svg.chart-svg');
    const hit = container.querySelector<SVGRectElement>('.chart-hit');
    const cursor = container.querySelector<SVGLineElement>('.chart-cursor');
    const ringMorning = container.querySelector<SVGCircleElement>('.chart-focus-ring.morning');
    const ringEvening = container.querySelector<SVGCircleElement>('.chart-focus-ring.evening');
    if (!svg || !hit || !cursor || !ringMorning || !ringEvening) return;

    const tip = document.createElement('div');
    tip.className = 'chart-tooltip';
    tip.hidden = true;
    container.appendChild(tip);

    const hide = (): void => {
        tip.hidden = true;
        cursor.style.display = 'none';
        ringMorning.style.display = 'none';
        ringEvening.style.display = 'none';
    };

    const show = (clientX: number): void => {
        const rect = svg.getBoundingClientRect();
        if (rect.width === 0) return;
        const svgX = ((clientX - rect.left) / rect.width) * vbW;
        let idx = 0;
        if (n > 1) {
            idx = Math.round(((svgX - mLeft) / plotW) * (n - 1));
            idx = Math.max(0, Math.min(n - 1, idx));
        }
        const point = points[idx];
        if (!point) return;
        const x = xs[idx];

        cursor.setAttribute('x1', x.toFixed(2));
        cursor.setAttribute('x2', x.toFixed(2));
        cursor.style.display = '';

        const placeRing = (ring: SVGCircleElement, value: number | null): void => {
            if (value === null || !Number.isFinite(value)) {
                ring.style.display = 'none';
                return;
            }
            ring.setAttribute('cx', x.toFixed(2));
            ring.setAttribute('cy', yFor(value).toFixed(2));
            ring.style.display = '';
        };
        placeRing(ringMorning, point.morning);
        placeRing(ringEvening, point.evening);

        tip.innerHTML = `<div class="chart-tooltip-title">${escapeHtml(point.title)}</div>
            <div class="chart-tooltip-row"><span class="chart-tooltip-key" style="--key: var(--morning)">Morning</span><span class="val">${formatDuration(point.morning)}</span></div>
            <div class="chart-tooltip-row"><span class="chart-tooltip-key" style="--key: var(--evening)">Evening</span><span class="val">${formatDuration(point.evening)}</span></div>`;
        tip.hidden = false;

        const pct = (x / vbW) * 100;
        tip.style.left = `${pct}%`;
        tip.classList.toggle('is-left', pct > 60);
    };

    const onMove = (ev: PointerEvent): void => show(ev.clientX);
    hit.addEventListener('pointermove', onMove);
    hit.addEventListener('pointerdown', onMove);
    hit.addEventListener('pointerleave', hide);
    container.addEventListener('pointerleave', hide);
}
