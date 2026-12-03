// The Data page: how much the server holds, and deleting it in bulk: by date,
// all of an entity's fixes, an entity itself, and by date for every entity.
import { test, expect, api, fixesOf, stats, day, midnight, num } from './helpers.js';

const row = (page, id) => page.locator(`#data-table .row[data-id="${id}"]`);
const cells = (page, id) => row(page, id).locator('[role="cell"]');
const dialog = (page) => page.getByRole('dialog');
const count = (page) => page.locator('#del-count');
const confirm = (page) => dialog(page).getByRole('button', { name: 'Delete', exact: true });
const open = (page, id) => row(page, id).getByRole('button', { name: /^Delete data of / }).click();

test('every entity with what the server holds of it', async ({ page }, testInfo) => {
  const st = await stats(testInfo);
  await page.goto('/#/data');
  await expect(page.locator('#data-table .row[data-id]')).toHaveCount(4);
  await expect(cells(page, 'phone-alex').nth(0)).toHaveText('Alex');
  await expect(cells(page, 'phone-alex').nth(2)).toHaveText('phone');
  await expect(cells(page, 'phone-alex').nth(3)).toHaveText('phone-alex');
  await expect(cells(page, 'phone-alex').nth(4)).toHaveText(num(st['phone-alex'].fixes));
  await expect(cells(page, 'phone-alex').nth(5)).toHaveText(/^\d{4}-\d\d-\d\d \d\d:\d\d$/);
  await expect(cells(page, 'aprs-ve2xyz-9').nth(2)).toHaveText('aprs');
  await expect(cells(page, 'phone-spare').nth(4)).toHaveText('0');
  await expect(cells(page, 'phone-spare').nth(5)).toHaveText('none');
  await expect(cells(page, 'phone-spare').nth(6)).toHaveText('none');
  const total = Object.values(st).reduce((n, e) => n + e.fixes, 0);
  await expect(page.locator('#data-table .total-row [role="cell"]').nth(0)).toHaveText('4 entities');
  await expect(page.locator('#data-table .total-row [role="cell"]').nth(4)).toHaveText(num(total));
  // From a row to that entity's whole history.
  await row(page, 'phone-jordan').getByRole('link', { name: 'History of Jordan' }).click();
  await expect(page).toHaveURL(/#\/history\?entity=phone-jordan&range=all$/);
});

test('whose an entity is: shown, and changed, from the portal\'s users', async ({ page }, testInfo) => {
  const { data: users } = await api(testInfo, 'web', 'GET', '/api/users');
  const jordan = users.find((u) => u.name === 'Jordan').id;
  const ownerOnServer = async (id) => (await api(testInfo, 'phones', 'GET', `/api/entities/${id}`)).data.owner_id;
  await page.goto('/#/data');
  const owner = (id) => row(page, id).getByRole('combobox');
  // The demo data: each person's phone is theirs, the station and the spare phone nobody's.
  await expect(owner('phone-alex')).toHaveValue('Alex');
  await expect(owner('phone-jordan')).toHaveValue('Jordan');
  await expect(owner('aprs-ve2xyz-9')).toHaveValue('');
  await expect(owner('phone-spare')).toHaveValue('');
  await expect(owner('phone-spare')).toHaveAttribute('placeholder', 'Nobody');
  await expect(owner('phone-spare')).toHaveAccessibleName('Owner of Spare');

  // Picked from the portal's users, and the server is told at once.
  await owner('phone-spare').click();
  await expect(page.locator('.combo-opt')).toHaveText(['Alex', 'Jordan']);
  await owner('phone-spare').fill('jor');
  await page.keyboard.press('Enter');
  await expect(page.locator('#toast')).toHaveText('Spare is now Jordan\'s.');
  expect(await ownerOnServer('phone-spare')).toBe(jordan);
  await page.reload();
  await expect(owner('phone-spare')).toHaveValue('Jordan');

  // Emptied: nobody's again.
  await owner('phone-spare').fill('');
  await page.keyboard.press('Enter');
  await expect(page.locator('#toast')).toHaveText('Spare is now nobody\'s.');
  expect(await ownerOnServer('phone-spare')).toBeNull();
  await page.reload();
  await expect(owner('phone-spare')).toHaveValue('');
  await expect(owner('phone-alex')).toHaveValue('Alex');
});

test('the dialog deletes nothing until a choice is made, counted and confirmed', async ({ page }, testInfo) => {
  const before = (await stats(testInfo))['phone-alex'].fixes;
  await page.goto('/#/data');
  await open(page, 'phone-alex');
  await expect(dialog(page)).toContainText('Delete data of Alex');
  // No day is filled in for you: nothing is selected yet.
  await expect(page.locator('#del-before')).toHaveValue('');
  await expect(count(page)).toHaveText('Choose the day.');
  await expect(confirm(page)).toBeDisabled();
  // A day before anything was recorded: nothing to delete, and no way to say "Delete".
  await page.locator('#del-before').fill(day(300));
  await expect(count(page)).toHaveText('Nothing to delete: no fixes of Alex match.');
  await expect(confirm(page)).toBeDisabled();
  // A range the wrong way round.
  await page.locator('#del-from').fill(day(3));
  await page.locator('#del-to').fill(day(5));
  await expect(dialog(page).locator('input[value="range"]')).toBeChecked();
  await expect(count(page)).toHaveText('The first day is after the last.');
  await expect(confirm(page)).toBeDisabled();
  // A choice that would delete, cancelled.
  await dialog(page).locator('input[value="all"]').check();
  await expect(count(page)).toHaveText(`${num(before)} fixes of Alex will be deleted.`);
  await expect(confirm(page)).toBeEnabled();
  await dialog(page).getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog(page)).toHaveCount(0);
  expect((await stats(testInfo))['phone-alex'].fixes).toBe(before);
});

