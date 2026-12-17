// The Data page: whose each entity is and how much the server holds of it,
// and deleting it in bulk: an entity's fixes before a day or between two,
// all of them, or the entity itself; or, for every entity at once,
// everything before a day. (Single fixes, and the ones in an area of the
// map, are deleted on the History page.)

import { el, toast, plural, fmtNum, debounce, userColor } from '../../_ui/js/util.js';
import { modal, combo } from '../../_ui/js/widgets.js';
import { icon } from '../../_ui/js/icons.js';
import { api, people, loadUsers } from '../api.js';
import { entityColor, stamp, ago, dayOf, dayStart } from '../fmt.js';

const COLS = 'minmax(160px, 1.4fr) minmax(130px, 170px) 100px minmax(170px, 1fr) 100px 190px 190px 76px';

export async function mount(ctx) {
  let gone = false;
  let entities = [];
  let stats = new Map(); // entity id -> {fixes, first_received_at, last_received_at}

  const table = el('div', { class: 'table static-header data-table', id: 'data-table', role: 'table', 'aria-label': 'Entities' });
  table.style.setProperty('--cols', COLS);
  const note = el('p', { class: 'hint' },
    'Everything the server has recorded, by entity. The owner is the user of the portal whose it is: for information ',
    'only, since everyone sees every entity and can delete any of it. Deleting here is for good: there is no undo, and a deleted fix is ',
    'gone from the tracker, though backups of the database made before still hold it. A phone that is still ',
    'reporting makes its entity again, without its history, the next time it reports.');
  ctx.main.append(el('div', { class: 'data-page' }, note, table));

  const oldBtn = el('button', {
    id: 'btn-delete-old', class: 'danger', title: 'Delete fixes of every entity by when they were received',
    onClick: () => deleteDialog(null),
  }, icon('trash'), 'Delete by date…');
  ctx.toolbar.append(el('span', { class: 'spacer' }), oldBtn);

  const statOf = (e) => stats.get(e.id) || { fixes: 0, first_received_at: null, last_received_at: null };
  const total = () => entities.reduce((n, e) => n + statOf(e).fixes, 0);

  function render() {
    const cell = (cls, ...children) => el('div', { class: cls || null, role: 'cell' }, ...children);
    const when = (v) => (v ? el('span', { title: ago(v) }, stamp(v, { seconds: false })) : el('span', { class: 'muted' }, 'none'));
    table.replaceChildren(el('div', { class: 'row header', role: 'row' },
      ['Entity', 'Owner', 'Source', 'ID', 'Fixes', 'First fix', 'Latest fix', ''].map((label, i) =>
        el('div', { role: 'columnheader', class: i === 4 ? 'num' : null }, label))));
    // Whose an entity can be: the portal's users, each with their colour.
    const owners = people.list.map((u) => ({
      value: u.id, label: u.name, color: userColor(u, people.list), hint: u.is_virtual ? 'not a person' : '',
    }));
    for (const e of entities) {
      const s = statOf(e);
      table.append(el('div', { class: 'row', role: 'row', dataset: { id: e.id } },
        cell('name', el('span', { class: 'dot', style: { background: entityColor(e, entities) } }), el('span', { class: 'data-name' }, e.name)),
        cell('owner', ownerPicker(e, owners)),
        cell('', el('span', { class: 'chip small' }, e.source)),
        cell('mono muted', el('span', { title: e.id }, e.id)),
        cell('num', fmtNum(s.fixes)),
        cell('', when(s.first_received_at)),
        cell('', when(s.last_received_at)),
        cell('actions',
          el('a', { class: 'row-link', href: `#/history?entity=${encodeURIComponent(e.id)}&range=all`, title: `The history of ${e.name}`, 'aria-label': `History of ${e.name}` }, icon('clock')),
          el('button', { class: 'danger', title: `Delete data of ${e.name}…`, 'aria-label': `Delete data of ${e.name}`, onClick: () => deleteDialog(e) }, icon('trash')))));
    }
    if (!entities.length) {
      table.append(el('div', { class: 'empty' }, 'Nothing has reported to this tracker yet.'));
    } else {
      table.append(el('div', { class: 'row total-row', role: 'row' },
        cell('', plural(entities.length, 'entity', 'entities')), cell(''), cell(''), cell(''), cell('num', fmtNum(total())), cell(''), cell(''), cell('')));
    }
    oldBtn.disabled = !total();
  }

  /**
   * The box that says whose an entity is and changes it: one of the portal's
   * users, or emptied for nobody's. The server is told at once; if it
   * refuses, the box goes back to what the server has.
   */
  function ownerPicker(e, owners) {
    const picker = combo({
      options: owners, value: e.owner_id, placeholder: 'Nobody', allowClear: true, inputClass: 'cell-input',
      title: `Whose ${e.name} is`,
      onChange: async (value, option) => {
        try {
          const saved = await api.setOwner(e.id, value);
          if (gone) return;
          e.owner_id = saved.owner_id;
          toast(option ? `${e.name} is now ${option.label}'s.` : `${e.name} is now nobody's.`, { info: true });
        } catch (err) {
          if (gone || err.status === 401) return;
          picker.setValue(e.owner_id);
          toast(err.message);
        }
      },
    });
    picker.input.setAttribute('aria-label', `Owner of ${e.name}`);
    return picker.el;
  }

  async function load() {
    try {
      const [list, st] = await Promise.all([api.entities(), api.stats(), loadUsers()]);
      if (gone) return;
      entities = list;
      stats = new Map(st.entities.map((s) => [s.id, s]));
      render();
    } catch (e) {
      if (gone || e.status === 401) return;
      toast(e.message);
    }
  }

  /**
   * The dialog that deletes: of one entity (the fixes received before a day,
   * between two days, all of them, or the entity itself) or, with no entity,
   * of every entity (before a day, between two, or everything). It says how
   * many fixes the choice comes to (the server counts) before anything goes.
   */
  function deleteDialog(entity) {
    const whose = entity ? `of ${entity.name}` : 'of every entity';
    const today = dayOf(new Date());
    const beforeBox = el('input', { type: 'date', id: 'del-before', max: today, 'aria-label': 'Before this day' });
    const fromBox = el('input', { type: 'date', id: 'del-from', 'aria-label': 'From this day' });
    const toBox = el('input', { type: 'date', id: 'del-to', 'aria-label': 'To this day, included' });
    const count = el('p', { class: 'hint notice', id: 'del-count', 'aria-live': 'polite' });
    let mode = 'before';
    const option = (value, ...label) => {
      const radio = el('input', { type: 'radio', name: 'del-mode', value, checked: value === mode });
      radio.addEventListener('change', () => { mode = value; preview(); });
      return el('label', { class: 'check del-option' }, radio, el('span', {}, ...label));
    };
    // Typing in a date box means that option.
    const choose = (value) => () => {
      mode = value;
      for (const r of form.querySelectorAll('input[name="del-mode"]')) r.checked = r.value === value;
      preview();
    };
    beforeBox.addEventListener('input', choose('before'));
    fromBox.addEventListener('input', choose('range'));
    toBox.addEventListener('input', choose('range'));
    const form = el('div', { class: 'del-form' },
      option('before', 'Fixes received before ', beforeBox),
      option('range', 'Fixes received from ', fromBox, ' to ', toBox, ' (both days included)'),
      option('all', entity ? 'All of its fixes: the entity stays, with no position' : 'Every fix of every entity: the entities stay, with no position'),
      entity ? option('entity', 'The entity itself, with all of its fixes') : null,
      count);

    /** What the choice selects, as the API takes it; a string says what is still missing. */
    function selector() {
      const sel = entity ? { entity_id: entity.id } : {};
      if (mode === 'before') {
        const d = dayStart(beforeBox.value);
        return d ? { ...sel, to: d.toISOString() } : 'Choose the day.';
      }
      if (mode === 'range') {
        const a = dayStart(fromBox.value), b = dayStart(toBox.value, 1);
        if (!a || !b) return 'Choose both days.';
        if (a >= b) return 'The first day is after the last.';
        return { ...sel, from: a.toISOString(), to: b.toISOString() };
      }
      return { ...sel, all: true };
    }

    let seq = 0;
    let counted = null; // how many fixes the choice came to, once the server has said
    const setAction = () => {
      const btn = m.el.querySelector('.modal-foot button.danger');
      if (btn) btn.disabled = counted == null || (counted === 0 && mode !== 'entity');
    };
    const ask = debounce(async (sel, mine) => {
      try {
        const n = await api.countFixes(sel);
        if (mine !== seq) return;
        counted = n;
        if (mode === 'entity') {
          count.textContent = `${entity.name} and ${n ? `all ${plural(n, 'fix', 'fixes')} of it` : 'nothing else (it has no fixes)'} will be deleted. If it is still reporting, it comes back, without its history, at its next report.`;
        } else {
          count.textContent = n ? `${plural(n, 'fix', 'fixes')} ${whose} will be deleted.` : `Nothing to delete: no fixes ${whose} match.`;
        }
      } catch (e) {
        if (mine !== seq) return;
        counted = null;
        count.textContent = e.message;
      }
      setAction();
    }, 200);
    function preview() {
      const sel = selector();
      const mine = ++seq;
      counted = null;
      setAction();
      if (typeof sel === 'string') { count.textContent = sel; return; }
      count.textContent = 'Counting…';
      ask(sel, mine);
    }

    const m = modal({
      title: entity ? `Delete data of ${entity.name}` : 'Delete data of every entity',
      body: form,
      actions: [{ label: 'Cancel' }, {
        label: 'Delete', danger: true,
        onClick: async () => {
          const sel = selector();
          if (typeof sel === 'string' || counted == null) return false;
          try {
            if (mode === 'entity') {
              const n = await api.deleteEntity(entity.id);
              toast(`Deleted ${entity.name} and ${plural(n.deleted, 'fix', 'fixes')}.`, { info: true });
            } else {
              const n = await api.deleteFixes(sel);
              toast(`Deleted ${plural(n, 'fix', 'fixes')} ${whose}.`, { info: true });
            }
          } catch (e) {
            if (e.status !== 401) toast(`Deleting failed: ${e.message}`);
            await load();
            return false;
          }
          await load();
          return true;
        },
      }],
    });
    preview();
  }

  await load();
  return () => { gone = true; };
}
