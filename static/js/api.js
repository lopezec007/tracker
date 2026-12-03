// Thin wrappers around the JSON API (README, "API"), on Burrow's shared fetch
// wrapper (../_ui/js/api.js). Every function returns a promise that rejects
// with an Error whose message is the server's error text (err.status has the
// HTTP status). A 401 means the portal's session is over: the wrapper sends
// the browser to the portal's login, which comes back here afterwards.
//
// Paths are relative ("api/entities"): the page is at the app's root whether
// that is / (the web UI alone on a port) or /tracker/ (behind the portal).

import { makeReq, query } from '../_ui/js/api.js';

const req = makeReq('Tracker');
const enc = encodeURIComponent;

/** The most fixes one GET of an entity's history returns (the server's MaxLimit). */
export const PAGE = 10000;
/** The most fix ids one delete names (well under the server's limit and its body size). */
const DELETE_CHUNK = 20000;

export const api = {
  /** {tile_url, tile_max_zoom} */
  config: () => req('GET', 'api/config'),
  /** The portal's users, by name: [{id, name, color, is_virtual}]. Who an entity can belong to. */
  users: () => req('GET', 'api/users'),
  /** Say whose an entity is: a user's id, or null for nobody's. Resolves to the entity. */
  setOwner: (id, ownerId) => req('PUT', `api/entities/${enc(id)}`, { owner_id: ownerId }),
  /** Every entity with its latest fix, by name. */
  entities: () => req('GET', 'api/entities'),
  /** {entities: [{id, fixes, first_received_at, last_received_at}]} */
  stats: () => req('GET', 'api/stats'),
  /** One page of an entity's history, oldest first: from (inclusive) and to (exclusive) are RFC 3339, on received_at. */
  fixes: (id, { from, to, limit = PAGE } = {}) => req('GET', `api/entities/${enc(id)}/fixes${query({ from, to, limit })}`),
  /** Delete an entity and all of its fixes: {deleted: fixes}. */
  deleteEntity: (id) => req('DELETE', `api/entities/${enc(id)}`),
  /**
   * Delete the fixes a selector names: {entity_id?, ids?, from?, to?, all?}
   * (see the server's POST /api/fixes/delete). Resolves to how many went.
   * A long list of ids is sent in several requests.
   */
  async deleteFixes(sel) {
    if (!sel.ids || sel.ids.length <= DELETE_CHUNK) return (await req('POST', 'api/fixes/delete', sel)).deleted;
    let deleted = 0;
    for (let i = 0; i < sel.ids.length; i += DELETE_CHUNK) {
      deleted += (await req('POST', 'api/fixes/delete', { ...sel, ids: sel.ids.slice(i, i + DELETE_CHUNK) })).deleted;
    }
    return deleted;
  },
  /** How many fixes a selector names, deleting nothing. */
  countFixes: async (sel) => (await req('POST', 'api/fixes/delete', { ...sel, dry_run: true })).deleted,
};

/** The server's facts the pages need: the map's tiles. Loaded before the first page (app.js). */
export const config = { tile_url: '', tile_max_zoom: 19 };
export async function loadConfig() { Object.assign(config, await api.config()); }

/**
 * The portal's users, for saying whose an entity is (its owner_id is one of
 * their ids). Loaded before the first page and again by the page that sets
 * owners; a page that only shows them makes do with what is here.
 */
export const people = { list: [] };
export async function loadUsers() { people.list = await api.users(); return people.list; }
/** The user an entity belongs to, or null: nobody's, or a user made since the list was loaded. */
export const ownerOf = (entity) => (entity && entity.owner_id != null && people.list.find((u) => u.id === entity.owner_id)) || null;

/**
 * Every fix of an entity received in [from, to), oldest first, fetched a page
 * at a time: a full page means there may be more, and the next one starts at
 * the last fix's received_at. `from` is inclusive, so the fixes received at
 * that very instant (one upload from a phone shares a receive time) come
 * back again and are dropped by id: ids grow with received_at.
 *
 *   onProgress(n)    after each page, with the number of fixes so far
 *   cancelled()      asked before each page; true stops and resolves to null
 *   max              stop there: {fixes, capped: true}
 */
export async function allFixes(id, { from, to, onProgress, cancelled, max = Infinity } = {}) {
  const out = [];
  let cursor = from;
  let lastId = -Infinity;
  for (;;) {
    if (cancelled && cancelled()) return null;
    const got = await api.fixes(id, { from: cursor, to, limit: PAGE });
    let fresh = 0;
    for (const f of got) {
      if (f.id > lastId) { out.push(f); fresh++; }
    }
    if (onProgress) onProgress(out.length);
    if (got.length < PAGE || !fresh) return { fixes: out, capped: false };
    if (out.length >= max) return { fixes: out.slice(0, max), capped: true };
    lastId = out[out.length - 1].id;
    cursor = out[out.length - 1].received_at;
  }
}