test('an entity\'s fixes before a day', async ({ page }, testInfo) => {
  const all = await fixesOf(testInfo, 'phone-alex');
  const cut = midnight(20);
  const old = all.filter((f) => Date.parse(f.received_at) < cut.getTime());
  expect(old.length).toBeGreaterThan(0);
  expect(old.length).toBeLessThan(all.length);
  const others = await stats(testInfo);

  await page.goto('/#/data');
  await open(page, 'phone-alex');
  await page.locator('#del-before').fill(day(20));
  await expect(count(page)).toHaveText(`${num(old.length)} fixes of Alex will be deleted.`);
  await confirm(page).click();
  await expect(page.locator('#toast')).toHaveText(`Deleted ${num(old.length)} fixes of Alex.`);
  await expect(dialog(page)).toHaveCount(0);
  await expect(cells(page, 'phone-alex').nth(4)).toHaveText(num(all.length - old.length));

  const left = await fixesOf(testInfo, 'phone-alex');
  expect(left.length).toBe(all.length - old.length);
  expect(left.every((f) => Date.parse(f.received_at) >= cut.getTime())).toBe(true);
  // Nobody else's went.
  const now = await stats(testInfo);
  for (const id of ['phone-jordan', 'aprs-ve2xyz-9']) expect(now[id].fixes).toBe(others[id].fixes);
});

test('an entity\'s fixes between two days, both included', async ({ page }, testInfo) => {
  const all = await fixesOf(testInfo, 'phone-alex');
  const a = midnight(10).getTime(), b = midnight(7).getTime(); // days 10, 9 and 8 ago
  const inside = all.filter((f) => Date.parse(f.received_at) >= a && Date.parse(f.received_at) < b);
  expect(inside.length).toBeGreaterThan(0);

  await page.goto('/#/data');
  await open(page, 'phone-alex');
  await page.locator('#del-from').fill(day(10));
  await page.locator('#del-to').fill(day(8));
  await expect(count(page)).toHaveText(`${num(inside.length)} fixes of Alex will be deleted.`);
  await confirm(page).click();
  await expect(page.locator('#toast')).toHaveText(`Deleted ${num(inside.length)} fixes of Alex.`);
  const left = await fixesOf(testInfo, 'phone-alex');
  expect(left.length).toBe(all.length - inside.length);
  expect(left.some((f) => Date.parse(f.received_at) >= a && Date.parse(f.received_at) < b)).toBe(false);
  // The days on either side are whole.
  const side = (lo, hi) => (list) => list.filter((f) => Date.parse(f.received_at) >= midnight(lo).getTime() && Date.parse(f.received_at) < midnight(hi).getTime()).length;
  expect(side(11, 10)(left)).toBe(side(11, 10)(all));
  expect(side(7, 6)(left)).toBe(side(7, 6)(all));
});

