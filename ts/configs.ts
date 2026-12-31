import { api, apiErrorMessage } from './api';
import type { Config, RunNowResponse } from './types';
import { clearAlert, escapeHtml, qs, requireEl, showAlert, showToast } from './ui';

function cardHtml(config: Config): string {
    const origins = Array.isArray(config.origins) ? config.origins : [];
    const destinations = Array.isArray(config.destinations) ? config.destinations : [];
    const preview = `${origins.map((o) => o.label).join(', ')} → ${destinations.map((d) => d.label).join(', ')}`;
    const active = Boolean(config.enabled);
    const nameAttr = escapeHtml(config.name);
    const toggleLabel = active ? 'Pause config' : 'Resume config';
    return `<div class="col-12 col-md-6 col-xl-4">
        <article class="surface config-card h-100" data-config-id="${config.id}" data-config-enabled="${active ? 'true' : 'false'}">
            <div class="d-flex justify-content-between align-items-start gap-3">
                <div>
                    <p class="eyebrow mb-1">Config #${config.id}</p>
                    <h2 class="config-name">${escapeHtml(config.name)}</h2>
                </div>
                <span class="status-badge ${active ? 'status-ok' : 'status-muted'}" data-config-status>${active ? 'Active' : 'Paused'}</span>
            </div>
            <dl class="config-facts">
                <div><dt>Morning</dt><dd>${escapeHtml(config.morning_start)}–${escapeHtml(config.morning_end)}</dd></div>
                <div><dt>Evening</dt><dd>${escapeHtml(config.evening_start)}–${escapeHtml(config.evening_end)}</dd></div>
                <div><dt>Every</dt><dd>${escapeHtml(config.interval_minutes)} min</dd></div>
                <div><dt>Timezone</dt><dd>${escapeHtml(config.timezone)}</dd></div>
            </dl>
            <div class="config-places">
                <div class="place-count">
                    <i class="fa-solid fa-location-dot" aria-hidden="true"></i>
                    ${origins.length} ${origins.length === 1 ? 'origin' : 'origins'} → ${destinations.length} ${destinations.length === 1 ? 'destination' : 'destinations'}
                </div>
                <p class="place-preview">${escapeHtml(preview || 'No places configured.')}</p>
            </div>
            <div class="config-actions">
                <a class="btn btn-sm btn-primary" href="/configs/${config.id}/edit"><i class="fa-solid fa-pen me-1" aria-hidden="true"></i>Edit</a>
                <button type="button" class="btn btn-sm btn-outline-secondary" data-run-config="${config.id}" data-config-name="${nameAttr}">
                    <i class="fa-solid fa-bolt me-1" aria-hidden="true"></i>Run now
                </button>
                <button type="button" class="btn btn-sm btn-outline-secondary" data-duplicate-config="${config.id}" data-config-name="${nameAttr}">
                    <i class="fa-solid fa-clone me-1" aria-hidden="true"></i>Duplicate
                </button>
                <button type="button" class="btn btn-sm btn-outline-secondary" data-toggle-config="${config.id}" data-config-enabled="${active ? 'true' : 'false'}" data-config-name="${nameAttr}" aria-label="${toggleLabel}" title="${toggleLabel}">
                    <i class="fa-solid ${active ? 'fa-pause' : 'fa-play'} me-1" aria-hidden="true"></i>${active ? 'Pause' : 'Resume'}
                </button>
                <button type="button" class="btn btn-sm btn-outline-danger" data-delete-config="${config.id}" data-config-name="${nameAttr}">
                    <i class="fa-solid fa-trash-can me-1" aria-hidden="true"></i>Delete
                </button>
            </div>
        </article>
    </div>`;
}

