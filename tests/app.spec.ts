import { test, expect } from '@playwright/test';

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
});
