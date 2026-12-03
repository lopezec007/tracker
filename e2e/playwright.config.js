// Playwright config. For each browser, serve.sh builds the tracker, fills a
// schema of the scratch database with the demo data (cmd/devtool) and starts
// it; a stand-in for the Burrow portal (prefix-proxy.js) mounts the same
// instance at /tracker/, as the portal does.
//
// Needs TRACKER_E2E_DATABASE_URL: a PostgreSQL database whose name ends in
// _e2e, in which each run wipes the tracker's schemas (cmd/devtool refuses
// any other name), e.g.
//
//   createdb tracker_e2e
//   TRACKER_E2E_DATABASE_URL='postgres:///tracker_e2e?host=/var/run/postgresql' npx playwright test
//
// There is no portal in front of the web UI here, so nobody logs in: the
// binary is told who every request is from (-dev-user Alex, one of the users
// devtool puts into the database's Core schema). Per browser, three ports:
//
//   PORT       the web UI as Alex: what the tests' pages talk to
//   PORT + 1   the phones' API: how the tests add fixes and look at what the server holds
//   PORT + 2   prefix-proxy.js: the web UI under /tracker/ (04-prefix.spec.js)
//
// The tests delete data and build on each other in file order (01-..., 02-...),
// so each browser has an installation of its own: its directory (removed
// after the run, teardown.js), its ports, and its schema in the one database
// (tracker, tracker_firefox; they share the Core schema, as apps do).
// `--project=firefox` runs one of them (and starts only its installation).
//
// No test fetches a map tile from the internet: the tracker is started with
// a tile server that does not exist (https://tiles.test/...), and the tests'
// pages answer those requests themselves (tests/helpers.js).
import { defineConfig } from '@playwright/test';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const DSN = process.env.TRACKER_E2E_DATABASE_URL;
if (!DSN) throw new Error('Set TRACKER_E2E_DATABASE_URL to a scratch database whose name ends in _e2e (its tracker schemas are wiped on every run).');

// This file is evaluated again in each worker process, so the chosen values
// are pinned into the environment on first evaluation and reused afterwards.
if (!process.env.TRACKER_E2E_PORT) process.env.TRACKER_E2E_PORT = String(20000 + 10 * Math.floor(Math.random() * 1000));
const BROWSERS = ['chromium', 'firefox'];
const installs = BROWSERS.map((name, i) => {
  const key = `TRACKER_E2E_DIR_${name.toUpperCase()}`;
  if (!process.env[key]) process.env[key] = mkdtempSync(join(tmpdir(), `tracker-e2e-${name}-`));
  const port = Number(process.env.TRACKER_E2E_PORT) + 3 * i;
  return {
    name, dir: process.env[key], port, schema: i ? `tracker_${name}` : 'tracker',
    web: `http://127.0.0.1:${port}`, phones: `http://127.0.0.1:${port + 1}`, prefix: `http://127.0.0.1:${port + 2}`,
  };
});
// Only the installations of the projects asked for (all of them, unless --project names some).
const asked = process.argv.flatMap((a, i, all) => (a === '--project' ? [all[i + 1]] : a.startsWith('--project=') ? [a.slice(10)] : []));
const wanted = installs.filter((x) => !asked.length || asked.includes(x.name));

export default defineConfig({
  testDir: './tests',
  timeout: 30_000,
  fullyParallel: false,
  workers: 1,
  reporter: [['list']],
  globalTeardown: './teardown.js',
  use: {
    viewport: { width: 1300, height: 850 },
    screenshot: 'only-on-failure',
  },
  webServer: wanted.flatMap((x) => [
    {
      command: `./serve.sh ${x.dir} ${x.port} ${x.port + 1} "${DSN}" ${x.schema}`,
      url: `${x.web}/api/version`,
      reuseExistingServer: false,
      timeout: 180_000,
    },
    {
      command: `node prefix-proxy.js ${x.port + 2} ${x.port} /tracker`,
      url: `${x.prefix}/ZZPING`,
      reuseExistingServer: false,
    },
  ]),
  // metadata: where this project's installation is, for the tests that talk
  // to it without a browser (tests/helpers.js, installation()).
  projects: installs.map((x) => ({
    name: x.name,
    use: { browserName: x.name, baseURL: x.web },
    metadata: { web: x.web, phones: x.phones, prefix: x.prefix },
  })),
});
