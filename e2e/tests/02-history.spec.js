// The History page: one entity's fixes on the map and in the table, and
// deleting the ones selected.
import { test, expect, api, fixesOf, stats, day, midnight, num, expectFillsFrame } from './helpers.js';

const rows = (page) => page.locator('.fix-row');
const summary = (page) => page.locator('#history-summary');

test('all of an entity\'s history: the count is the server\'s, the newest first', async ({ page }, testInfo) => {
  const all = await fixesOf(testInfo, 'phone-jordan');
  expect(all.length).toBeGreaterThan(500);
  await page.goto('/#/history?entity=phone-jordan&range=all');
  await expect(summary(page)).toContainText(`Jordan · ${num(all.length)} fixes · about `);
  await expect(page.locator('#range')).toHaveValue('all');
  await expect(page).toHaveTitle('History of Jordan · Tracker');

  // Only the rows in view exist, however many fixes there are.
  const made = await rows(page).count();
  expect(made).toBeGreaterThan(5);
  expect(made).toBeLessThan(80);
  // The first row is the newest fix; scrolled to the end, the last is the oldest.
  const newest = all[all.length - 1], oldest = all[0];
  await expect(rows(page).first()).toHaveAttribute('data-id', String(newest.id));
  await expect(rows(page).first().locator('[role="cell"]').nth(3)).toHaveText(newest.lat.toFixed(5));
  await page.locator('#fix-scroll').evaluate((s) => { s.scrollTop = s.scrollHeight; });
  await expect(rows(page).last()).toHaveAttribute('data-id', String(oldest.id));
  await expect(rows(page).last()).toBeInViewport();
});

test('the page is as tall as the window leaves, and the fixes scroll in their box under its header', async ({ page }) => {
  await page.goto('/#/history?entity=phone-alex&range=7d');
  await expect(rows(page).first()).toBeVisible();
  await expectFillsFrame(page, '.history-page');
  // The header band stays at the top of the box, and the box is no wider than its rows need.
  const offset = () => page.locator('#fix-scroll').evaluate((s) => s.querySelector('.row.header').getBoundingClientRect().top - s.getBoundingClientRect().top);
  const resting = await offset();
  await page.locator('#fix-scroll').evaluate((s) => { s.scrollTop = 900; });
  await expect(rows(page).first()).not.toHaveAttribute('style', /top: 0px/);
  expect(await offset()).toBe(resting);
  expect(await page.locator('#fix-scroll').evaluate((s) => s.scrollWidth - s.clientWidth)).toBe(0);
  // Narrower, the controls take a line of their own in the title bar and the page gives up that much.
  await page.setViewportSize({ width: 900, height: 700 });
  await expect(page.locator('#topbar')).toHaveClass(/stacked/);
  await expectFillsFrame(page, '.history-page');
});

test('the range: presets, days of one\'s own, and the address keeps it', async ({ page }, testInfo) => {
  await page.goto('/#/history?entity=phone-alex');
  // Seven days unless the address says otherwise.
  await expect(page.locator('#range')).toHaveValue('7d');
  await expect(page.locator('#from')).toHaveValue(day(6));
  await expect(page.locator('#to')).toHaveValue(day(0));
  const week = await fixesOf(testInfo, 'phone-alex', `&from=${midnight(6).toISOString()}`);
  await expect(summary(page)).toContainText(`${num(week.length)} fixes`);

  await page.locator('#range').selectOption('yesterday');
  const yesterday = await fixesOf(testInfo, 'phone-alex', `&from=${midnight(1).toISOString()}&to=${midnight(0).toISOString()}`);
  await expect(summary(page)).toContainText(`${num(yesterday.length)} fixes`);
  await expect(page.locator('#from')).toHaveValue(day(1));
  await expect(page.locator('#to')).toHaveValue(day(1));
  await expect(page).toHaveURL(/entity=phone-alex&range=yesterday$/);

  // Days of one's own: both included.
  await page.locator('#from').fill(day(12));
  await page.locator('#to').fill(day(10));
  const three = await fixesOf(testInfo, 'phone-alex', `&from=${midnight(12).toISOString()}&to=${midnight(9).toISOString()}`);
  await expect(summary(page)).toContainText(`${num(three.length)} fixes`);
  await expect(page.locator('#range')).toHaveValue('custom');
  await expect(page).toHaveURL(new RegExp(`entity=phone-alex&from=${day(12)}&to=${day(10)}$`));
  // The address opens the same view.
  await page.reload();
  await expect(summary(page)).toContainText(`${num(three.length)} fixes`);
  await expect(page.locator('#from')).toHaveValue(day(12));
});