test('all of an entity\'s fixes: the entity stays, with no position', async ({ page }, testInfo) => {
  const n = (await stats(testInfo))['aprs-ve2xyz-9'].fixes;
  expect(n).toBeGreaterThan(0);
  await page.goto('/#/data');
  await open(page, 'aprs-ve2xyz-9');
  await dialog(page).locator('input[value="all"]').check();
  await expect(count(page)).toHaveText(`${n} fixes of VE2XYZ-9 will be deleted.`);
  await confirm(page).click();
  await expect(page.locator('#toast')).toHaveText(`Deleted ${n} fixes of VE2XYZ-9.`);
  await expect(cells(page, 'aprs-ve2xyz-9').nth(4)).toHaveText('0');
  await expect(cells(page, 'aprs-ve2xyz-9').nth(6)).toHaveText('none');
  const { status, data } = await api(testInfo, 'phones', 'GET', '/api/entities/aprs-ve2xyz-9');
  expect(status).toBe(200);
  expect(data.latest).toBeNull();
  // On the map it is listed, with nowhere to be.
  await page.goto('/#/map');
  await expect(page.locator('.entity-item', { hasText: 'VE2XYZ-9' }).locator('.entity-item-age')).toHaveText('no position yet');
  await expect(page.locator('.entity-marker')).toHaveCount(2);
});

test('an entity itself; a phone that still reports comes back without its history', async ({ page }, testInfo) => {
  const n = (await stats(testInfo))['phone-jordan'].fixes;
  await page.goto('/#/data');
  await open(page, 'phone-jordan');
  await dialog(page).locator('input[value="entity"]').check();
  await expect(count(page)).toContainText(`Jordan and all ${num(n)} fixes of it will be deleted.`);
  await confirm(page).click();
  await expect(page.locator('#toast')).toHaveText(`Deleted Jordan and ${num(n)} fixes.`);
  await expect(row(page, 'phone-jordan')).toHaveCount(0);
  await expect(page.locator('#data-table .row[data-id]')).toHaveCount(3);
  expect((await api(testInfo, 'phones', 'GET', '/api/entities/phone-jordan')).status).toBe(404);
  expect((await api(testInfo, 'phones', 'GET', '/api/entities/phone-jordan/fixes')).status).toBe(404);

  // One without fixes goes too.
  await open(page, 'phone-spare');
  await dialog(page).locator('input[value="entity"]').check();
  await expect(count(page)).toContainText('Spare and nothing else (it has no fixes) will be deleted.');
  await confirm(page).click();
  await expect(row(page, 'phone-spare')).toHaveCount(0);

  // Jordan's phone, as the app does on a 404: its entity again, then its fixes.
  expect((await api(testInfo, 'phones', 'POST', '/api/entities/phone-jordan/fixes', [{ lat: 45.47, lon: -73.61 }])).status).toBe(404);
  expect((await api(testInfo, 'phones', 'PUT', '/api/entities/phone-jordan', { name: 'Jordan' })).status).toBe(200);
  expect((await api(testInfo, 'phones', 'POST', '/api/entities/phone-jordan/fixes', [{ lat: 45.47, lon: -73.61 }])).status).toBe(201);
  await page.reload();
  await expect(cells(page, 'phone-jordan').nth(4)).toHaveText('1');
});

test('by date for every entity at once', async ({ page }, testInfo) => {
  const before = await stats(testInfo);
  const cut = midnight(3).getTime();
  let old = 0;
  for (const id of Object.keys(before)) old += (await fixesOf(testInfo, id)).filter((f) => Date.parse(f.received_at) < cut).length;
  expect(old).toBeGreaterThan(0);
  const total = Object.values(before).reduce((n, e) => n + e.fixes, 0);

  await page.goto('/#/data');
  await page.locator('#btn-delete-old').click();
  await expect(dialog(page)).toContainText('Delete data of every entity');
  // There is no "the entity itself" for everyone.
  await expect(dialog(page).locator('input[name="del-mode"]')).toHaveCount(3);
  await page.locator('#del-before').fill(day(3));
  await expect(count(page)).toHaveText(`${num(old)} fixes of every entity will be deleted.`);
  await confirm(page).click();
  await expect(page.locator('#toast')).toHaveText(`Deleted ${num(old)} fixes of every entity.`);
  await expect(page.locator('#data-table .total-row [role="cell"]').nth(4)).toHaveText(num(total - old));
  for (const id of Object.keys(before)) {
    expect((await fixesOf(testInfo, id)).every((f) => Date.parse(f.received_at) >= cut)).toBe(true);
  }

  // And everything that is left: the entities stay.
  await page.locator('#btn-delete-old').click();
  await dialog(page).locator('input[value="all"]').check();
  await expect(count(page)).toHaveText(`${num(total - old)} fixes of every entity will be deleted.`);
  await confirm(page).click();
  await expect(page.locator('#data-table .total-row [role="cell"]').nth(4)).toHaveText('0');
  await expect(page.locator('#data-table .row[data-id]')).toHaveCount(3);
  await expect(page.locator('#btn-delete-old')).toBeDisabled();
  const now = await stats(testInfo);
  expect(Object.values(now).every((e) => e.fixes === 0)).toBe(true);
});
