// After the run: remove each browser's scratch directory (the binary and the
// server's log; playwright.config.js made the directories). The data stays
// in the scratch database until the next run wipes it.
// TRACKER_E2E_KEEP=1 keeps them, to read a server.log after a failure.
import { rmSync } from 'node:fs';

export default function teardown() {
  if (process.env.TRACKER_E2E_KEEP) return;
  for (const [key, dir] of Object.entries(process.env)) {
    if (key.startsWith('TRACKER_E2E_DIR_') && dir.includes('tracker-e2e-')) rmSync(dir, { recursive: true, force: true });
  }
}
