// The web UI as the portal mounts it: under /tracker/, with the portal one
// level up (prefix-proxy.js stands in for it). Every address the UI uses is
// relative, so nothing may be asked for outside the prefix but the portal's
// own session. (The earlier specs have emptied the database: this one adds
// what it shows.)
import { test, expect, api, installation } from './helpers.js';

test('under /tracker/: pages, API and files all stay under the prefix', async ({ page, tiles }, testInfo) => {
  const { prefix } = installation(testInfo);
  expect((await api(testInfo, 'phones', 'PUT', '/api/entities/phone-robin', { name: 'Robin\'s phone' })).status).toBe(200);
  expect((await api(testInfo, 'phones', 'POST', '/api/entities/phone-robin/fixes', [
    { lat: 45.5017, lon: -73.5673, accuracy_m: 8 }, { lat: 45.5027, lon: -73.5683, accuracy_m: 8 }, { lat: 45.5037, lon: -73.5693, accuracy_m: 8 },
  ])).status).toBe(201);

  const paths = [];
  page.on('request', (r) => { const u = new URL(r.url()); if (u.origin === prefix) paths.push(u.pathname); });

  await page.goto(`${prefix}/tracker/`);
  await expect(page).toHaveURL(`${prefix}/tracker/#/map`);
  await expect(page.locator('.entity-item', { hasText: 'Robin\'s phone' })).toBeVisible();
  await expect(page.locator('.entity-marker')).toHaveCount(1);
  await expect.poll(() => tiles.length).toBeGreaterThan(0);

  // Who is logged in: the tracker says (api/me, under the prefix), from the portal's users.
  await expect(page.locator('#user-menu')).toHaveText('Alex');
  await page.locator('#user-menu').click();
  await expect(page.getByRole('menuitem', { name: 'Log out' })).toBeVisible();
  await page.keyboard.press('Escape');
  // The way to the other apps.
  await page.locator('#btn-burrow').click();
  await expect(page.getByRole('menuitem', { name: 'Burrow home' })).toBeVisible();
  await expect(page.getByRole('menuitem', { name: /Squirrel/ })).toBeVisible();
  await page.keyboard.press('Escape');

  // The other pages, and a delete, through the prefix.
  await page.locator('#nav a', { hasText: 'History' }).click();
  await expect(page.locator('#history-summary')).toContainText('Robin\'s phone · 3 fixes');
  await page.locator('.fix-row').nth(1).locator('input[type="checkbox"]').click();
  await page.locator('#btn-delete').click();
  await page.getByRole('dialog').getByRole('button', { name: 'Delete', exact: true }).click();
  await expect(page.locator('#toast')).toHaveText('Deleted 1 fix of Robin\'s phone.');
  await page.locator('#nav a', { hasText: 'Data' }).click();
  await expect(page.locator('#data-table .row[data-id="phone-robin"] [role="cell"]').nth(4)).toHaveText('2');

  // Everything asked of this host was under the prefix, but the portal's session.
  const outside = [...new Set(paths.filter((p) => !p.startsWith('/tracker/')))];
  expect(outside).toEqual(['/api/session']);
  expect(paths.some((p) => p.startsWith('/tracker/_ui/'))).toBe(true);
  expect(paths.some((p) => p.startsWith('/tracker/api/'))).toBe(true);
});

test('logging out goes to the portal', async ({ page }, testInfo) => {
  const { prefix } = installation(testInfo);
  await page.goto(`${prefix}/tracker/#/data`);
  await page.locator('#user-menu').click();
  await page.getByRole('menuitem', { name: 'Log out' }).click();
  await expect(page.locator('#portal')).toHaveText('The portal');
});
