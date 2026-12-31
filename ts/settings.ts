import { api, apiErrorMessage } from './api';
import type { Settings } from './types';
import { clearAlert, qs, requireEl, showAlert, showToast } from './ui';

export function initSettings(): void {
    const form = qs<HTMLFormElement>('#settings-form');
    if (!form) return;

    const loadingEl = qs('#settings-loading');
    const fieldsEl = requireEl('#settings-fields');
    const alertEl = qs('#settings-alert');
    const errorEl = qs('#settings-error');
    const saveBtn = requireEl<HTMLButtonElement>('#save-settings');
    const saveLabel = qs('#save-settings-label');
    const timezone = requireEl<HTMLInputElement>('#settings-timezone');
    const morningStart = requireEl<HTMLInputElement>('#settings-morning-start');
    const morningEnd = requireEl<HTMLInputElement>('#settings-morning-end');
    const eveningStart = requireEl<HTMLInputElement>('#settings-evening-start');
    const eveningEnd = requireEl<HTMLInputElement>('#settings-evening-end');
    const interval = requireEl<HTMLInputElement>('#settings-interval');

    const saveLabelDefault = saveLabel?.textContent ?? 'Save defaults';

    function applyValues(values: Settings): void {
        if (values.timezone) timezone.value = values.timezone;
        if (values.morning_start) morningStart.value = values.morning_start.slice(0, 5);
        if (values.morning_end) morningEnd.value = values.morning_end.slice(0, 5);
        if (values.evening_start) eveningStart.value = values.evening_start.slice(0, 5);
        if (values.evening_end) eveningEnd.value = values.evening_end.slice(0, 5);
        if (typeof values.interval_minutes === 'number' && values.interval_minutes > 0) {
            interval.value = String(values.interval_minutes);
        }
    }

    function setSaving(saving: boolean, text?: string): void {
        saveBtn.disabled = saving;
        if (saveLabel) saveLabel.textContent = text ?? saveLabelDefault;
    }

    async function load(): Promise<void> {
        loadingEl?.classList.remove('d-none');
        fieldsEl?.classList.add('d-none');
        clearAlert(alertEl);
        try {
            const values = await api<Settings>('/api/settings');
            applyValues(values);
            loadingEl?.classList.add('d-none');
            fieldsEl?.classList.remove('d-none');
        } catch (err) {
            loadingEl?.classList.add('d-none');
            showAlert(alertEl, apiErrorMessage(err), 'danger');
        }
    }

    form.addEventListener('submit', async (ev) => {
        ev.preventDefault();
        clearAlert(alertEl);
        if (errorEl) errorEl.textContent = '';

        let message = '';
        if (!morningStart.value || !morningEnd.value || !eveningStart.value || !eveningEnd.value) {
            message = 'Fill in all four schedule times.';
        } else if (morningStart.value >= morningEnd.value) {
            message = 'Morning end must be later than morning start.';
        } else if (eveningStart.value >= eveningEnd.value) {
            message = 'Evening end must be later than evening start.';
        }
        const intervalValue = Number(interval.value);
        if (!Number.isFinite(intervalValue) || intervalValue < 1 || !Number.isInteger(intervalValue)) {
            message = message || 'Interval must be a whole number of minutes (1 or more).';
        }
        if (message) {
            if (errorEl) errorEl.textContent = message;
            return;
        }

        const payload: Settings = {
            timezone: timezone.value.trim() || 'Europe/Amsterdam',
            morning_start: morningStart.value,
            morning_end: morningEnd.value,
            evening_start: eveningStart.value,
            evening_end: eveningEnd.value,
            interval_minutes: intervalValue,
        };

        setSaving(true, 'Saving…');
        try {
            const updated = await api<Settings>('/api/settings', { method: 'PUT', body: payload });
            if (updated && typeof updated === 'object') applyValues(updated);
            showAlert(alertEl, 'Defaults saved. New configs will inherit this schedule.', 'success');
            showToast('Settings saved.', 'success');
        } catch (err) {
            showAlert(alertEl, apiErrorMessage(err), 'danger');
        } finally {
            setSaving(false);
        }
    });

    void load();
}
