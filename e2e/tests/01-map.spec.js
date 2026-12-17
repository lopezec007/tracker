// The Map page: where every entity is now.
import { test, expect, api, installation, expectFillsFrame } from './helpers.js';

test('the title bar is the shared one, with the tracker\'s pages', async ({ page }) => {
  await page.goto('/');
  await expect(page).toHaveURL(/#\/map$/);
  await expect(page.locator('.brand')).toHaveText('Tracker');
  await expect(page.locator('#nav a')).toHaveText(['Map', 'History', 'Data']);
  await expect(page.locator('#nav a[aria-current="page"]')).toHaveText('Map');
  await expect(page.locator('#app-version')).toHaveText(/^v\d+\.\d+\.\d+$/);
  // No portal here: the user is the development one the server made up.
  await expect(page.locator('#user-menu')).toHaveText('Alex');
  await expect(page).toHaveTitle('Map · Tracker');
});

test('the page is as tall as the window leaves under the title bar, at any width', async ({ page }) => {
  await page.goto('/#/map');
  await expect(page.locator('.entity-item')).toHaveCount(4);
  await expectFillsFrame(page, '.map-page');
  // Narrow: the page's controls have a line of their own in the title bar, and the list is under the map.
  await page.setViewportSize({ width: 400, height: 700 });
  await expect(page.locator('#topbar')).toHaveClass(/stacked/);
  await expectFillsFrame(page, '.map-page');
});

test('every entity is listed and, when it has a position, on the map', async ({ page, tiles }) => {
  await page.goto('/#/map');
  const items = page.locator('.entity-item');
  await expect(items).toHaveCount(4);
  // By name, as the server orders them.
  await expect(page.locator('.entity-item-name')).toHaveText(['Alex', 'Jordan', 'Spare', 'VE2XYZ-9']);
  await expect(items.nth(0).locator('.entity-item-age')).toHaveText(/^(just now|\d+ min ago)$/);
  await expect(items.nth(1).locator('.entity-item-age')).toHaveText('3 h ago');
  await expect(items.nth(1)).toHaveClass(/stale/);
  // One that never reported has no position to go to.
  await expect(items.nth(2)).toBeDisabled();
  await expect(items.nth(2).locator('.entity-item-age')).toHaveText('no position yet');

  await expect(page.locator('.entity-marker')).toHaveCount(3);
  await expect(page.locator('.entity-marker .entity-name')).toHaveText(['Alex', 'Jordan', 'VE2XYZ-9'], { ignoreCase: false });
  // Alex is moving: an arrow on the marker. Jordan is lying still: none.
  await expect(page.locator('.entity-marker', { hasText: 'Alex' }).locator('.entity-arrow')).toHaveCount(1);
  await expect(page.locator('.entity-marker', { hasText: 'Jordan' }).locator('.entity-arrow')).toHaveCount(0);

  // The basemap is OpenStreetMap's, credited, from the tile server the server names.
  await expect(page.locator('.leaflet-control-attribution')).toContainText('OpenStreetMap');
  await expect(page.locator('.leaflet-control-attribution a[href="https://www.openstreetmap.org/copyright"]')).toBeVisible();
  await expect.poll(() => tiles.length).toBeGreaterThan(3);
  expect(tiles.every((t) => /^https:\/\/tiles\.test\/\d+\/\d+\/\d+\.png$/.test(t.url))).toBe(true);
});

test('a tile is asked for with the site as its Referer, and never the page\'s path', async ({ page, tiles }, testInfo) => {
  // OpenStreetMap's tile servers refuse requests from web pages that say
  // nothing of where they come from, and the pages are served with a policy
  // that says nothing to other sites: the tiles alone carry the origin.
  await page.goto('/#/map?entity=phone-alex');
  await expect.poll(() => tiles.length).toBeGreaterThan(3);
  const origin = `${installation(testInfo).web}/`;
  expect([...new Set(tiles.map((t) => t.referer))]).toEqual([origin]);
});

test('choosing an entity goes to it and says what its latest fix holds', async ({ page }) => {
  await page.goto('/#/map');
  await page.locator('.entity-item', { hasText: 'Alex' }).click();
  await expect(page).toHaveURL(/#\/map\?entity=phone-alex$/);
  await expect(page.locator('.entity-item', { hasText: 'Alex' })).toHaveAttribute('aria-current', 'true');
  const popup = page.locator('.leaflet-popup .fix-popup');
  await expect(popup.locator('.fix-popup-title')).toHaveText('Alex');
  await expect(popup.locator('dt')).toContainText(['Time', 'Position', 'Accuracy', 'Altitude', 'Speed', 'Heading', 'Battery', 'Source', 'Owner', 'Details']);
  await expect(popup.locator('dd').nth(8)).toHaveText('Alex'); // whose it is: the portal's user, not the entity's name
  await expect(popup.locator('dd').nth(0)).toHaveText(/^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d \((just now|\d+ min ago)\)$/);
  await expect(popup.locator('dd').nth(1)).toHaveText(/^45\.\d{5}, -73\.\d{5}$/);
  await expect(popup).toContainText('provider: gps');
  // From there to its history.
  await popup.getByRole('link', { name: 'History' }).click();
  await expect(page).toHaveURL(/#\/history\?entity=phone-alex/);
  await expect(page.locator('#history-summary')).toContainText('Alex');
});

test('a new fix shows after a refresh, and the map keeps its view', async ({ page }, testInfo) => {
  await page.goto('/#/map');
  const jordan = page.locator('.entity-item', { hasText: 'Jordan' });
  await expect(jordan.locator('.entity-item-age')).toHaveText('3 h ago');
  const res = await api(testInfo, 'phones', 'POST', '/api/entities/phone-jordan/fixes',
    [{ device_time: new Date().toISOString(), lat: 45.4712, lon: -73.6121, accuracy_m: 9, battery_pct: 61 }]);
  expect(res.status).toBe(201);
  await page.locator('#btn-refresh').click();
  await expect(jordan.locator('.entity-item-age')).toHaveText('just now');
  await expect(jordan.locator('.entity-item-facts')).toHaveText('±9 m · 61%');
  await expect(jordan).not.toHaveClass(/stale/);
  await expect(page.locator('#map-updated')).toHaveText(/^Updated \d\d:\d\d:\d\d$/);
  // Put back: the later specs count Jordan's fixes.
  const added = res.data.latest.id;
  expect((await api(testInfo, 'web', 'POST', '/api/fixes/delete', { entity_id: 'phone-jordan', ids: [added] })).data.deleted).toBe(1);
});