export function initConfigs(): void {
    const loadingEl = requireEl('#configs-loading');
    const alertEl = qs('#configs-alert');
    const emptyEl = requireEl('#configs-empty');
    const listEl = requireEl('#configs-list');

    let configs: Config[] = [];

    function render(): void {
        loadingEl.classList.add('d-none');
        if (configs.length === 0) {
            listEl.innerHTML = '';
            emptyEl.classList.remove('d-none');
            return;
        }
        emptyEl.classList.add('d-none');
        listEl.innerHTML = configs.map(cardHtml).join('');
    }

    async function load(): Promise<void> {
        loadingEl.classList.remove('d-none');
        emptyEl.classList.add('d-none');
        listEl.innerHTML = '';
        clearAlert(alertEl);
        try {
            const res = await api<{ configs: Config[] }>('/api/configs');
            configs = Array.isArray(res.configs) ? res.configs : [];
            render();
        } catch (err) {
            loadingEl.classList.add('d-none');
            showAlert(alertEl, apiErrorMessage(err), 'danger');
        }
    }

    listEl.addEventListener('click', async (ev) => {
        const target = ev.target as Element | null;

        const deleteBtn = target?.closest<HTMLButtonElement>('[data-delete-config]');
        if (deleteBtn) {
            const id = Number(deleteBtn.dataset.deleteConfig ?? '');
            if (!Number.isFinite(id) || id <= 0) return;
            const name = deleteBtn.dataset.configName || `Config #${id}`;
            const confirmed = window.confirm(`Delete “${name}” and all of its measurements? This cannot be undone.`);
            if (!confirmed) return;

            const originalHtml = deleteBtn.innerHTML;
            deleteBtn.disabled = true;
            deleteBtn.innerHTML = '<span class="spinner-border spinner-border-sm me-1" aria-hidden="true"></span>Deleting…';
            try {
                await api<void>(`/api/configs/${id}`, { method: 'DELETE' });
                showToast(`Deleted “${name}”.`, 'success');
                await load();
            } catch (err) {
                deleteBtn.disabled = false;
                deleteBtn.innerHTML = originalHtml;
                showAlert(alertEl, apiErrorMessage(err), 'danger');
            }
            return;
        }

        const runBtn = target?.closest<HTMLButtonElement>('[data-run-config]');
        if (runBtn) {
            const id = Number(runBtn.dataset.runConfig ?? '');
            if (!Number.isFinite(id) || id <= 0) return;
            const name = runBtn.dataset.configName || `Config #${id}`;
            const originalHtml = runBtn.innerHTML;
            runBtn.disabled = true;
            runBtn.innerHTML = '<span class="spinner-border spinner-border-sm me-1" aria-hidden="true"></span>Queuing…';
            try {
                const res = await api<RunNowResponse>(`/api/configs/${id}/run`, { method: 'POST' });
                const count = Array.isArray(res?.runs) ? res.runs.length : 0;
                showToast(`Run queued for “${name}”${count ? ` (${count} ${count === 1 ? 'run' : 'runs'})` : ''}.`, 'success');
            } catch (err) {
                showToast(apiErrorMessage(err), 'danger');
                showAlert(alertEl, apiErrorMessage(err), 'danger');
            } finally {
                runBtn.disabled = false;
                runBtn.innerHTML = originalHtml;
            }
            return;
        }

        const dupBtn = target?.closest<HTMLButtonElement>('[data-duplicate-config]');
        if (dupBtn) {
            const id = Number(dupBtn.dataset.duplicateConfig ?? '');
            if (!Number.isFinite(id) || id <= 0) return;
            const name = dupBtn.dataset.configName || `Config #${id}`;
            const originalHtml = dupBtn.innerHTML;
            dupBtn.disabled = true;
            dupBtn.innerHTML = '<span class="spinner-border spinner-border-sm me-1" aria-hidden="true"></span>Duplicating…';
            try {
                const created = await api<Config>(`/api/configs/${id}/duplicate`, { method: 'POST' });
                const copyName = created?.name || `${name} (copy)`;
                showToast(`Created “${copyName}” as a paused copy.`, 'success');
                await load();
            } catch (err) {
                dupBtn.disabled = false;
                dupBtn.innerHTML = originalHtml;
                showAlert(alertEl, apiErrorMessage(err), 'danger');
            }
            return;
        }

        const toggleBtn = target?.closest<HTMLButtonElement>('[data-toggle-config]');
        if (toggleBtn) {
            const id = Number(toggleBtn.dataset.toggleConfig ?? '');
            if (!Number.isFinite(id) || id <= 0) return;
            const name = toggleBtn.dataset.configName || `Config #${id}`;
            const current = configs.find((c) => c.id === id);
            const currentlyEnabled = current ? Boolean(current.enabled) : toggleBtn.dataset.configEnabled === 'true';
            const next = !currentlyEnabled;
            const originalHtml = toggleBtn.innerHTML;
            toggleBtn.disabled = true;
            toggleBtn.setAttribute('aria-busy', 'true');
            toggleBtn.innerHTML = `<span class="spinner-border spinner-border-sm me-1" aria-hidden="true"></span>${next ? 'Resuming…' : 'Pausing…'}`;
            try {
                const updated = await api<Config>(`/api/configs/${id}`, { method: 'PUT', body: { enabled: next } });
                const idx = configs.findIndex((c) => c.id === id);
                if (idx >= 0) {
                    const merged: Config = { ...configs[idx], ...(updated && typeof updated === 'object' ? updated : {}) };
                    if (typeof merged.enabled !== 'boolean') merged.enabled = next;
                    configs[idx] = merged;
                } else {
                    await load();
                    return;
                }
                render();
                showToast(`“${name}” ${next ? 'resumed' : 'paused'}.`, 'success');
            } catch (err) {
                toggleBtn.disabled = false;
                toggleBtn.removeAttribute('aria-busy');
                toggleBtn.innerHTML = originalHtml;
                showAlert(alertEl, apiErrorMessage(err), 'danger');
            }
        }
    });

    void load();
}
