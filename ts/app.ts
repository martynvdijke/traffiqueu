import { initConfigForm } from './config-form';
import { initConfigs } from './configs';
import { initDashboard } from './dashboard';
import { initSettings } from './settings';
import { initTheme } from './theme';

function boot(): void {
    initTheme();

    const page = document.body.dataset.page ?? '';
    switch (page) {
        case 'dashboard':
            initDashboard();
            break;
        case 'configs':
            initConfigs();
            break;
        case 'config-form':
            initConfigForm();
            break;
        case 'settings':
            initSettings();
            break;
        default:
            break;
    }
}

if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', boot);
} else {
    boot();
}
