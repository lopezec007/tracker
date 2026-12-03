// The Map page: where every entity is now. The latest fix of each, drawn on
// the map and listed beside it, asked for again every half minute.

import { el, toast } from '../../_ui/js/util.js';
import { icon } from '../../_ui/js/icons.js';
import { api, ownerOf } from '../api.js';
import { L, createMap, fitTo, hasView, worldView, popupBody } from '../map.js';
import { entityColor, fixTime, stamp, ago, coords, accuracy, metres, speed, heading, battery, metadata } from '../fmt.js';

const REFRESH_MS = 30_000;
/** A latest fix older than this is drawn faded: the entity has gone quiet. */
const STALE_MS = 60 * 60 * 1000;
/** Slower than this (m/s), a heading is noise and no arrow is drawn. */
const MOVING_MPS = 0.5;

export async function mount(ctx) {
  const list = el('div', { class: 'entity-list', role: 'list', 'aria-label': 'Entities' });
  const mapBox = el('div', { class: 'map-box', id: 'map' });
  ctx.main.append(el('div', { class: 'map-page' }, el('aside', { class: 'entity-side' }, list), mapBox));
  const map = createMap(mapBox);

  const updated = el('span', { class: 'label', id: 'map-updated' });
  const fitBtn = el('button', { id: 'btn-fit', title: 'Show every entity on the map', onClick: () => fitAll(true) }, 'Fit all');
  ctx.toolbar.append(
    fitBtn,
    el('button', { id: 'btn-refresh', class: 'icon-only', title: 'Ask the server again now (it is asked every half minute anyway)', 'aria-label': 'Refresh', onClick: () => refresh() },
      icon('refresh'), 'Refresh'),
    updated);

  let entities = [];
  const drawn = new Map(); // entity id -> {marker, circle}
  let first = true;
  let stopped = false;
  let selected = ctx.params.get('entity') || null; // #/map?entity=ID opens on that one

  const located = () => entities.filter((e) => e.latest);
  const pointOf = (e) => [e.latest.lat, e.latest.lon];

  function fitAll(animate = false) {
    fitTo(map, located().map(pointOf), { animate });
  }

  /** The marker: a dot in the entity's colour (with an arrow when it is moving) and its name. */
  function markerIcon(e, color) {
    const f = e.latest;
    const moving = f.heading_deg != null && (f.speed_mps || 0) >= MOVING_MPS;
    const stale = Date.now() - fixTime(f) > STALE_MS;
    return L.divIcon({
      className: `entity-marker${stale ? ' stale' : ''}`,
      iconSize: [0, 0],
      html: el('div', { class: 'entity-marker-in' },
        moving ? el('span', { class: 'entity-arrow', style: { transform: `rotate(${f.heading_deg}deg)`, borderBottomColor: color } }) : null,
        el('span', { class: 'entity-dot', style: { background: color } }),
        el('span', { class: 'entity-name' }, e.name)),
    });
  }

  function popupFor(e) {
    const f = e.latest;
    const t = fixTime(f);
    return popupBody(e.name, [
      ['Time', `${stamp(t)} (${ago(t)})`],
      ['Position', coords(f)],
      ['Accuracy', accuracy(f.accuracy_m)],
      ['Altitude', metres(f.altitude_m)],
      ['Speed', speed(f.speed_mps)],
      ['Heading', heading(f.heading_deg)],
      ['Battery', battery(f.battery_pct)],
      ['Received', Math.abs(Date.parse(f.received_at) - t) > 60_000 ? stamp(f.received_at) : ''],
      ['Source', e.source],
      ['Owner', ownerOf(e) ? ownerOf(e).name : ''],
      ['Details', metadata(f.metadata)],
    ], el('a', { class: 'fix-popup-link', href: `#/history?entity=${encodeURIComponent(e.id)}` }, 'History'));
  }

  function select(id, { pan = true } = {}) {
    selected = id;
    ctx.setParams({ entity: id });
    for (const item of list.children) item.setAttribute('aria-current', String(item.dataset.id === id));
    const d = drawn.get(id);
    const e = entities.find((x) => x.id === id);
    if (!d || !e) return;
    if (pan) map.setView(pointOf(e), hasView(map) ? Math.max(map.getZoom(), 15) : 15);
    d.marker.openPopup();
  }

  function render() {
    // The list.
    list.replaceChildren();
    if (!entities.length) {
      list.append(el('p', { class: 'empty' }, 'Nothing has reported to this tracker yet.'));
    }
    for (const e of entities) {
      const color = entityColor(e, entities);
      const f = e.latest;
      const t = f ? fixTime(f) : null;
      const stale = f && Date.now() - t > STALE_MS;
      const facts = f ? [accuracy(f.accuracy_m), (f.speed_mps || 0) >= MOVING_MPS ? speed(f.speed_mps) : '', battery(f.battery_pct)].filter(Boolean).join(' · ') : '';
      list.append(el('button', {
        class: `entity-item${stale ? ' stale' : ''}`, role: 'listitem', dataset: { id: e.id }, disabled: !f,
        'aria-current': String(e.id === selected),
        title: f ? `${e.name}: last seen ${stamp(t)}` : `${e.name} has not reported a position`,
        onClick: () => select(e.id),
      },
      el('span', { class: 'dot', style: { background: color } }),
      el('span', { class: 'entity-item-text' },
        el('span', { class: 'entity-item-name' }, e.name),
        el('span', { class: 'entity-item-age' }, f ? ago(t) : 'no position yet'),
        facts ? el('span', { class: 'entity-item-facts' }, facts) : null)));
    }

    // The markers: moved where they are, made where they are new, removed where the entity is gone.
    const seen = new Set();
    for (const e of located()) {
      seen.add(e.id);
      const color = entityColor(e, entities);
      const at = pointOf(e);
      let d = drawn.get(e.id);
      if (!d) {
        d = {
          marker: L.marker(at, { keyboard: true, title: e.name, riseOnHover: true }).addTo(map),
          circle: L.circle(at, { radius: 1, weight: 1, interactive: false }).addTo(map),
        };
        d.marker.bindPopup(() => popupFor(entities.find((x) => x.id === e.id) || e), { minWidth: 220 });
        d.marker.on('click', () => select(e.id, { pan: false }));
        drawn.set(e.id, d);
      }
      d.marker.setLatLng(at).setIcon(markerIcon(e, color));
      const acc = e.latest.accuracy_m;
      d.circle.setLatLng(at).setRadius(acc || 1).setStyle({ color, fillColor: color, fillOpacity: 0.12, opacity: acc ? 0.6 : 0, fill: !!acc });
      if (d.marker.isPopupOpen()) d.marker.setPopupContent(popupFor(e));
    }
    for (const [id, d] of drawn) {
      if (seen.has(id)) continue;
      d.marker.remove();
      d.circle.remove();
      drawn.delete(id);
    }
    fitBtn.disabled = !located().length;
  }

  async function refresh() {
    try {
      const got = await api.entities();
      if (stopped) return;
      entities = got;
      render();
      updated.textContent = `Updated ${stamp(Date.now()).slice(11)}`;
      updated.title = 'When the positions were last asked for';
      if (first) {
        first = false;
        if (selected && drawn.has(selected)) select(selected);
        else fitAll();
      }
    } catch (e) {
      if (stopped || e.status === 401) return;
      updated.textContent = 'Not updated';
      updated.title = e.message;
      if (first) toast(e.message);
      if (!hasView(map)) worldView(map);
    }
  }

  await refresh();
  const timer = setInterval(() => { if (!document.hidden) refresh(); }, REFRESH_MS);
  // Back on a tab that was in the background: what it shows may be old.
  const onVisible = () => { if (!document.hidden) refresh(); };
  document.addEventListener('visibilitychange', onVisible);

  return () => {
    stopped = true;
    clearInterval(timer);
    document.removeEventListener('visibilitychange', onVisible);
    map.remove();
  };
}
