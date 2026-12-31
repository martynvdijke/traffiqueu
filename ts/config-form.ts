import { api, apiErrorMessage, ApiError } from './api';
import type { Config, Place, PlaceSuggestion, Settings } from './types';
import { clearAlert, debounce, escapeHtml, qs, requireEl, showAlert, showToast } from './ui';

type PlaceKind = 'origins' | 'destinations';

const FALLBACK_SETTINGS: Settings = {
    morning_start: '07:00',
    morning_end: '09:00',
    evening_start: '16:00',
    evening_end: '18:00',
    interval_minutes: 15,
    timezone: 'Europe/Amsterdam',
};

const DEFAULT_HINT = 'Type at least 2 characters to search for a place.';

function placeErrorMessage(err: unknown): string {
    if (err instanceof ApiError) {
        if (err.status === 503) {
            return 'Place search is unavailable because GOOGLE_API_KEY is not configured on the server. Add the key to enable searching.';
        }
        if (err.status === 502) {
            return 'The place search provider could not be reached. Try again in a moment.';
        }
        return err.message;
    }
    return apiErrorMessage(err);
}

function normalizePlace(p: Place): Place {
    return {
        place_id: String(p.place_id ?? ''),
        label: String(p.label ?? ''),
        latitude: Number(p.latitude),
        longitude: Number(p.longitude),
    };
}

function formatCoord(value: number): string {
    return Number.isFinite(value) ? value.toFixed(5) : '—';
}

