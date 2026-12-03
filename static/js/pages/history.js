// The History page: where one entity has been. Its fixes over a range of
// days, drawn as a track on the map and listed under it, newest first; and
// the way to delete any of them: tick rows (Shift+click for a run of them),
// tick them all, or draw a box on the map round the ones to select (the
// "Select area" button, or Shift+drag), then "Delete selected".
//
//   #/history?entity=ID&range=7d            range: today, yesterday, 7d, 30d, 365d, all
//   #/history?entity=ID&from=2026-11-01&to=2026-11-30     both days included
//
// The range is on the day a fix was received (the server's clock, as the API
// filters); the time shown for a fix is the device's own when it gave one.
//
// A year of one phone is some hundred thousand fixes, so neither the table
// nor the map draws them all: the table makes only the rows in view (every
// row has the same height), and the map draws the track in full but only as
// many points as stay readable, more as one zooms in.

import { el, toast, plural, fmtNum, localPrefs } from '../../_ui/js/util.js';
import { combo, confirmDialog } from '../../_ui/js/widgets.js';
import { icon } from '../../_ui/js/icons.js';
import { api, allFixes } from '../api.js';
import { L, createMap, fitTo, hasView, worldView, popupBody } from '../map.js';
import {
  entityColor, fixTime, stamp, ago, span, dayOf, dayStart, coords, accuracy, metres, speed, heading, battery, metadata,
  distance, metresBetween,
} from '../fmt.js';

const prefs = localPrefs('tracker');

const ROW_H = 30;           // px: every row of the table, so that a row's place is its number times this
const OVERSCAN = 10;        // rows made beyond the ones in view, each way
const MAX_FIXES = 300_000;  // more than this of one range is not fetched; the page says so
const MAX_POINTS = 2500;    // points drawn on the map at once; beyond that every n-th is
const GAP_MS = 60 * 60 * 1000; // a longer silence than this breaks the track (as in the Android app's GPX)
const LATE_MS = 60 * 1000;  // received this much after it was taken, a fix was queued: the table says by how much
const SELECTED_COLOR = '#d62828';

const PRESETS = [
  ['today', 'Today'], ['yesterday', 'Yesterday'], ['7d', 'Last 7 days'], ['30d', 'Last 30 days'],
  ['365d', 'Last 12 months'], ['all', 'All time'], ['custom', 'Custom'],
];
const DEFAULT_PRESET = '7d';

/** The days a preset stands for, today being `now`: {from, to} as "YYYY-MM-DD", '' for no bound. */
function presetDays(key, now = new Date()) {
  const back = (n) => dayOf(new Date(now.getFullYear(), now.getMonth(), now.getDate() - n));
  switch (key) {
    case 'today': return { from: back(0), to: back(0) };
    case 'yesterday': return { from: back(1), to: back(1) };
    case '7d': return { from: back(6), to: back(0) };
    case '30d': return { from: back(29), to: back(0) };
    case '365d': return { from: back(364), to: back(0) };
    default: return { from: '', to: '' };
  }
}

const COLS = '34px 158px 96px 96px 96px 78px 78px 88px 84px 70px minmax(150px, 1fr)';
const HEAD = [
  ['Time', 'When the fix was taken: the device’s clock when it gave one, else when the server received it. This browser’s time zone.'],
  ['Received', 'How long after it was taken the server received it, when that was more than a minute: the phone had no connection and queued it.'],
  ['Latitude'], ['Longitude'], ['Accuracy'], ['Altitude'], ['Speed'], ['Heading'], ['Battery'],
  ['Details', 'What else the source sent with the fix (its metadata).'],
];

