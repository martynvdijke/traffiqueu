import { api, apiErrorMessage } from './api';
import type { Config } from './types';
import { clearAlert, escapeHtml, qs, requireEl, showAlert, showToast } from './ui';

function cardHtml(config: Config): string {
    const origins = Array.isArray(config.origins) ? config.origins : [];
    const destinations = Array.isArray(config.destinations) ? config.destinations : [];
    const preview = `${origins.map((o) => o.label).join(', ')} → ${destinations.map((d) => d.label).join(', ')}`;
    const active = Boolean(config.enabled);
    return `<div class="col-12 col-md-6 col-xl-4">
        <article class="surface config-card h-100" data-config-id="${config.id}">
            <div class="d-flex justify-content-between align-items-start gap-3">
                <div>
                    <p class="eyebrow mb-1">Config #${config.id}</p>
                    <h2 class="config-name">${escapeHtml(config.name)}</h2>
                </div>
                <span class="status-badge ${active ? 'status-ok' : 'status-muted'}">${active ? 'Active' : 'Paused'}</span>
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
                <button type="button" class="btn btn-sm btn-outline-danger" data-delete-config="${config.id}" data-config-name="${escapeHtml(config.name)}">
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

    async function load(): Promise<void> {
        loadingEl.classList.remove('d-none');
        emptyEl.classList.add('d-none');
        listEl.innerHTML = '';
        clearAlert(alertEl);
        try {
            const res = await api<{ configs: Config[] }>('/api/configs');
            const configs = Array.isArray(res.configs) ? res.configs : [];
            loadingEl.classList.add('d-none');
            if (configs.length === 0) {
                emptyEl.classList.remove('d-none');
                return;
            }
            listEl.innerHTML = configs.map(cardHtml).join('');
        } catch (err) {
            loadingEl.classList.add('d-none');
            showAlert(alertEl, apiErrorMessage(err), 'danger');
        }
    }

    listEl.addEventListener('click', async (ev) => {
        const btn = (ev.target as Element | null)?.closest<HTMLButtonElement>('[data-delete-config]');
        if (!btn) return;
        const id = Number(btn.dataset.deleteConfig ?? '');
        if (!Number.isFinite(id) || id <= 0) return;
        const name = btn.dataset.configName || `Config #${id}`;
        const confirmed = window.confirm(`Delete “${name}” and all of its measurements? This cannot be undone.`);
        if (!confirmed) return;

        const originalHtml = btn.innerHTML;
        btn.disabled = true;
        btn.innerHTML = '<span class="spinner-border spinner-border-sm me-1" aria-hidden="true"></span>Deleting…';
        try {
            await api<void>(`/api/configs/${id}`, { method: 'DELETE' });
            showToast(`Deleted “${name}”.`, 'success');
            await load();
        } catch (err) {
            btn.disabled = false;
            btn.innerHTML = originalHtml;
            showAlert(alertEl, apiErrorMessage(err), 'danger');
        }
    });

    void load();
}