export function initConfigForm(): void {
    const form = requireEl<HTMLFormElement>('#config-form');

    const alertEl = qs('#form-alert');
    const configId = Number(document.body.dataset.configId ?? '0') || 0;
    const isEdit = configId > 0;

    const nameInput = requireEl<HTMLInputElement>('#name');
    const enabledInput = requireEl<HTMLInputElement>('#enabled');
    const timezoneInput = requireEl<HTMLInputElement>('#timezone');
    const morningStart = requireEl<HTMLInputElement>('#morning-start');
    const morningEnd = requireEl<HTMLInputElement>('#morning-end');
    const eveningStart = requireEl<HTMLInputElement>('#evening-start');
    const eveningEnd = requireEl<HTMLInputElement>('#evening-end');
    const intervalInput = requireEl<HTMLInputElement>('#interval');
    const nameError = qs('#name-error');
    const scheduleError = qs('#schedule-error');
    const originsError = qs('#origins-error');
    const destinationsError = qs('#destinations-error');
    const saveBtn = requireEl<HTMLButtonElement>('#save-config');
    const saveLabel = qs('#save-config-label');

    const saveLabelDefault = saveLabel?.textContent ?? 'Save';

    const places: Record<PlaceKind, Place[]> = { origins: [], destinations: [] };
    const placeEls: Partial<Record<PlaceKind, { list: HTMLElement; empty: HTMLElement; count: HTMLElement | null; error: Element | null }>> = {};

    function setFieldError(el: Element | null, message: string | null): void {
        if (!el) return;
        el.textContent = message ?? '';
    }

    function renderPlaces(kind: PlaceKind): void {
        const els = placeEls[kind];
        if (!els) return;
        const items = places[kind];
        els.list.innerHTML = items
            .map(
                (p, index) => `<div class="place-item">
                    <span class="place-pin" aria-hidden="true"><i class="fa-solid fa-location-dot"></i></span>
                    <div class="place-info">
                        <div class="place-label">${escapeHtml(p.label)}</div>
                        <div class="place-coords">${formatCoord(p.latitude)}, ${formatCoord(p.longitude)}</div>
                    </div>
                    <button type="button" class="icon-btn place-remove" data-remove-index="${index}" aria-label="Remove ${escapeHtml(p.label)}">
                        <i class="fa-solid fa-xmark" aria-hidden="true"></i>
                    </button>
                </div>`,
            )
            .join('');
        els.empty.classList.toggle('d-none', items.length > 0);
        if (els.count) els.count.textContent = String(items.length);
        if (items.length > 0) setFieldError(els.error, null);
    }

    function setupPlaceSearch(
        kind: PlaceKind,
        selectors: { input: string; suggestions: string; hint: string; list: string; empty: string; error: string; count: string },
    ): void {
        const input = qs<HTMLInputElement>(selectors.input);
        const suggestions = qs(selectors.suggestions);
        const hint = qs(selectors.hint);
        const list = qs(selectors.list);
        const empty = qs(selectors.empty);
        const error = qs(selectors.error);
        const count = qs(selectors.count);
        if (!input || !suggestions || !hint || !list || !empty) return;

        placeEls[kind] = { list, empty, count, error };

        let suggestionItems: PlaceSuggestion[] = [];
        let activeIndex = -1;
        let searchSeq = 0;
        let adding = false;

        const label = kind === 'origins' ? 'origins' : 'destinations';

        const setHint = (text: string, tone: '' | 'is-error' | 'is-success' | 'is-warn' = ''): void => {
            hint.textContent = text;
            hint.classList.remove('is-error', 'is-success', 'is-warn');
            if (tone) hint.classList.add(tone);
        };

        const closeSuggestions = (): void => {
            suggestions.classList.add('d-none');
            suggestions.innerHTML = '';
            suggestionItems = [];
            activeIndex = -1;
            input.setAttribute('aria-expanded', 'false');
            input.removeAttribute('aria-activedescendant');
        };

        const highlightActive = (): void => {
            const options = Array.from(suggestions.querySelectorAll<HTMLButtonElement>('.suggestion-item'));
            options.forEach((btn, i) => {
                const active = i === activeIndex;
                btn.classList.toggle('is-active', active);
                btn.setAttribute('aria-selected', active ? 'true' : 'false');
                if (active) input.setAttribute('aria-activedescendant', btn.id);
            });
            if (activeIndex < 0) input.removeAttribute('aria-activedescendant');
            const activeBtn = options[activeIndex];
            if (activeBtn) activeBtn.scrollIntoView({ block: 'nearest' });
        };

        const renderSuggestions = (items: PlaceSuggestion[], query: string): void => {
            suggestionItems = items;
            activeIndex = -1;
            if (items.length === 0) {
                suggestions.innerHTML = `<div class="suggestion-empty">No places found for “${escapeHtml(query)}”. Try a more specific name.</div>`;
            } else {
                suggestions.innerHTML = items
                    .map(
                        (s, i) => `<button type="button" class="suggestion-item" role="option" id="${suggestions.id}-opt-${i}" data-index="${i}" aria-selected="false">
                            <span class="suggestion-label">${escapeHtml(s.label)}</span>
                            ${s.secondary ? `<span class="suggestion-secondary">${escapeHtml(s.secondary)}</span>` : ''}
                        </button>`,
                    )
                    .join('');
            }
            suggestions.classList.remove('d-none');
            input.setAttribute('aria-expanded', 'true');
            if (items.length > 0) {
                activeIndex = 0;
                highlightActive();
            }
        };

        const addPlace = async (item: PlaceSuggestion): Promise<void> => {
            if (adding) return;
            closeSuggestions();
            if (places[kind].some((p) => p.place_id === item.place_id)) {
                input.value = '';
                setHint(`“${item.label}” is already in ${label}.`, 'is-warn');
                return;
            }
            adding = true;
            setHint(`Adding “${item.label}”…`);
            try {
                const detail = await api<Place>(`/api/places/details?place_id=${encodeURIComponent(item.place_id)}`);
                if (places[kind].some((p) => p.place_id === detail.place_id)) {
                    setHint(`“${detail.label}” is already in ${label}.`, 'is-warn');
                } else {
                    places[kind].push({
                        place_id: detail.place_id,
                        label: detail.label,
                        latitude: detail.latitude,
                        longitude: detail.longitude,
                    });
                    input.value = '';
                    renderPlaces(kind);
                    setHint(`Added “${detail.label}”.`, 'is-success');
                }
            } catch (err) {
                setHint(placeErrorMessage(err), 'is-error');
            } finally {
                adding = false;
            }
        };

        const runSearch = debounce((raw: string): void => {
            const query = raw.trim();
            if (query.length < 2) {
                closeSuggestions();
                setHint(DEFAULT_HINT);
                return;
            }
            const seq = ++searchSeq;
            setHint('Searching…');
            api<{ suggestions: PlaceSuggestion[] }>(`/api/places/autocomplete?q=${encodeURIComponent(query)}`)
                .then((res) => {
                    if (seq !== searchSeq) return;
                    const items = Array.isArray(res.suggestions) ? res.suggestions : [];
                    renderSuggestions(items, query);
                    if (items.length === 0) setHint('No matching places. Try another search.');
                    else setHint(`Showing ${items.length} ${items.length === 1 ? 'result' : 'results'}. Pick one to add it.`);
                })
                .catch((err: unknown) => {
                    if (seq !== searchSeq) return;
                    closeSuggestions();
                    setHint(placeErrorMessage(err), 'is-error');
                });
        }, 280);

        input.addEventListener('input', () => {
            runSearch(input.value);
        });

        input.addEventListener('focus', () => {
            if (input.value.trim().length >= 2 && suggestionItems.length > 0) {
                suggestions.classList.remove('d-none');
                input.setAttribute('aria-expanded', 'true');
            }
        });

        input.addEventListener('keydown', (ev) => {
            const open = !suggestions.classList.contains('d-none') && suggestionItems.length > 0;
            if (ev.key === 'Escape') {
                closeSuggestions();
                return;
            }
            if (ev.key === 'ArrowDown' && open) {
                ev.preventDefault();
                activeIndex = (activeIndex + 1) % suggestionItems.length;
                highlightActive();
            } else if (ev.key === 'ArrowUp' && open) {
                ev.preventDefault();
                activeIndex = (activeIndex - 1 + suggestionItems.length) % suggestionItems.length;
                highlightActive();
            } else if (ev.key === 'Enter' && open) {
                ev.preventDefault();
                const item = suggestionItems[activeIndex] ?? suggestionItems[0];
                if (item) void addPlace(item);
            }
        });

        // pointerdown fires before the input loses focus, so options stay clickable
        suggestions.addEventListener('pointerdown', (ev) => {
            const btn = (ev.target as Element | null)?.closest<HTMLButtonElement>('.suggestion-item');
            if (!btn) return;
            ev.preventDefault();
            const idx = Number(btn.dataset.index ?? '-1');
            const item = suggestionItems[idx];
            if (item) void addPlace(item);
        });

        const widget = input.closest('.place-search');
        document.addEventListener('click', (ev) => {
            const target = ev.target as Node | null;
            if (!widget || !target || !widget.contains(target)) closeSuggestions();
        });
        widget?.addEventListener('focusout', () => {
            window.setTimeout(() => {
                if (widget && !widget.contains(document.activeElement)) closeSuggestions();
            }, 0);
        });

        list.addEventListener('click', (ev) => {
            const btn = (ev.target as Element | null)?.closest<HTMLButtonElement>('[data-remove-index]');
            if (!btn) return;
            const idx = Number(btn.dataset.removeIndex ?? '-1');
            if (idx >= 0 && idx < places[kind].length) {
                places[kind].splice(idx, 1);
                renderPlaces(kind);
            }
        });
    }

    setupPlaceSearch('origins', {
        input: '#origin-search',
        suggestions: '#origin-suggestions',
        hint: '#origin-hint',
        list: '#origins-list',
        empty: '#origins-empty',
        error: '#origins-error',
        count: '#origins-count',
    });
    setupPlaceSearch('destinations', {
        input: '#destination-search',
        suggestions: '#destination-suggestions',
        hint: '#destination-hint',
        list: '#destinations-list',
        empty: '#destinations-empty',
        error: '#destinations-error',
        count: '#destinations-count',
    });
    renderPlaces('origins');
    renderPlaces('destinations');

    function fillForm(values: Settings & { name?: string; enabled?: boolean }): void {
        if (values.name !== undefined) nameInput.value = values.name;
        if (values.enabled !== undefined) enabledInput.checked = values.enabled;
        if (values.timezone) timezoneInput.value = values.timezone;
        if (values.morning_start) morningStart.value = values.morning_start.slice(0, 5);
        if (values.morning_end) morningEnd.value = values.morning_end.slice(0, 5);
        if (values.evening_start) eveningStart.value = values.evening_start.slice(0, 5);
        if (values.evening_end) eveningEnd.value = values.evening_end.slice(0, 5);
        if (typeof values.interval_minutes === 'number' && values.interval_minutes > 0) {
            intervalInput.value = String(values.interval_minutes);
        }
    }

    function setSaving(saving: boolean, text?: string): void {
        saveBtn.disabled = saving;
        if (saveLabel) saveLabel.textContent = text ?? saveLabelDefault;
    }

    async function initialise(): Promise<void> {
        if (isEdit) {
            setSaving(true, 'Loading…');
            try {
                const cfg = await api<Config>(`/api/configs/${configId}`);
                fillForm({
                    name: cfg.name,
                    enabled: Boolean(cfg.enabled),
                    timezone: cfg.timezone,
                    morning_start: cfg.morning_start,
                    morning_end: cfg.morning_end,
                    evening_start: cfg.evening_start,
                    evening_end: cfg.evening_end,
                    interval_minutes: cfg.interval_minutes,
                });
                places.origins = (cfg.origins ?? []).map(normalizePlace);
                places.destinations = (cfg.destinations ?? []).map(normalizePlace);
                renderPlaces('origins');
                renderPlaces('destinations');
                setSaving(false);
            } catch (err) {
                setSaving(true, saveLabelDefault);
                const message = err instanceof ApiError && err.status === 404
                    ? 'This configuration could not be found. It may have been deleted.'
                    : apiErrorMessage(err);
                showAlert(alertEl, message, 'danger');
            }
        } else {
            try {
                const defaults = await api<Settings>('/api/settings');
                fillForm(defaults);
            } catch {
                fillForm(FALLBACK_SETTINGS);
            }
        }
    }

    nameInput.addEventListener('input', () => {
        if (nameInput.value.trim()) {
            nameInput.classList.remove('is-invalid');
            setFieldError(nameError, null);
        }
    });

    form.addEventListener('submit', async (ev) => {
        ev.preventDefault();
        clearAlert(alertEl);
        setFieldError(nameError, null);
        setFieldError(scheduleError, null);
        setFieldError(originsError, null);
        setFieldError(destinationsError, null);
        nameInput.classList.remove('is-invalid');

        let firstInvalid: HTMLElement | null = null;

        const name = nameInput.value.trim();
        if (!name) {
            setFieldError(nameError, 'Give this config a name.');
            nameInput.classList.add('is-invalid');
            firstInvalid = nameInput;
        }

        let scheduleMessage = '';
        if (!morningStart.value || !morningEnd.value || !eveningStart.value || !eveningEnd.value) {
            scheduleMessage = 'Fill in all four schedule times.';
        } else if (morningStart.value >= morningEnd.value) {
            scheduleMessage = 'Morning end must be later than morning start.';
        } else if (eveningStart.value >= eveningEnd.value) {
            scheduleMessage = 'Evening end must be later than evening start.';
        }
        const interval = Number(intervalInput.value);
        if (!Number.isFinite(interval) || interval < 1 || !Number.isInteger(interval)) {
            scheduleMessage = scheduleMessage || 'Interval must be a whole number of minutes (1 or more).';
        }
        if (scheduleMessage) {
            setFieldError(scheduleError, scheduleMessage);
            firstInvalid = firstInvalid ?? morningStart;
        }

        if (places.origins.length === 0) {
            setFieldError(originsError, 'Add at least one origin.');
            firstInvalid = firstInvalid ?? qs<HTMLElement>('#origin-search');
        }
        if (places.destinations.length === 0) {
            setFieldError(destinationsError, 'Add at least one destination.');
            firstInvalid = firstInvalid ?? qs<HTMLElement>('#destination-search');
        }

        if (firstInvalid) {
            firstInvalid.focus();
            showAlert(alertEl, 'Check the highlighted fields before saving.', 'danger');
            return;
        }

        const payload = {
            name,
            enabled: enabledInput.checked,
            timezone: timezoneInput.value.trim() || 'Europe/Amsterdam',
            morning_start: morningStart.value,
            morning_end: morningEnd.value,
            evening_start: eveningStart.value,
            evening_end: eveningEnd.value,
            interval_minutes: interval,
            origins: places.origins.map((p) => ({ ...p })),
            destinations: places.destinations.map((p) => ({ ...p })),
        };

        setSaving(true, 'Saving…');
        try {
            if (isEdit) {
                await api<Config>(`/api/configs/${configId}`, { method: 'PUT', body: payload });
            } else {
                await api<Config>('/api/configs', { method: 'POST', body: payload });
            }
            showToast(isEdit ? 'Config saved.' : 'Config created.', 'success');
            window.location.href = '/configs';
        } catch (err) {
            showAlert(alertEl, apiErrorMessage(err), 'danger');
            setSaving(false);
            alertEl?.scrollIntoView({ behavior: 'smooth', block: 'center' });
        }
    });

    void initialise();
}
