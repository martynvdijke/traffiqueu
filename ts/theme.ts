type Theme = 'light' | 'dark';

function readStoredTheme(): Theme | null {
    try {
        const raw = localStorage.getItem('traffiqueu-theme');
        if (raw === 'light' || raw === 'dark') return raw;
    } catch {
        /* storage unavailable */
    }
    return null;
}

function preferredTheme(): Theme {
    return window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

function applyTheme(theme: Theme, buttons: HTMLButtonElement[]): void {
    document.documentElement.setAttribute('data-bs-theme', theme);
    const next = theme === 'dark' ? 'light' : 'dark';
    buttons.forEach((btn) => {
        btn.setAttribute('aria-label', `Switch to ${next} theme`);
        btn.setAttribute('title', `Switch to ${next} theme`);
        const icon = btn.querySelector<HTMLElement>('i');
        if (icon) icon.className = theme === 'dark' ? 'fa-solid fa-sun' : 'fa-solid fa-moon';
    });
    const meta = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]');
    if (meta) meta.content = theme === 'dark' ? '#0e1413' : '#145c52';
}

export function initTheme(): void {
    const buttons = Array.from(document.querySelectorAll<HTMLButtonElement>('[data-theme-toggle]'));
    let current: Theme = readStoredTheme() ?? preferredTheme();
    applyTheme(current, buttons);

    buttons.forEach((btn) => {
        btn.addEventListener('click', () => {
            current = current === 'dark' ? 'light' : 'dark';
            try {
                localStorage.setItem('traffiqueu-theme', current);
            } catch {
                /* storage unavailable */
            }
            applyTheme(current, buttons);
        });
    });

    // Keep following the OS only while the user has not chosen a theme explicitly.
    if (window.matchMedia) {
        const mq = window.matchMedia('(prefers-color-scheme: dark)');
        const onChange = (ev: MediaQueryListEvent): void => {
            if (readStoredTheme() !== null) return;
            current = ev.matches ? 'dark' : 'light';
            applyTheme(current, buttons);
        };
        if (typeof mq.addEventListener === 'function') mq.addEventListener('change', onChange);
    }
}
