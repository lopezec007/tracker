// How the tracker writes what a fix holds: times in this browser's zone,
// metric units, and the colour an entity is drawn in. Pure functions; no DOM
// beyond what util.js's helpers need.

import { PALETTE, fmtNum } from '../_ui/js/util.js';

const p2 = (n) => String(n).padStart(2, '0');

/**
 * When a fix was taken, in epoch milliseconds: the device's clock when it
 * gave one, else the server's receive time (the same rule as the Android
 * app's history). A fix queued offline was received long after it was taken.
 */
export function fixTime(f) {
  const t = f.device_time ? Date.parse(f.device_time) : NaN;
  return Number.isNaN(t) ? Date.parse(f.received_at) : t;
}

/** A time (epoch ms, a Date or RFC 3339) as this browser's wall clock: "YYYY-MM-DD HH:MM:SS"; {seconds: false} leaves the seconds out. */
export function stamp(v, { seconds = true } = {}) {
  if (v == null || v === '') return '';
  const d = new Date(v);
  if (Number.isNaN(d.getTime())) return '';
  return `${d.getFullYear()}-${p2(d.getMonth() + 1)}-${p2(d.getDate())} ${p2(d.getHours())}:${p2(d.getMinutes())}${seconds ? `:${p2(d.getSeconds())}` : ''}`;
}

/** A local day as "YYYY-MM-DD" (what <input type="date"> holds). */
export const dayOf = (d) => `${d.getFullYear()}-${p2(d.getMonth() + 1)}-${p2(d.getDate())}`;

/** The local midnight that starts "YYYY-MM-DD", plus `addDays` days; null when it is not a date. */
export function dayStart(day, addDays = 0) {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day || '');
  if (!m) return null;
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]) + addDays);
  return Number.isNaN(d.getTime()) ? null : d;
}

/** How long ago (epoch ms or RFC 3339), briefly: "just now", "4 min ago", "3 h ago", "2 d ago". */
export function ago(v, now = Date.now()) {
  if (v == null || v === '') return '';
  const secs = (now - new Date(v).getTime()) / 1000;
  if (Number.isNaN(secs)) return '';
  if (secs < 60) return 'just now';
  if (secs < 3600) return `${Math.floor(secs / 60)} min ago`;
  if (secs < 86400 * 2) return `${Math.floor(secs / 3600)} h ago`;
  if (secs < 86400 * 60) return `${Math.floor(secs / 86400)} d ago`;
  if (secs < 86400 * 365.25 * 2) return `${Math.floor(secs / (86400 * 30.44))} months ago`;
  return `${Math.floor(secs / (86400 * 365.25))} years ago`;
}

/** A span of time (ms), briefly: "45 s", "12 min", "3 h 05 min", "2 d 4 h". */
export function span(ms) {
  const s = Math.round(Math.abs(ms) / 1000);
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} min`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ${p2(Math.floor((s % 3600) / 60))} min`;
  return `${Math.floor(s / 86400)} d ${Math.floor((s % 86400) / 3600)} h`;
}

/** "45.50123, -73.60123": five decimals, about a metre. */
export const coords = (f) => `${f.lat.toFixed(5)}, ${f.lon.toFixed(5)}`;

export const metres = (v) => (v == null ? '' : `${fmtNum(v, 0)} m`);
export const accuracy = (v) => (v == null ? '' : `±${fmtNum(v, 0)} m`);
/** Metres per second as km/h. */
export const speed = (v) => (v == null ? '' : `${fmtNum(v * 3.6, 1)} km/h`);
export const battery = (v) => (v == null ? '' : `${v}%`);

const POINTS = ['N', 'NE', 'E', 'SE', 'S', 'SW', 'W', 'NW'];
/** "270° W" */
export const heading = (v) => (v == null ? '' : `${Math.round(v)}° ${POINTS[Math.round(v / 45) % 8]}`);

/** A distance in metres: "850 m", "12.4 km". */
export const distance = (m) => (m < 1000 ? `${Math.round(m)} m` : `${fmtNum(m / 1000, m < 100000 ? 1 : 0)} km`);

/** A fix's metadata (a JSON object of the source's extras) on one line: "provider: gps". */
export function metadata(m) {
  if (!m || typeof m !== 'object') return '';
  return Object.entries(m).map(([k, v]) => `${k}: ${typeof v === 'object' && v !== null ? JSON.stringify(v) : v}`).join(', ');
}

const RAD = Math.PI / 180;
/** Metres between two fixes along the great circle. */
export function metresBetween(a, b) {
  const dLat = (b.lat - a.lat) * RAD, dLon = (b.lon - a.lon) * RAD;
  const h = Math.sin(dLat / 2) ** 2 + Math.cos(a.lat * RAD) * Math.cos(b.lat * RAD) * Math.sin(dLon / 2) ** 2;
  return 2 * 6371008.8 * Math.asin(Math.min(1, Math.sqrt(h)));
}

/**
 * The colour an entity is drawn in: its own (set from a phone) when it has
 * one, else one of the palette by its place among `entities` in id order, so
 * that it stays the same from page to page.
 */
export function entityColor(entity, entities = []) {
  if (entity && entity.color) return entity.color;
  const ids = entities.map((e) => e.id).sort();
  const i = Math.max(0, ids.indexOf(entity ? entity.id : ''));
  return PALETTE[i % PALETTE.length];
}
