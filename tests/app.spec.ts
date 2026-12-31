import { test, expect } from '@playwright/test';

function todayInZone(timeZone: string): string {
    const parts = new Intl.DateTimeFormat('en-CA', {
        timeZone,
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
    }).formatToParts(new Date());
    const get = (type: string): string => parts.find((p) => p.type === type)?.value ?? '';
    return `${get('year')}-${get('month')}-${get('day')}`;
}

// These tests run serially against a fresh in-memory database (see playwright.config.ts).
test.describe.serial('Traffiqueu local mode', () => {
    test('shows the empty dashboard with a create CTA', async ({ page }) => {
        await page.goto('/');

        await expect(page.getByRole('heading', { level: 1, name: 'Dashboard' })).toBeVisible();
        await expect(page.getByTestId('local-mode')).toBeVisible();
        await expect(page.locator('#dashboard-empty')).toBeVisible();
        await expect(
            page.locator('#dashboard-empty').getByRole('link', { name: /Create your first config/i }),
        ).toHaveAttribute('href', '/configs/new');
        await expect(page.locator('#dashboard-main')).toBeHidden();

        // Status strip is available even without a config.
        await expect(page.locator('#status-strip')).toBeVisible();
        await expect(page.locator('#status-api')).toContainText('Google API key not configured');
        await expect(page.locator('#status-hint')).toContainText(/create a config/i);
    });

    test('configures a route via the API and renders it on the dashboard', async ({ page, request }) => {
        const response = await request.post('/api/configs', {
            data: {
                name: 'Home to Office',
                enabled: true,
                origins: [{ place_id: 'origin-1', label: 'Home', latitude: 52.37, longitude: 4.89 }],
                destinations: [{ place_id: 'dest-1', label: 'Office', latitude: 52.39, longitude: 4.92 }],
            },
        });
        expect(response.status()).toBe(201);
        const config = await response.json();
        expect(config.id).toBeGreaterThan(0);

        await page.goto(`/?config=${config.id}`);

        await expect(page.locator('#dashboard-main')).toBeVisible();
        await expect(page.locator('#config-select')).toContainText('Home to Office');
        await expect(page.locator('#pairs-list')).toContainText('Home → Office');
        await expect(page.locator('#main-chart')).toBeVisible();
        await expect(page.locator('#stat-morning')).toBeVisible();
        await expect(page.locator('#export-raw')).toHaveAttribute('href', new RegExp(`config_id=${config.id}`));
        await expect(page.locator('#export-summary')).toHaveAttribute('href', new RegExp(`config_id=${config.id}`));

        await page.goto('/configs');
        const card = page.locator('.config-card', { hasText: 'Home to Office' });
        await expect(card).toBeVisible();
        await expect(card.getByRole('link', { name: 'Edit' })).toHaveAttribute('href', `/configs/${config.id}/edit`);
    });

    test('saves global settings and seeds a new config form from them', async ({ page }) => {
        await page.goto('/settings');
        await expect(page.locator('#settings-fields')).toBeVisible();

        await page.fill('#settings-interval', '20');
        await page.fill('#settings-morning-start', '07:15');
        await page.fill('#settings-morning-end', '09:15');
        await page.locator('#save-settings').click();
        await expect(page.locator('#settings-alert')).toContainText('Defaults saved');

        await page.goto('/configs/new');
        await expect(page.locator('#timezone')).toHaveValue('Europe/Amsterdam');
        await expect(page.locator('#interval')).toHaveValue('20');
        await expect(page.locator('#morning-start')).toHaveValue('07:15');
        await expect(page.locator('#morning-end')).toHaveValue('09:15');

        // Submitting an empty form surfaces inline validation instead of calling the API.
        await page.locator('#save-config').click();
        await expect(page.locator('#name-error')).toContainText('Give this config a name');
        await expect(page.locator('#origins-error')).toContainText('Add at least one origin');
        await expect(page.locator('#destinations-error')).toContainText('Add at least one destination');
    });

    test('dashboard shows run status, Today preset, delta placeholder and pair-filtered exports', async ({ page, request }) => {
        const listResponse = await request.get('/api/configs');
        expect(listResponse.ok()).toBeTruthy();
        const { configs } = (await listResponse.json()) as { configs: Array<{ id: number; name: string }> };
        const home = configs.find((c) => c.name === 'Home to Office');
        expect(home).toBeTruthy();
        if (!home) return;

        await page.goto(`/?config=${home.id}`);
        await expect(page.locator('#dashboard-main')).toBeVisible();

        // Status strip: API key is absent during tests, no runs yet and a next slot is shown.
        await expect(page.locator('#status-strip')).toBeVisible();
        await expect(page.locator('#status-api')).toContainText('Google API key not configured');
        await expect(page.locator('#status-last')).toContainText('No runs yet');
        await expect(page.locator('#status-next')).toContainText(/Morning|Evening|Paused|No upcoming/);

        // No measurements yet: delta falls back to the explicit empty-history text.
        await expect(page.locator('#delta-morning')).toContainText('Not enough history');
        await expect(page.locator('#delta-evening')).toContainText('Not enough history');

        // Today preset computes the date in the config timezone and drives the URL/refetch.
        const today = todayInZone('Europe/Amsterdam');
        const todayBtn = page.locator('[data-range="today"]');
        await todayBtn.click();
        await expect(page).toHaveURL(new RegExp(`from=${today}`));
        await expect(page).toHaveURL(new RegExp(`to=${today}`));
        await expect(page.locator('#range-from')).toHaveValue(today);
        await expect(page.locator('#range-to')).toHaveValue(today);
        await expect(todayBtn).toHaveAttribute('aria-pressed', 'true');

        // A selected pair narrows both CSV export links, and deselecting clears the params.
        const firstPair = page.locator('#pairs-list .pair-card').first();
        await expect(firstPair).toBeVisible();
        await expect(firstPair).toHaveAttribute('aria-pressed', 'true');
        await expect(page.locator('#export-raw')).toHaveAttribute('href', /origin_index=0&destination_index=0/);
        await expect(page.locator('#export-summary')).toHaveAttribute('href', /origin_index=0&destination_index=0/);
        await expect(page.locator('#export-raw')).toHaveAttribute('aria-label', /selected pair/i);
        await expect(page.locator('#export-summary')).toHaveAttribute('aria-label', /selected pair/i);
        await expect(page.locator('#export-note')).toContainText(/selected pair/i);

        await firstPair.click();
        await expect(firstPair).toHaveAttribute('aria-pressed', 'false');
        await expect(page.locator('#export-raw')).not.toHaveAttribute('href', /origin_index=/);
        await expect(page.locator('#export-summary')).not.toHaveAttribute('href', /destination_index=/);
        await expect(page.locator('#export-raw')).toHaveAttribute('aria-label', /^Export raw CSV$/);
        await expect(page.locator('#export-note')).toBeHidden();

        await firstPair.click();
        await expect(firstPair).toHaveAttribute('aria-pressed', 'true');
        await expect(page.locator('#export-raw')).toHaveAttribute('href', /origin_index=0&destination_index=0/);

        // Dashboard Run now queues manual runs and refreshes status.
        await page.locator('#run-now').click();
        await expect(page.locator('#toast-region')).toContainText(/Run queued/i);
        await expect(page.locator('#status-last')).toContainText(/Manual/i);
    });

    test('config cards support run now, pause/resume and duplicate', async ({ page }) => {
        await page.goto('/configs');
        const originalCard = page
            .locator('.config-card')
            .filter({ has: page.getByRole('heading', { name: 'Home to Office', exact: true }) });
        await expect(originalCard).toBeVisible();
        await expect(originalCard.locator('[data-config-status]')).toHaveText('Active');

        // Run now queues runs even though the Google API key is missing.
        await originalCard.getByRole('button', { name: /Run now/i }).click();
        await expect(page.locator('#toast-region')).toContainText(/Run queued for “Home to Office”/i);

        // Quick pause toggle.
        await originalCard.getByRole('button', { name: 'Pause config' }).click();
        await expect(originalCard.locator('[data-config-status]')).toHaveText('Paused');
        await expect(originalCard.getByRole('button', { name: 'Resume config' })).toBeVisible();

        // Quick resume toggle.
        await originalCard.getByRole('button', { name: 'Resume config' }).click();
        await expect(originalCard.locator('[data-config-status]')).toHaveText('Active');
        await expect(originalCard.getByRole('button', { name: 'Pause config' })).toBeVisible();

        // Duplicate creates a paused copy and reloads the list.
        await originalCard.getByRole('button', { name: /Duplicate/i }).click();
        const copyCard = page
            .locator('.config-card')
            .filter({ has: page.getByRole('heading', { name: 'Home to Office (copy)', exact: true }) });
        await expect(copyCard).toBeVisible();
        await expect(copyCard.locator('[data-config-status]')).toHaveText('Paused');
        await expect(page.locator('#toast-region')).toContainText(/paused copy/i);
    });
});
