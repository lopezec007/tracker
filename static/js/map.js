// The map every page draws on: Leaflet over OpenStreetMap's tiles (or the
// tile server TRACKER_TILE_URL names). Pages import L from here, so the
// library is loaded once and from one place.

import * as L from '../vendor/leaflet/leaflet-src.esm.js';
import { el } from '../_ui/js/util.js';
import { config } from './api.js';

export { L };

// Whoever renders the tiles, the map data is OpenStreetMap's, and its licence asks for this line.
const ATTRIBUTION = '&copy; <a href="https://www.openstreetmap.org/copyright" target="_blank" rel="noopener">OpenStreetMap</a> contributors';

/**
 * A map in `container` (an element with a size). It has no view yet, and so
 * fetches no tiles, until the page gives it one: fitTo, setView, or
 * worldView when there is nothing to show. Options are Leaflet's own map
 * options.
 *
 * The tiles are fetched by the browser straight from the tile server. Burrow
 * serves every page with "Referrer-Policy: same-origin", under which a tile
 * request would carry no Referer at all, and OpenStreetMap's tile servers
 * refuse such requests from web pages; so the tiles alone are asked for with
 * the site's origin as their Referer (never the page's path).
 */
export function createMap(container, options = {}) {
  const map = L.map(container, { worldCopyJump: true, ...options });
  map.attributionControl.setPrefix('<a href="https://leafletjs.com" target="_blank" rel="noopener">Leaflet</a>');
  L.tileLayer(config.tile_url, {
    maxZoom: config.tile_max_zoom || 19,
    attribution: ATTRIBUTION,
    referrerPolicy: 'strict-origin-when-cross-origin',
  }).addTo(map);
  L.control.scale({ imperial: false }).addTo(map);
  return map;
}

/** Has the map been given a view yet? (Before that it has no bounds and no zoom to ask for.) */
export const hasView = (map) => !!map._loaded;

/** The whole world: the view of a map with nothing on it. */
export function worldView(map) { map.setView([25, 0], 2); }

/** Fit the map to some [lat, lon] points: one point is centred at a street-level zoom. Nothing to fit is the world. */
export function fitTo(map, points, { maxZoom = 16, animate = false } = {}) {
  if (!points.length) { if (!hasView(map)) worldView(map); return; }
  if (points.length === 1) { map.setView(points[0], hasView(map) ? Math.max(map.getZoom(), 15) : 15, { animate }); return; }
  map.fitBounds(L.latLngBounds(points), { padding: [36, 36], maxZoom, animate });
}

/** A popup's content: a title and rows of label and value (rows with an empty value are left out), then anything else. */
export function popupBody(title, rows, ...more) {
  return el('div', { class: 'fix-popup' },
    el('div', { class: 'fix-popup-title' }, title),
    el('dl', {}, rows.filter(([, v]) => v != null && v !== '').map(([k, v]) => [el('dt', {}, k), el('dd', {}, v)])),
    ...more);
}