export async function mount(ctx) {
  let entities;
  try {
    entities = await api.entities();
  } catch (e) {
    if (e.status !== 401) ctx.main.append(el('p', { class: 'empty' }, `The entities could not be loaded: ${e.message}`));
    return undefined;
  }
  if (!entities.length) {
    ctx.main.append(el('p', { class: 'empty' }, 'Nothing has reported to this tracker yet, so there is no history to show.'));
    return undefined;
  }

  // ---------------------------------------------------------------- state

  const wanted = ctx.params.get('entity') || prefs.get('history.entity');
  let entity = entities.find((e) => e.id === wanted) || entities.find((e) => e.latest) || entities[0];
  let preset = PRESETS.some(([k]) => k === ctx.params.get('range')) ? ctx.params.get('range') : DEFAULT_PRESET;
  let days = presetDays(preset);
  if (ctx.params.get('from') || ctx.params.get('to')) {
    preset = 'custom';
    days = { from: dayStart(ctx.params.get('from')) ? ctx.params.get('from') : '', to: dayStart(ctx.params.get('to')) ? ctx.params.get('to') : '' };
  }

  let fixes = [];              // oldest first, as the server orders them; each with _t, when it was taken (ms)
  let capped = false;
  const selection = new Set(); // fix ids
  let focusId = null;          // the fix the map and the table point at
  let anchorRow = null;        // the row last ticked: where a Shift+click's run starts
  let loadSeq = 0;
  let gone = false;            // the page was left
  let color = entityColor(entity, entities);

  // The table shows the newest first: row i is this fix.
  const fixAt = (i) => fixes[fixes.length - 1 - i];
  const rowOf = (f) => fixes.length - 1 - fixes.indexOf(f);

  // ---------------------------------------------------------------- the page

  const mapBox = el('div', { class: 'map-box', id: 'map' });
  const summary = el('span', { id: 'history-summary' });
  const selectedNote = el('span', { id: 'history-selected', class: 'muted' });
  const clearBtn = el('button', { id: 'btn-clear', hidden: true, title: 'Select nothing', onClick: () => { selection.clear(); selectionChanged(); } }, 'Clear selection');
  const allBox = el('input', { type: 'checkbox', id: 'select-all', 'aria-label': 'Select every fix shown', title: 'Select every fix shown, or none' });
  const header = el('div', { class: 'row header', role: 'row' },
    el('div', { class: 'center', role: 'columnheader' }, allBox),
    HEAD.map(([label, title], i) => el('div', { role: 'columnheader', class: i >= 2 && i <= 8 ? 'num' : null, title: title || null }, label)));
  const body = el('div', { class: 'fix-body', role: 'rowgroup' });
  const table = el('div', { class: 'table fix-table', role: 'table', 'aria-label': 'Fixes' }, header, body);
  table.style.setProperty('--cols', COLS);
  const scroller = el('div', { class: 'fix-scroll', id: 'fix-scroll', tabindex: '0' }, table);
  const empty = el('div', { class: 'empty', id: 'history-empty', hidden: true });
  const areaBtn = el('button', {
    id: 'btn-area', 'aria-pressed': 'false',
    title: 'Draw a box on the map: every fix in it is selected. (Shift+drag on the map does the same.)',
    onClick: () => setAreaMode(!areaMode),
  }, 'Select area');
  const deleteBtn = el('button', { id: 'btn-delete', class: 'danger', disabled: true, onClick: () => deleteSelected() }, icon('trash'), el('span', {}, 'Delete selected'));
  ctx.main.append(el('div', { class: 'history-page' },
    mapBox,
    el('div', { class: 'history-bar' }, summary, el('span', { class: 'spacer' }), selectedNote, clearBtn, areaBtn, deleteBtn),
    scroller, empty));

  const map = createMap(mapBox, { preferCanvas: true, boxZoom: false });
  const track = L.polyline([], { weight: 3, opacity: 0.65, interactive: false }).addTo(map);
  const points = L.layerGroup().addTo(map);
  const ring = L.circleMarker([0, 0], { radius: 10, weight: 3, fill: false, interactive: false, className: 'focus-ring' });
  const hoverRing = L.circleMarker([0, 0], { radius: 8, weight: 2, fill: false, interactive: false });

  // ---------------------------------------------------------------- the title bar's controls

  const entityPick = combo({
    options: () => entities.map((e) => ({ value: e.id, label: e.name, color: entityColor(e, entities), hint: e.source === 'phone' ? '' : e.source })),
    value: entity.id, placeholder: 'Entity', title: 'Whose history to show',
    onChange: (id) => {
      const next = entities.find((e) => e.id === id);
      if (!next || next === entity) return;
      entity = next;
      color = entityColor(entity, entities);
      load({ fit: true });
    },
  });
  const presetPick = el('select', { id: 'range', 'aria-label': 'Range', title: 'The days to show' },
    PRESETS.map(([k, label]) => el('option', { value: k }, label)));
  const fromBox = el('input', { type: 'date', id: 'from', 'aria-label': 'From', title: 'The first day shown (by when the server received a fix)' });
  const toBox = el('input', { type: 'date', id: 'to', 'aria-label': 'To', title: 'The last day shown, included' });
  function showRange() {
    presetPick.value = preset;
    fromBox.value = days.from;
    toBox.value = days.to;
  }
  presetPick.addEventListener('change', () => {
    preset = presetPick.value;
    if (preset !== 'custom') days = presetDays(preset);
    showRange();
    load({ fit: true });
  });
  const onDay = () => {
    // A day typed half-way is not a day yet (the box holds '' until it is one).
    if ((fromBox.value && !dayStart(fromBox.value)) || (toBox.value && !dayStart(toBox.value))) return;
    if (fromBox.value && toBox.value && fromBox.value > toBox.value) { toast('The first day is after the last.'); return; }
    preset = 'custom';
    days = { from: fromBox.value, to: toBox.value };
    showRange();
    load({ fit: true });
  };
  fromBox.addEventListener('change', onDay);
  toBox.addEventListener('change', onDay);

  ctx.toolbar.append(
    el('div', { class: 'history-entity' }, entityPick.el),
    presetPick,
    el('div', { class: 'group history-days' }, fromBox, toBox),
    el('button', { id: 'btn-reload', class: 'icon-only', title: 'Load this range again', 'aria-label': 'Reload', onClick: () => load() }, icon('refresh'), 'Reload'));

  // ---------------------------------------------------------------- the table (only the rows in view exist)

  let drawnFrom = -1, drawnTo = -1;
  function renderRows(force = false) {
    const n = fixes.length;
    const top = scroller.scrollTop, height = scroller.clientHeight || 400;
    const from = Math.max(0, Math.floor(top / ROW_H) - OVERSCAN);
    const to = Math.min(n, Math.ceil((top + height) / ROW_H) + OVERSCAN);
    if (!force && from === drawnFrom && to === drawnTo) return;
    drawnFrom = from; drawnTo = to;
    const rows = [];
    for (let i = from; i < to; i++) rows.push(rowEl(i));
    body.replaceChildren(...rows);
  }

  function rowEl(i) {
    const f = fixAt(i);
    const isSelected = selection.has(f.id);
    const late = Date.parse(f.received_at) - f._t;
    const box = el('input', { type: 'checkbox', checked: isSelected, 'aria-label': `Select the fix of ${stamp(f._t)}` });
    box.addEventListener('click', (e) => { e.stopPropagation(); tick(i, box.checked, e.shiftKey); });
    const num = (text) => el('div', { class: 'num', role: 'cell' }, text);
    return el('div', {
      class: `row fix-row${isSelected ? ' selected' : ''}${f.id === focusId ? ' focused' : ''}`, role: 'row',
      style: { top: `${i * ROW_H}px` }, dataset: { id: f.id },
      onClick: () => focus(f, { pan: true, popup: true }),
      onMouseenter: () => hoverRing.setLatLng([f.lat, f.lon]).addTo(map),
    },
    el('div', { class: 'center', role: 'cell' }, box),
    el('div', { role: 'cell', title: `Received ${stamp(f.received_at)}${f.device_time ? '' : ' (the device gave no time of its own)'}` }, stamp(f._t)),
    el('div', { class: 'num muted', role: 'cell', title: late > LATE_MS ? `Received ${stamp(f.received_at)}` : null }, late > LATE_MS ? `+${span(late)}` : ''),
    el('div', { class: 'num mono', role: 'cell' }, f.lat.toFixed(5)),
    el('div', { class: 'num mono', role: 'cell' }, f.lon.toFixed(5)),
    num(accuracy(f.accuracy_m)), num(metres(f.altitude_m)), num(speed(f.speed_mps)), num(heading(f.heading_deg)), num(battery(f.battery_pct)),
    el('div', { class: 'muted', role: 'cell', title: metadata(f.metadata) || null }, metadata(f.metadata)));
  }

  let scrollFrame = 0;
  scroller.addEventListener('scroll', () => {
    if (scrollFrame) return;
    scrollFrame = requestAnimationFrame(() => { scrollFrame = 0; renderRows(); });
  });
  body.addEventListener('mouseleave', () => hoverRing.remove());
  const resized = new ResizeObserver(() => { renderRows(); map.invalidateSize(); });
  resized.observe(scroller);
  resized.observe(mapBox);

  /** A row's box was ticked or cleared; with Shift, so is every row from the one ticked before it. */
  function tick(i, on, shift) {
    const a = shift && anchorRow != null ? Math.min(anchorRow, i) : i;
    const b = shift && anchorRow != null ? Math.max(anchorRow, i) : i;
    for (let r = a; r <= b && r < fixes.length; r++) {
      if (on) selection.add(fixAt(r).id); else selection.delete(fixAt(r).id);
    }
    anchorRow = i;
    selectionChanged();
  }
  allBox.addEventListener('click', () => {
    if (allBox.checked) for (const f of fixes) selection.add(f.id); else selection.clear();
    anchorRow = null;
    selectionChanged();
  });

  function selectionChanged() {
    const n = selection.size;
    allBox.checked = n > 0 && n === fixes.length;
    allBox.indeterminate = n > 0 && n < fixes.length;
    allBox.disabled = !fixes.length;
    selectedNote.textContent = n ? `${fmtNum(n)} selected` : '';
    clearBtn.hidden = !n;
    deleteBtn.disabled = !n;
    deleteBtn.lastChild.textContent = n ? `Delete selected (${fmtNum(n)})` : 'Delete selected';
    deleteBtn.title = n ? `Delete the ${plural(n, 'selected fix', 'selected fixes')} of ${entity.name} for good` : 'Select fixes first: tick rows, or draw a box on the map';
    renderRows(true);
    drawPoints();
  }

  // ---------------------------------------------------------------- the map

  /** The track: the fixes in order, broken wherever more than an hour passed between two. */
  function drawTrack() {
    const segments = [];
    let current = null, before = null;
    for (const f of fixes) {
      if (!current || f._t - before > GAP_MS) { current = []; segments.push(current); }
      current.push([f.lat, f.lon]);
      before = f._t;
    }
    track.setLatLngs(segments).setStyle({ color });
  }

  /** The points in view: all of them while they are few, else every n-th; the selected ones on top, in red. */
  function drawPoints() {
    points.clearLayers();
    if (!fixes.length || !hasView(map)) return;
    const b = map.getBounds().pad(0.1);
    const s = b.getSouth(), n = b.getNorth(), w = b.getWest(), e = b.getEast();
    const plain = [], picked = [];
    for (const f of fixes) {
      if (f.lat < s || f.lat > n || f.lon < w || f.lon > e) continue;
      (selection.has(f.id) ? picked : plain).push(f);
    }
    const draw = (list, style) => {
      const step = Math.ceil(list.length / MAX_POINTS) || 1;
      for (let i = 0; i < list.length; i += step) {
        const f = list[i];
        L.circleMarker([f.lat, f.lon], style).on('click', (ev) => pointClicked(f, ev)).addTo(points);
      }
    };
    draw(plain, { radius: 4, weight: 1, color: '#ffffff', fillColor: color, fillOpacity: 0.95 });
    draw(picked, { radius: 5.5, weight: 1.5, color: '#ffffff', fillColor: SELECTED_COLOR, fillOpacity: 1 });
    const latest = fixes[fixes.length - 1];
    if (!selection.has(latest.id)) {
      // Where the track ends: the newest fix, larger.
      L.circleMarker([latest.lat, latest.lon], { radius: 7, weight: 2, color: '#ffffff', fillColor: color, fillOpacity: 1 })
        .on('click', (ev) => pointClicked(latest, ev)).addTo(points);
    }
  }
  map.on('moveend', drawPoints);

  function pointClicked(f, ev) {
    L.DomEvent.stop(ev);
    const o = ev.originalEvent || {};
    if (o.ctrlKey || o.metaKey || o.shiftKey) {
      if (selection.has(f.id)) selection.delete(f.id); else selection.add(f.id);
      selectionChanged();
      return;
    }
    focus(f, { scroll: true, popup: true });
  }

  function popupFor(f) {
    const toggle = el('button', { class: 'fix-popup-select' }, selection.has(f.id) ? 'Deselect' : 'Select');
    toggle.addEventListener('click', () => {
      if (selection.has(f.id)) selection.delete(f.id); else selection.add(f.id);
      toggle.textContent = selection.has(f.id) ? 'Deselect' : 'Select';
      selectionChanged();
    });
    const late = Date.parse(f.received_at) - f._t;
    return popupBody(entity.name, [
      ['Time', `${stamp(f._t)} (${ago(f._t)})`],
      ['Position', coords(f)],
      ['Accuracy', accuracy(f.accuracy_m)],
      ['Altitude', metres(f.altitude_m)],
      ['Speed', speed(f.speed_mps)],
      ['Heading', heading(f.heading_deg)],
      ['Battery', battery(f.battery_pct)],
      ['Received', late > LATE_MS ? `${stamp(f.received_at)} (${span(late)} later)` : ''],
      ['Details', metadata(f.metadata)],
    ], toggle);
  }

  /** Point at one fix: the ring on the map, its row marked; optionally bring either into view and open its popup. */
  function focus(f, { pan = false, scroll = false, popup = false } = {}) {
    focusId = f.id;
    const at = [f.lat, f.lon];
    ring.setLatLng(at).setStyle({ color }).addTo(map);
    if (pan && !map.getBounds().pad(-0.1).contains(at)) map.panTo(at);
    if (scroll) {
      const i = rowOf(f);
      const top = i * ROW_H, view = scroller.clientHeight - header.offsetHeight;
      if (top < scroller.scrollTop || top + ROW_H > scroller.scrollTop + view) scroller.scrollTop = Math.max(0, top - view / 2);
    }
    renderRows(true);
    if (popup) L.popup({ minWidth: 220, offset: [0, -4] }).setLatLng(at).setContent(popupFor(f)).openOn(map);
  }

  // ---------------------------------------------------------------- selecting by area

  let areaMode = false;
  let drag = null; // {start, rect, pointer}
  function setAreaMode(on) {
    areaMode = on;
    areaBtn.classList.toggle('active', on);
    areaBtn.setAttribute('aria-pressed', String(on));
    mapBox.classList.toggle('selecting', on);
    if (on) { map.dragging.disable(); map.closePopup(); } else map.dragging.enable();
    if (on) toast('Drag a box on the map round the fixes to select. Esc cancels.', { info: true, ms: 3500 });
  }
  function endDrag(select) {
    if (!drag) return;
    const { rect, pointer } = drag;
    const b = rect.getBounds();
    drag = null;
    rect.remove();
    try { mapBox.releasePointerCapture(pointer); } catch { /* already released */ }
    setAreaMode(false);
    if (!select) return;
    const s = b.getSouth(), n = b.getNorth(), w = b.getWest(), e = b.getEast();
    let added = 0;
    for (const f of fixes) {
      if (f.lat < s || f.lat > n || f.lon < w || f.lon > e || selection.has(f.id)) continue;
      selection.add(f.id);
      added++;
    }
    selectionChanged();
    toast(added ? `${plural(added, 'fix', 'fixes')} in the box selected.` : 'No further fixes in that box.', { info: true, ms: 2500 });
  }
  // In the capture phase, so the box is begun before the map's own handlers see the press.
  const onDown = (e) => {
    if (!(areaMode || e.shiftKey) || e.button !== 0 || !fixes.length) return;
    if (e.target.closest('.leaflet-control, .leaflet-popup')) return;
    e.preventDefault();
    e.stopPropagation();
    const start = map.mouseEventToLatLng(e);
    const rect = L.rectangle([start, start], { color: SELECTED_COLOR, weight: 1.5, dashArray: '5 4', fillOpacity: 0.12, interactive: false }).addTo(map);
    drag = { start, rect, pointer: e.pointerId };
    map.dragging.disable();
    try { mapBox.setPointerCapture(e.pointerId); } catch { /* a pointer that cannot be captured still moves over the map */ }
  };
  const onMove = (e) => { if (drag) drag.rect.setBounds(L.latLngBounds(drag.start, map.mouseEventToLatLng(e))); };
  const onUp = (e) => { if (drag) { onMove(e); endDrag(true); } };
  const onCancel = () => endDrag(false);
  mapBox.addEventListener('pointerdown', onDown, true);
  mapBox.addEventListener('pointermove', onMove);
  mapBox.addEventListener('pointerup', onUp);
  mapBox.addEventListener('pointercancel', onCancel);
  const onKey = (e) => {
    if (e.key !== 'Escape' || !(areaMode || drag)) return;
    if (drag) endDrag(false); else setAreaMode(false);
  };
  document.addEventListener('keydown', onKey);

  // ---------------------------------------------------------------- loading and deleting

  /** The range as the API takes it: received from the first day's midnight up to the midnight after the last. */
  function bounds() {
    const from = dayStart(days.from), to = dayStart(days.to, 1);
    return { from: from ? from.toISOString() : undefined, to: to ? to.toISOString() : undefined };
  }

  /** How far the track goes: the legs added up, except the ones no longer than the fixes' own uncertainty (a phone lying still wanders). */
  function travelled() {
    let total = 0, at = null;
    for (const f of fixes) {
      if (!at || f._t - at._t > GAP_MS) { at = f; continue; }
      const d = metresBetween(at, f);
      if (d > Math.max(15, at.accuracy_m || 0, f.accuracy_m || 0)) { total += d; at = f; }
    }
    return total;
  }

  function showAll() {
    const n = fixes.length;
    scroller.hidden = !n;
    empty.hidden = !!n;
    body.style.height = `${n * ROW_H}px`;
    if (n) {
      const parts = [plural(n, 'fix', 'fixes'), `about ${distance(travelled())}`, `${stamp(fixes[0]._t, { seconds: false })} to ${stamp(fixes[n - 1]._t, { seconds: false })}`];
      summary.replaceChildren(el('strong', {}, entity.name), ` · ${parts.join(' · ')}`);
      if (capped) summary.append(el('span', { class: 'bad', id: 'history-capped' }, ` · only the oldest ${fmtNum(MAX_FIXES)} fixes of this range are shown: choose fewer days to see the rest`));
    } else {
      summary.replaceChildren(el('strong', {}, entity.name));
      const wider = preset !== 'all' && entity.latest;
      empty.replaceChildren(el('p', {}, entity.latest ? `${entity.name} has no fixes in these days.` : `${entity.name} has not reported a position yet.`));
      if (wider) empty.append(el('button', { id: 'btn-all-time', onClick: () => { preset = 'all'; days = presetDays('all'); showRange(); load({ fit: true }); } }, 'Show all time'));
    }
    drawnFrom = drawnTo = -1;
    drawTrack();
    selectionChanged();
  }

  async function load({ fit = false } = {}) {
    const seq = ++loadSeq;
    prefs.set('history.entity', entity.id);
    ctx.setParams(preset === 'custom' ? { entity: entity.id, from: days.from, to: days.to } : { entity: entity.id, range: preset });
    ctx.setTitle(`History of ${entity.name}`);
    entityPick.setValue(entity.id);
    map.closePopup();
    ring.remove();
    hoverRing.remove();
    focusId = null;
    anchorRow = null;
    summary.replaceChildren(el('strong', {}, entity.name), ' · loading…');
    try {
      const got = await allFixes(entity.id, {
        ...bounds(), max: MAX_FIXES,
        cancelled: () => gone || seq !== loadSeq,
        onProgress: (n) => { if (seq === loadSeq && n >= 10000) summary.replaceChildren(el('strong', {}, entity.name), ` · loading… ${fmtNum(n)} fixes`); },
      });
      if (!got || gone || seq !== loadSeq) return;
      fixes = got.fixes;
      capped = got.capped;
      for (const f of fixes) f._t = fixTime(f);
    } catch (e) {
      if (gone || seq !== loadSeq || e.status === 401) return;
      fixes = [];
      capped = false;
      toast(e.status === 404 ? `${entity.name} is no longer on the server.` : e.message);
    }
    selection.clear();
    scroller.scrollTop = 0;
    showAll();
    if (fixes.length && (fit || !hasView(map))) fitTo(map, fixes.map((f) => [f.lat, f.lon]));
    else if (!hasView(map)) showSomewhere();
    else drawPoints();
  }

  async function deleteSelected() {
    const ids = [...selection];
    if (!ids.length) return;
    const all = ids.length === fixes.length;
    const ok = await confirmDialog({
      title: `Delete ${plural(ids.length, 'fix', 'fixes')}?`,
      text: `${all ? `Every fix of ${entity.name} shown here` : `The ${plural(ids.length, 'selected fix', 'selected fixes')} of ${entity.name}`} will be deleted from the server for good. This cannot be undone.`,
      action: 'Delete', danger: true,
    });
    if (!ok || gone) return;
    deleteBtn.disabled = true;
    try {
      const n = await api.deleteFixes({ entity_id: entity.id, ids });
      const dead = new Set(ids);
      fixes = fixes.filter((f) => !dead.has(f.id));
      selection.clear();
      if (focusId != null && dead.has(focusId)) { focusId = null; ring.remove(); map.closePopup(); }
      anchorRow = null;
      showAll();
      toast(`Deleted ${plural(n, 'fix', 'fixes')} of ${entity.name}.`, { info: true });
      // The newest fix may have been among them: the entity's latest is the server's to say.
      api.entities().then((list) => { if (!gone) { entities = list; entity = list.find((e) => e.id === entity.id) || entity; } }).catch(() => {});
    } catch (e) {
      if (e.status === 401) return;
      // Some of it may have gone (a long selection is sent in parts): show what the server has now.
      toast(`Deleting failed: ${e.message}`);
      await load();
    }
  }

  /** Nothing to fit the map to: where the entity was last seen, or else the world. */
  function showSomewhere() {
    if (entity.latest) map.setView([entity.latest.lat, entity.latest.lon], 13);
    else worldView(map);
  }

  showRange();
  await load({ fit: true });

  return () => {
    gone = true;
    if (scrollFrame) cancelAnimationFrame(scrollFrame);
    resized.disconnect();
    document.removeEventListener('keydown', onKey);
    mapBox.removeEventListener('pointerdown', onDown, true);
    map.remove();
  };
}
