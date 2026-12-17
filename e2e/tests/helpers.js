// What the specs share: a `test` whose pages never reach the internet for
// map tiles and fail on any error in the console, and ways to look at the
// installation under test without a browser.
import { test as base, expect } from '@playwright/test';

// A 1x1 transparent PNG: what every map tile is, here.
const TILE = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==', 'base64');

/** Where the installation of the running project is: {web, phones, prefix} (playwright.config.js). */
export const installation = (testInfo) => testInfo.project.metadata;

export const test = base.extend({
  // The tile requests each page made: tiles.test is the tile server the
  // tracker was started with, and the page answers for it. A request to any
  // other host is a test failure (the UI must not talk to anyone else).
  tiles: [async ({ page }, use, testInfo) => {
    const tiles = [];
    const strangers = [];
    const own = new Set(Object.values(installation(testInfo)).map((u) => new URL(u).host));
    await page.route('https://tiles.test/**', (route) => {
      tiles.push({ url: route.request().url(), referer: route.request().headers().referer || '' });
      return route.fulfill({ status: 200, contentType: 'image/png', body: TILE });
    });
    page.on('request', (r) => {
      const u = new URL(r.url());
      if (u.protocol.startsWith('http') && u.host !== 'tiles.test' && !own.has(u.host)) strangers.push(r.url());
    });
    await use(tiles);
    expect(strangers, 'requests to hosts other than the tracker and its tile server').toEqual([]);
  }, { auto: true }],

  // Errors in the page's console fail the test (a 404 for a file, an exception in a handler).
  consoleErrors: [async ({ page }, use) => {
    const errors = [];
    page.on('console', (m) => { if (m.type() === 'error') errors.push(m.text()); });
    page.on('pageerror', (e) => errors.push(String(e)));
    await use(errors);
    expect(errors, 'errors in the browser console').toEqual([]);
  }, { auto: true }],
});
export { expect };

/** GET or send JSON to the installation, without a browser: api(testInfo, 'web' | 'phones', 'GET', '/api/entities'). */
export async function api(testInfo, which, method, path, body) {
  const res = await fetch(installation(testInfo)[which] + path, {
    method, headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const data = await res.json().catch(() => null);
  return { status: res.status, data };
}

/** {entity id: {fixes, first_received_at, last_received_at}} as the server counts. */
export async function stats(testInfo) {
  const { data } = await api(testInfo, 'web', 'GET', '/api/stats');
  return Object.fromEntries(data.entities.map((e) => [e.id, e]));
}

/** Every fix of an entity the server holds, oldest first (the demo data has far fewer than one page). */
export async function fixesOf(testInfo, id, query = '') {
  const { status, data } = await api(testInfo, 'phones', 'GET', `/api/entities/${id}/fixes?limit=10000${query}`);
  if (status !== 200) throw new Error(`fixes of ${id}: ${status}`);
  return data;
}

/**
 * A page that is as tall as the window leaves (the Map, History): `selector`
 * starts at the gap under the title bar and ends at the gap above the
 * window's bottom edge, and <main>, the one thing Burrow's frame lets scroll,
 * has nothing to scroll to.
 */
export async function expectFillsFrame(page, selector) {
  await expect.poll(() => page.evaluate((sel) => {
    const main = document.querySelector('main'), box = document.querySelector(sel);
    const m = main.getBoundingClientRect(), b = box.getBoundingClientRect();
    const gap = parseFloat(getComputedStyle(main).paddingTop);
    return { above: b.top - m.top - gap, below: m.bottom - b.bottom - gap, hidden: main.scrollHeight - main.clientHeight, underMain: window.innerHeight - m.bottom };
  }, selector)).toEqual({ above: 0, below: 0, hidden: 0, underMain: 0 });
}

const p2 = (n) => String(n).padStart(2, '0');
/** The local day `back` days ago as "YYYY-MM-DD" (what a date box holds). */
export function day(back = 0) {
  const now = new Date();
  const d = new Date(now.getFullYear(), now.getMonth(), now.getDate() - back);
  return `${d.getFullYear()}-${p2(d.getMonth() + 1)}-${p2(d.getDate())}`;
}
/** The local midnight that starts the day `back` days ago. */
export function midnight(back = 0) {
  const now = new Date();
  return new Date(now.getFullYear(), now.getMonth(), now.getDate() - back);
}

/** "1,234" as the UI writes a count. */
export const num = (n) => n.toLocaleString('en-US');