test('another entity is chosen in the title bar; one without fixes says so', async ({ page }) => {
  await page.goto('/#/history?entity=phone-alex&range=today');
  await expect(summary(page)).toContainText('Alex');
  const pick = page.locator('.history-entity input');
  await pick.click();
  await page.locator('.combo-opt', { hasText: 'VE2XYZ-9' }).click();
  await expect(summary(page)).toContainText('VE2XYZ-9 · ');
  await expect(page).toHaveURL(/entity=aprs-ve2xyz-9&range=today$/);
  // What the other source sent along shows as it came.
  await expect(rows(page).first()).toContainText('path: WIDE1-1,WIDE2-1, comment: mobile');

  await pick.click();
  await page.locator('.combo-opt', { hasText: 'Spare' }).click();
  await expect(page.locator('#history-empty')).toHaveText('Spare has not reported a position yet.');
  await expect(page.locator('#fix-scroll')).toBeHidden();
  await expect(page.locator('#btn-delete')).toBeDisabled();
});

test('a range with nothing in it offers all time', async ({ page }) => {
  // Jordan's newest fix is three hours old; a day far back has none.
  await page.goto(`/#/history?entity=phone-jordan&from=${day(200)}&to=${day(190)}`);
  await expect(page.locator('#history-empty')).toContainText('Jordan has no fixes in these days.');
  await page.locator('#btn-all-time').click();
  await expect(page.locator('#range')).toHaveValue('all');
  await expect(rows(page).first()).toBeVisible();
});

test('fixes that were queued say how late they arrived', async ({ page }, testInfo) => {
  // Two days ago Jordan's phone had no connection for an afternoon.
  const that = await fixesOf(testInfo, 'phone-jordan', `&from=${midnight(3).toISOString()}&to=${midnight(1).toISOString()}`);
  const late = that.filter((f) => Date.parse(f.received_at) - Date.parse(f.device_time) > 60_000);
  expect(late.length).toBeGreaterThan(5);
  await page.goto(`/#/history?entity=phone-jordan&from=${day(3)}&to=${day(2)}`);
  await expect(rows(page).first()).toBeVisible();
  const row = page.locator(`.fix-row[data-id="${late[late.length - 1].id}"]`);
  await page.locator('#fix-scroll').evaluate((s, top) => { s.scrollTop = top; }, 30 * (that.length - 1 - that.indexOf(late[late.length - 1])) - 60);
  await expect(row.locator('[role="cell"]').nth(2)).toHaveText(/^\+\d+ (min|h \d\d min)$/);
});

test('clicking a row points the map at the fix; its popup selects it', async ({ page }) => {
  await page.goto('/#/history?entity=phone-alex&range=today');
  const row = rows(page).nth(2);
  const time = await row.locator('[role="cell"]').nth(1).textContent();
  await row.locator('[role="cell"]').nth(1).click();
  await expect(row).toHaveClass(/focused/);
  const popup = page.locator('.leaflet-popup .fix-popup');
  await expect(popup.locator('dd').first()).toContainText(time);
  await expect(page.locator('#history-selected')).toHaveText('');
  await popup.getByRole('button', { name: 'Select', exact: true }).click();
  await expect(page.locator('#history-selected')).toHaveText('1 selected');
  await expect(row).toHaveClass(/selected/);
  await expect(row.locator('input[type="checkbox"]')).toBeChecked();
  await popup.getByRole('button', { name: 'Deselect' }).click();
  await expect(page.locator('#history-selected')).toHaveText('');
});

test('selecting: a row, a run of rows with Shift, all, none', async ({ page }, testInfo) => {
  const week = await fixesOf(testInfo, 'phone-alex', `&from=${midnight(6).toISOString()}`);
  await page.goto('/#/history?entity=phone-alex&range=7d');
  const box = (i) => rows(page).nth(i).locator('input[type="checkbox"]');
  const del = page.locator('#btn-delete');
  await expect(del).toBeDisabled();

  await box(1).click();
  await expect(page.locator('#history-selected')).toHaveText('1 selected');
  await expect(del).toBeEnabled();
  await expect(del).toHaveText('Delete selected (1)');
  await box(5).click({ modifiers: ['Shift'] });
  await expect(page.locator('#history-selected')).toHaveText('5 selected');
  for (const i of [1, 2, 3, 4, 5]) await expect(box(i)).toBeChecked();
  await expect(box(0)).not.toBeChecked();
  await expect(box(6)).not.toBeChecked();
  // Shift+click on a ticked row clears the run.
  await box(3).click({ modifiers: ['Shift'] });
  await expect(page.locator('#history-selected')).toHaveText('2 selected');

  const all = page.locator('#select-all');
  await expect(all).toHaveJSProperty('indeterminate', true);
  await all.click();
  await expect(page.locator('#history-selected')).toHaveText(`${num(week.length)} selected`);
  await expect(all).toBeChecked();
  await page.locator('#btn-clear').click();
  await expect(page.locator('#history-selected')).toHaveText('');
  await expect(all).not.toBeChecked();
  await expect(del).toBeDisabled();
  await expect(page.locator('#btn-clear')).toBeHidden();
});

