// The tracker's entry point. The shell (the title bar, the hash router and
// page lifecycle, the way to the other apps) is Burrow's
// (../_ui/js/shell.js); this file says what the tracker's pages are and what
// has to be loaded before the first page shows. (Who is using it the shell
// asks the tracker itself, api/me, as it does in every app.)
//
// Routes are #/<page>?<params>; each page is a module in pages/ exporting
//
//   export async function mount(ctx)   // may return a cleanup function
//
// (ctx is described at the top of shell.js.)
//
//   #/map                          where every entity is now
//   #/history?entity=ID&range=7d   where one has been (or &from=YYYY-MM-DD&to=YYYY-MM-DD), and deleting any of it
//   #/data                         how much there is of each entity, and deleting it by date or altogether

import { startApp } from '../_ui/js/shell.js';
import { svg } from '../_ui/js/util.js';
import { loadConfig, loadUsers } from './api.js';

/** The app's colour: the pin's, in the favicon, the launcher's icon and the title bar. */
export const TRACKER_COLOR = '#c8324b';

/** The map pin beside the name. */
function pin() {
  return svg('svg', { class: 'brand-pin', viewBox: '0 0 16 16', width: 22, height: 22, 'aria-hidden': 'true', focusable: 'false' },
    svg('path', { d: 'M8 14.6s4.6-4.3 4.6-8a4.6 4.6 0 10-9.2 0c0 3.7 4.6 8 4.6 8z', fill: TRACKER_COLOR }),
    svg('circle', { cx: '8', cy: '6.6', r: '1.8', fill: '#ffffff' }));
}

startApp({
  name: 'tracker',
  title: 'Tracker',
  tagline: 'where everyone is, and where they have been',
  icon: pin,
  pages: [
    { route: 'map', label: 'Map', load: () => import('./pages/map.js') },
    { route: 'history', label: 'History', load: () => import('./pages/history.js') },
    { route: 'data', label: 'Data', load: () => import('./pages/data.js') },
  ],
  defaultRoute: 'map',
  init: () => Promise.all([loadConfig(), loadUsers()]), // the map's tiles; whose the entities can be
});
