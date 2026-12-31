export function qs<T extends Element = HTMLElement>(selector: string, root: ParentNode = document): T | null {
    return root.querySelector<T>(selector);
}

export function qsa<T extends Element = HTMLElement>(selector: string, root: ParentNode = document): T[] {
    return Array.from(root.querySelectorAll<T>(selector));
}

export function requireEl<T extends Element>(selector: string, root: ParentNode = document): T {
    const el = root.querySelector<T>(selector);
    if (!el) throw new Error(`Traffiqueu: required element not found: ${selector}`);
    return el;
}

export function escapeHtml(value: unknown): string {
    return String(value ?? '')
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;')
        .replace(/'/g, '&#39;');
}

type AlertVariant = 'danger' | 'success' | 'info' | 'warning';

const ALERT_ICON: Record<AlertVariant, string> = {
    danger: 'fa-circle-exclamation',
    success: 'fa-circle-check',
    info: 'fa-circle-info',
    warning: 'fa-triangle-exclamation',
};

export function showAlert(container: Element | null, message: string, variant: AlertVariant = 'danger'): void {
    if (!container) return;
    container.innerHTML = `<div class="alert alert-${variant}" role="${variant === 'danger' ? 'alert' : 'status'}"><i class="fa-solid ${ALERT_ICON[variant]} me-2" aria-hidden="true"></i>${escapeHtml(message)}</div>`;
    container.classList.remove('d-none');
}

export function clearAlert(container: Element | null): void {
    if (!container) return;
    container.innerHTML = '';
    container.classList.add('d-none');
}

export function showToast(message: string, variant: 'success' | 'danger' | 'info' = 'info'): void {
    const region = qs('#toast-region');
    if (!region) return;
    const item = document.createElement('div');
    item.className = `toast-item ${variant}`;
    const icon = document.createElement('i');
    icon.className = `fa-solid ${variant === 'success' ? 'fa-circle-check' : variant === 'danger' ? 'fa-circle-exclamation' : 'fa-circle-info'}`;
    icon.setAttribute('aria-hidden', 'true');
    const text = document.createElement('span');
    text.textContent = message;
    item.append(icon, text);
    region.appendChild(item);
    window.setTimeout(() => {
        item.remove();
    }, 4500);
}

/** Formats seconds as m:ss (e.g. 754 -> "12:34"). Returns an em dash for no data. */
export function formatDuration(seconds: number | null | undefined): string {
    if (seconds === null || seconds === undefined || !Number.isFinite(seconds)) return '—';
    const total = Math.max(0, Math.round(seconds));
    const mins = Math.floor(total / 60);
    const secs = total % 60;
    return `${mins}:${String(secs).padStart(2, '0')}`;
}

export function durationAria(seconds: number | null | undefined): string {
    if (seconds === null || seconds === undefined || !Number.isFinite(seconds)) return 'no data';
    const total = Math.max(0, Math.round(seconds));
    const mins = Math.floor(total / 60);
    const secs = total % 60;
    if (mins <= 0) return `${secs} seconds`;
    if (secs === 0) return `${mins} minutes`;
    return `${mins} minutes ${secs} seconds`;
}

function parseISODate(dateStr: string): Date {
    return new Date(`${dateStr}T00:00:00Z`);
}

export function isValidISODate(value: string): boolean {
    if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return false;
    const d = parseISODate(value);
    if (Number.isNaN(d.getTime())) return false;
    return d.toISOString().slice(0, 10) === value;
}

export function formatDayShort(dateStr: string): string {
    const d = parseISODate(dateStr);
    if (Number.isNaN(d.getTime())) return dateStr;
    try {
        return new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', timeZone: 'UTC' }).format(d);
    } catch {
        return dateStr;
    }
}

export function formatDayLong(dateStr: string): string {
    const d = parseISODate(dateStr);
    if (Number.isNaN(d.getTime())) return dateStr;
    try {
        return new Intl.DateTimeFormat(undefined, { weekday: 'short', month: 'short', day: 'numeric', timeZone: 'UTC' }).format(d);
    } catch {
        return dateStr;
    }
}

/** Today's calendar date (YYYY-MM-DD) in the given IANA timezone, falling back to the browser's zone. */
export function todayInTimeZone(timeZone?: string): string {
    if (timeZone) {
        try {
            const parts = new Intl.DateTimeFormat('en-CA', {
                timeZone,
                year: 'numeric',
                month: '2-digit',
                day: '2-digit',
            }).formatToParts(new Date());
            const get = (type: string): string => parts.find((p) => p.type === type)?.value ?? '';
            const y = get('year');
            const m = get('month');
            const d = get('day');
            if (y && m && d) return `${y}-${m}-${d}`;
        } catch {
            /* invalid timezone: fall through */
        }
    }
    const now = new Date();
    const y = now.getFullYear();
    const m = String(now.getMonth() + 1).padStart(2, '0');
    const d = String(now.getDate()).padStart(2, '0');
    return `${y}-${m}-${d}`;
}

export function addDaysISO(dateStr: string, days: number): string {
    const d = parseISODate(dateStr);
    if (Number.isNaN(d.getTime())) return dateStr;
    d.setUTCDate(d.getUTCDate() + days);
    return d.toISOString().slice(0, 10);
}

export function formatDateTime(iso: string | null | undefined, timeZone?: string): string {
    if (!iso) return '—';
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return iso;
    const options: Intl.DateTimeFormatOptions = {
        month: 'short',
        day: 'numeric',
        hour: '2-digit',
        minute: '2-digit',
        hour12: false,
    };
    try {
        return new Intl.DateTimeFormat(undefined, { ...options, timeZone: timeZone || undefined }).format(d);
    } catch {
        return new Intl.DateTimeFormat(undefined, options).format(d);
    }
}

export function formatTimeOnly(iso: string | null | undefined, timeZone?: string): string {
    if (!iso) return '—';
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return '—';
    const options: Intl.DateTimeFormatOptions = {
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
        hour12: false,
    };
    try {
        return new Intl.DateTimeFormat(undefined, { ...options, timeZone: timeZone || undefined }).format(d);
    } catch {
        return new Intl.DateTimeFormat(undefined, options).format(d);
    }
}

export function debounce<A extends unknown[]>(fn: (...args: A) => void, wait: number): (...args: A) => void {
    let timer: number | undefined;
    return (...args: A): void => {
        if (timer !== undefined) window.clearTimeout(timer);
        timer = window.setTimeout(() => {
            timer = undefined;
            fn(...args);
        }, wait);
    };
}