test('selecting by area: a box drawn on the map selects the fixes in it', async ({ page }, testInfo) => {
  const all = await fixesOf(testInfo, 'aprs-ve2xyz-9');
  await page.goto('/#/history?entity=aprs-ve2xyz-9&range=all');
  await expect(summary(page)).toContainText(`${all.length} fixes`);
  const map = await page.locator('#map').boundingBox();
  const drag = async (x0, y0, x1, y1) => {
    await page.mouse.move(map.x + map.width * x0, map.y + map.height * y0);
    await page.mouse.down();
    await page.mouse.move(map.x + map.width * x1, map.y + map.height * y1, { steps: 8 });
    await page.mouse.up();
  };
  // The track is fitted to the map: a box over all of it takes every fix.
  await page.locator('#btn-area').click();
  await expect(page.locator('#btn-area')).toHaveAttribute('aria-pressed', 'true');
  await drag(0.02, 0.02, 0.98, 0.98);
  await expect(page.locator('#history-selected')).toHaveText(`${all.length} selected`);
  await expect(page.locator('#toast')).toHaveText(`${all.length} fixes in the box selected.`);
  // One box, then the map drags again.
  await expect(page.locator('#btn-area')).toHaveAttribute('aria-pressed', 'false');

  // A box over the left half takes some and not all; with Shift there is no need for the button.
  await page.locator('#btn-clear').click();
  await page.keyboard.down('Shift');
  await drag(0.02, 0.02, 0.5, 0.98);
  await page.keyboard.up('Shift');
  const picked = Number((await page.locator('#history-selected').textContent()).split(' ')[0]);
  expect(picked).toBeGreaterThan(0);
  expect(picked).toBeLessThan(all.length);

  // Escape leaves the mode without selecting.
  await page.locator('#btn-clear').click();
  await page.locator('#btn-area').click();
  await page.keyboard.press('Escape');
  await expect(page.locator('#btn-area')).toHaveAttribute('aria-pressed', 'false');
  await expect(page.locator('#history-selected')).toHaveText('');
  // Nothing was deleted by any of this.
  expect((await fixesOf(testInfo, 'aprs-ve2xyz-9')).length).toBe(all.length);
});

test('deleting the selected fixes: asked first, then gone from the server', async ({ page }, testInfo) => {
  const before = await fixesOf(testInfo, 'phone-jordan');
  await page.goto('/#/history?entity=phone-jordan&range=all');
  await expect(summary(page)).toContainText(`${num(before.length)} fixes`);
  const box = (i) => rows(page).nth(i).locator('input[type="checkbox"]');
  // Rows 1 to 3: not the newest fix, the three before it.
  await box(1).click();
  await box(3).click({ modifiers: ['Shift'] });
  const doomed = before.slice(-4, -1).map((f) => f.id);

  // Cancel deletes nothing.
  await page.locator('#btn-delete').click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('Delete 3 fixes?');
  await expect(dialog).toContainText('The 3 selected fixes of Jordan will be deleted from the server for good. This cannot be undone.');
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  expect((await fixesOf(testInfo, 'phone-jordan')).length).toBe(before.length);
  await expect(page.locator('#history-selected')).toHaveText('3 selected');

  await page.locator('#btn-delete').click();
  await dialog.getByRole('button', { name: 'Delete', exact: true }).click();
  await expect(page.locator('#toast')).toHaveText('Deleted 3 fixes of Jordan.');
  await expect(summary(page)).toContainText(`${num(before.length - 3)} fixes`);
  await expect(page.locator('#history-selected')).toHaveText('');
  for (const id of doomed) await expect(page.locator(`.fix-row[data-id="${id}"]`)).toHaveCount(0);

  const after = await fixesOf(testInfo, 'phone-jordan');
  expect(after.length).toBe(before.length - 3);
  expect(after.some((f) => doomed.includes(f.id))).toBe(false);
  // The newest was not among them: the entity's latest fix is what it was.
  expect(after[after.length - 1].id).toBe(before[before.length - 1].id);
  expect((await stats(testInfo))['phone-jordan'].fixes).toBe(before.length - 3);
});

test('deleting the newest fix moves the entity\'s latest position back', async ({ page }, testInfo) => {
  const before = await fixesOf(testInfo, 'aprs-ve2xyz-9');
  await page.goto('/#/history?entity=aprs-ve2xyz-9&range=all');
  await rows(page).first().locator('input[type="checkbox"]').click();
  await page.locator('#btn-delete').click();
  await page.getByRole('dialog').getByRole('button', { name: 'Delete', exact: true }).click();
  await expect(page.locator('#toast')).toHaveText('Deleted 1 fix of VE2XYZ-9.');
  const { data } = await api(testInfo, 'phones', 'GET', '/api/entities/aprs-ve2xyz-9');
  expect(data.latest.id).toBe(before[before.length - 2].id);
});
