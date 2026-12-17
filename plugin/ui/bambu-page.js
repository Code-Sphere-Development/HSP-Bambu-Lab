// @ts-nocheck -- plain browser JS served as-is by the core
// bambu-page: the Bambu Lab printers of this system (list, connection mode, remove)
// and the Bambu cloud login state. Inside the "Gerät hinzufügen" dialog:
// the search for printers on the network with the access code (bambu-add-page)
// and the Bambu cloud (bambu-cloud-pane: login, printers of the account).
// DOM is built with createElement/textContent only. The password and tokens are
// only sent to the plugin's actions, never kept in the page after sending.
const PLUGIN_ID = 'bambulab';
const REFRESH_MS = 5000;

// --- texts ---------------------------------------------------------------------
// Inside the sandbox frame of market plugins the page has an opaque origin: it
// cannot fetch /api and cannot submit forms. Texts therefore come from
// window.smarthome.t (the bridge knows the plugin's translations); only
// outside the sandbox the config-schema endpoint is the fallback.

let texts = {};

async function loadTexts() {
  if (window.origin === 'null') return; // sandboxed: no fetch of /api possible
  try {
    const res = await fetch(`/api/v1/admin/plugins/${PLUGIN_ID}/config-schema`, { credentials: 'same-origin' });
    if (!res.ok) return;
    const tr = (await res.json()).translations || {};
    const lang = (document.documentElement.lang || 'de').slice(0, 2);
    texts = { ...(tr.de || {}), ...(tr[lang] || {}) };
  } catch {
    texts = {};
  }
}

/** The text for key, or undefined if neither the bridge nor the fallback knows it. */
function lookup(key) {
  const t = window.smarthome && window.smarthome.t;
  if (typeof t === 'function') {
    const v = t(key);
    if (typeof v === 'string' && v !== '' && v !== key) return v;
  }
  return texts[key];
}

function tr(key, params) {
  let msg = lookup(key);
  if (msg === undefined) msg = key;
  if (params) msg = msg.replace(/\{(\w+)\}/g, (whole, name) => (name in params ? String(params[name]) : whole));
  return msg;
}

const call = (action, payload) => window.smarthome.pluginAction(PLUGIN_ID, action, payload || {});

/** The plugin's own error code ("plugin_duplicate" -> "duplicate"). */
function errorCode(e) {
  const code = e && e.code ? String(e.code) : '';
  return code.startsWith('plugin_') ? code.slice('plugin_'.length) : code;
}

function errorText(e) {
  const code = errorCode(e);
  const known = code ? lookup(`bambulab.err.${code}`) : undefined;
  if (known !== undefined) return known;
  return e && e.message ? e.message : String(e);
}

const MODES = { local: 'bambulab.ui.mode.local', cloud: 'bambulab.ui.mode.cloud', auto: 'bambulab.ui.mode.auto' };
const VIA = { local: 'bambulab.ui.via.local', cloud: 'bambulab.ui.via.cloud' };
const REGIONS = { world: 'bambulab.add.cloud.region_world', china: 'bambulab.add.cloud.region_china' };

// --- validation, the same rules as the Go code --------------------------------

export function validSerial(s) {
  return /^[0-9A-Za-z]{10,24}$/.test(s.trim());
}

export function validHost(h) {
  if (h.length === 0 || h.length > 253) return false;
  if (/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.test(h)) return h.split('.').every((p) => Number(p) <= 255 && !/^0\d/.test(p));
  if (h.includes(':')) return /^[0-9a-fA-F:.]+$/.test(h) && (h.match(/:/g) || []).length >= 2 && h.length <= 45;
  return h.split('.').every((l) => l.length > 0 && l.length <= 63 && !l.startsWith('-') && !l.endsWith('-') && /^[A-Za-z0-9_-]+$/.test(l));
}

export function validAccessCode(c) {
  return c.length >= 4 && c.length <= 32 && /^[\x21-\x7e]+$/.test(c);
}

/** Error text per field name (empty object: valid). Serial and host are only checked when typed. */
export function validate(v) {
  const errors = {};
  if (!validAccessCode(v.access_code)) errors.access_code = tr('bambulab.val.access_code');
  const serial = v.serial.trim();
  if (serial !== '' && !validSerial(serial)) errors.serial = tr('bambulab.val.serial');
  const host = v.host.trim();
  if (host !== '' && !validHost(host)) errors.host = tr('bambulab.val.host');
  const name = v.name.trim();
  if ([...name].length > 64) errors.name = tr('bambulab.val.name_long');
  return errors;
}

// --- DOM -----------------------------------------------------------------------

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  Object.assign(node, props);
  node.append(...children);
  return node;
}

function button(label, onClick, className = '') {
  const b = el('button', { type: 'button', textContent: label, className });
  b.addEventListener('click', onClick);
  return b;
}

const style = `
  :host { display: block; padding: 1rem; font-family: inherit; }
  h2 { margin: 0 0 .75rem; font-size: 1.25rem; }
  h3 { margin: 1rem 0 .5rem; font-size: 1rem; }

  .row { display: flex; flex-wrap: wrap; gap: .5rem; align-items: center; }
  .meta { color: var(--color-text-muted, #888); font-size: .85rem; }
  .mono { font-family: ui-monospace, monospace; word-break: break-all; }
  .error { color: var(--color-problem, #c00); }
  .ok { color: var(--color-accent, #080); }
  .notice { border: 1px solid var(--color-warn, #b80); border-radius: .5rem; padding: .6rem .75rem; background: color-mix(in srgb, var(--color-warn, #b80) 15%, transparent); }
  .table-wrap { overflow-x: auto; }
  table { border-collapse: collapse; width: 100%; }
  th, td { text-align: left; padding: .35rem .6rem; border-bottom: 1px solid var(--color-border, #8883); white-space: nowrap; }
  td.actions { display: flex; gap: .5rem; align-items: center; }
  ul.found { list-style: none; margin: .5rem 0; padding: 0; display: grid; gap: .4rem; max-width: 32rem; }
  ul.found li { display: flex; gap: .5rem; align-items: center; justify-content: space-between; border: 1px solid var(--color-border, #8884); border-radius: var(--radius-m, .625rem); padding: .5rem .75rem; }
  ul.found li.selected { border-color: var(--color-accent, #0c625c); background: color-mix(in srgb, var(--color-accent, #0c625c) 12%, transparent); }
  details { margin-block: .75rem; }
  summary { cursor: pointer; font-weight: 600; margin-bottom: .5rem; }
  label.field { display: grid; gap: .35rem; margin-block: .6rem; max-width: 28rem; }
  /* Same look as the app's controls: the theme tokens reach into the shadow DOM. */
  input {
    font: inherit; padding: var(--space-2, .5rem) var(--space-3, .75rem); min-height: var(--control-height, 2.5rem); box-sizing: border-box;
    border-radius: var(--radius-m, .625rem); border: 1px solid var(--color-border, #8884);
    background: var(--color-surface-raised, #fff); color: var(--color-text, inherit); max-width: 100%;
  }
  select {
    font: inherit; padding: var(--space-1, .25rem) var(--space-2, .5rem); min-height: 2rem; box-sizing: border-box;
    border-radius: var(--radius-m, .625rem); border: 1px solid var(--color-border, #8884);
    background: var(--color-surface-raised, #fff); color: var(--color-text, inherit); max-width: 100%;
  }
  .tabs { display: flex; gap: .5rem; margin-bottom: .75rem; flex-wrap: wrap; }
  button.tab[aria-pressed="true"] { border-color: var(--color-accent, #0c625c); background: color-mix(in srgb, var(--color-accent, #0c625c) 14%, transparent); }
  label.check { display: flex; gap: .5rem; align-items: center; margin-block: .6rem; }
  input[aria-invalid="true"] { border-color: var(--color-problem, #c00); }
  input:focus-visible { outline: 2px solid var(--color-accent, #0c625c); outline-offset: 1px; }
  button {
    font: inherit; font-weight: 600; cursor: pointer; padding: var(--space-1, .25rem) var(--space-3, .75rem); min-height: 2rem;
    border-radius: var(--radius-m, .625rem); border: 1px solid var(--color-border, #8884);
    background: var(--color-surface-raised, #fff); color: var(--color-text, inherit);
  }
  button:hover:not(:disabled) { border-color: color-mix(in srgb, var(--color-text, #000) 30%, var(--color-border, #8884)); }
  button:focus-visible { outline: 2px solid var(--color-accent, #0c625c); outline-offset: 2px; }
  button:disabled { opacity: .55; cursor: default; }
  button.primary, button.danger { min-height: var(--control-height, 2.5rem); padding-inline: var(--space-4, 1rem); border-color: transparent; }
  button.primary { background: var(--color-accent, #0c625c); color: var(--color-accent-text, #fff); }
  button.danger { background: var(--color-problem, #c0392b); color: #fff; }

  /* The diagnostics dialog: a fixed layer inside the page, never wider than the frame.
     The frame is only as tall as the page, so the page is made tall enough while it is open. */
  :host(.diag-open) { min-height: 34rem; box-sizing: border-box; }
  .backdrop {
    position: fixed; inset: 0; z-index: 10; display: flex; align-items: flex-start; justify-content: center;
    padding: 1rem; box-sizing: border-box; background: color-mix(in srgb, #000 55%, transparent);
  }
  .modal {
    display: flex; flex-direction: column; gap: .6rem; box-sizing: border-box; width: min(100%, 56rem); max-height: 100%; overflow: auto;
    padding: 1rem; border-radius: var(--radius-m, .625rem); border: 1px solid var(--color-border, #8884);
    background: var(--color-surface-raised, #fff); color: var(--color-text, inherit);
  }
  .modal h3 { margin: 0; overflow-wrap: anywhere; }
  .modal p { margin: 0; }
  .modal:focus { outline: none; }
  textarea.raw {
    font: .8rem ui-monospace, monospace; box-sizing: border-box; width: 100%; height: 18rem; min-height: 8rem; flex: 0 1 auto; resize: vertical;
    white-space: pre; overflow: auto; padding: var(--space-2, .5rem); border-radius: var(--radius-m, .625rem);
    border: 1px solid var(--color-border, #8884); background: var(--color-surface-raised, #fff); color: var(--color-text, inherit);
  }
  textarea.raw:focus-visible { outline: 2px solid var(--color-accent, #0c625c); outline-offset: 1px; }
  @media (prefers-color-scheme: dark) {
    .modal, textarea.raw { background: var(--color-surface-raised, #1e1e1e); color: var(--color-text, #e8e8e8); }
  }
`;

const collator = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true });

/** Printers sorted by name (case-insensitive, natural numbers), then serial. */
function sortedByName(list) {
  return [...list].sort((a, b) => collator.compare(a.name, b.name) || (a.serial < b.serial ? -1 : a.serial > b.serial ? 1 : 0));
}

function messageNodes(message) {
  if (!message) return [];
  return [el('p', { className: message.kind, role: message.kind === 'error' ? 'alert' : 'status', textContent: message.text })];
}

/** The state text for the raw print state, or the raw value. */
function stateText(raw) {
  if (!raw) return '';
  const known = lookup(`bambulab.ui.state.${raw}`);
  return known !== undefined ? known : raw;
}

class BambuPage extends HTMLElement {
  data = null; // {printers, cloud}
  message = null; // {kind: 'error' | 'ok', text}
  confirmSerial = null; // serial waiting for the removal confirmation
  confirmLogout = false;
  diag = null; // the open diagnostics dialog: {serial, name, status: 'loading' | 'ok' | 'error', text}
  diagToken = null; // identifies the request whose answer the dialog still waits for
  diagArea = null;
  diagBox = null;
  diagFocus = false; // move the focus into the dialog after the next render

  async connectedCallback() {
    if (!this.shadowRoot) this.attachShadow({ mode: 'open' });
    await loadTexts();
    await this.refresh();
    this.timer = setInterval(() => this.refresh(true), REFRESH_MS);
  }

  disconnectedCallback() {
    clearInterval(this.timer);
  }

  async refresh(quiet = false) {
    try {
      this.data = await call('list');
      if (!quiet) this.message = this.message && this.message.kind === 'ok' ? this.message : null;
    } catch (e) {
      if (!quiet) this.message = { kind: 'error', text: `${tr('bambulab.ui.error')}: ${errorText(e)}` };
    }
    // The open dialog is not rebuilt: its text would lose the selection and the scroll position.
    if (this.diag) return;
    this.render();
  }

  render() {
    const parts = [el('style', { textContent: style }), ...messageNodes(this.message)];
    if (this.data) parts.push(this.cloudBlock(this.data.cloud), this.table(sortedByName(this.data.printers)));
    parts.push(el('p', {}, button(tr('bambulab.ui.refresh'), () => this.refresh())));
    this.diagArea = null;
    this.diagBox = null;
    this.classList.toggle('diag-open', Boolean(this.diag));
    if (this.diag) parts.push(this.diagModal());
    this.shadowRoot.replaceChildren(...parts);
    if (this.diag && this.diagFocus) {
      this.diagFocus = false;
      try {
        (this.diagArea || this.diagBox).focus({ preventScroll: true });
      } catch {
        // focus is a convenience only
      }
    }
  }

  /** The diagnostics dialog: the report as text in a read-only box, select-all button, close. */
  diagModal() {
    const d = this.diag;
    const body = [];
    if (d.status === 'loading') {
      body.push(el('p', { className: 'meta', role: 'status', textContent: tr('bambulab.ui.diag_loading') }));
    } else if (d.status === 'error') {
      body.push(el('p', { className: 'error', role: 'alert', textContent: d.text }));
    } else {
      const area = el('textarea', { className: 'raw', readOnly: true, spellcheck: false, wrap: 'off', value: d.text });
      area.setAttribute('aria-label', tr('bambulab.ui.diag_title', { name: d.name }));
      this.diagArea = area;
      body.push(el('p', { className: 'meta', textContent: tr('bambulab.ui.diag_hint') }), area);
    }
    const selectAll = button(tr('bambulab.ui.diag_select_all'), () => this.selectAll());
    selectAll.disabled = d.status !== 'ok';
    const box = el('div', { className: 'modal', role: 'dialog', tabIndex: -1 },
      el('h3', { id: 'diag-title', textContent: tr('bambulab.ui.diag_title', { name: d.name }) }), ...body,
      el('div', { className: 'row' }, selectAll, button(tr('bambulab.ui.diag_close'), () => this.closeDiag(), 'primary')));
    box.setAttribute('aria-modal', 'true');
    box.setAttribute('aria-labelledby', 'diag-title');
    box.addEventListener('keydown', (ev) => this.diagKey(ev, box));
    this.diagBox = box;
    const backdrop = el('div', { className: 'backdrop' }, box);
    backdrop.addEventListener('click', (ev) => {
      if (ev.target === backdrop) this.closeDiag();
    });
    return backdrop;
  }

  /** Escape closes the dialog, Tab stays inside it. */
  diagKey(ev, box) {
    try {
      if (ev.key === 'Escape') {
        ev.stopPropagation();
        this.closeDiag();
      } else if (ev.key === 'Tab') {
        const items = [...box.querySelectorAll('button:not(:disabled), textarea')];
        if (items.length === 0) return;
        const active = this.shadowRoot.activeElement;
        const i = items.indexOf(active);
        const next = ev.shiftKey ? (i <= 0 ? items.length - 1 : i - 1) : (i === items.length - 1 ? 0 : i + 1);
        ev.preventDefault();
        items[next].focus();
      }
    } catch {
      // keyboard help only
    }
  }

  /** Selects the whole text (no clipboard API in the sandbox): the user copies it. */
  selectAll() {
    const area = this.diagArea;
    if (!area) return;
    try {
      area.focus();
      area.select();
      area.setSelectionRange(0, area.value.length);
    } catch {
      // nothing to select
    }
  }

  async openDiag(p) {
    const token = {};
    this.diagToken = token;
    this.diag = { serial: p.serial, name: p.name, status: 'loading', text: '' };
    this.diagFocus = true;
    this.render();
    let next;
    try {
      const res = await call('raw', { serial: p.serial });
      next = { status: 'ok', text: String(JSON.stringify(res, null, 2) ?? '') };
    } catch (e) {
      next = { status: 'error', text: errorText(e) };
    }
    if (this.diagToken !== token || !this.diag) return;
    Object.assign(this.diag, next);
    this.diagFocus = true;
    this.render();
  }

  closeDiag() {
    this.diag = null;
    this.diagToken = null;
    this.render();
  }

  /** The Bambu cloud login: state, hint where to log in, logout. No token is ever shown. */
  cloudBlock(cloud) {
    const c = cloud || { logged_in: false };
    const who = c.account || tr('bambulab.ui.cloud.token_login');
    const kids = [el('h3', { textContent: tr('bambulab.ui.cloud.title') })];
    if (!c.logged_in) {
      kids.push(el('p', { className: 'meta', textContent: tr('bambulab.ui.cloud.off') }));
    } else if (c.expired) {
      kids.push(el('p', { className: 'notice', role: 'alert', textContent: tr('bambulab.ui.cloud.expired', { who }) }));
    } else {
      kids.push(el('p', { textContent: tr('bambulab.ui.cloud.on', { who, region: tr(REGIONS[c.region] || 'bambulab.add.cloud.region_world') }) }));
      if (c.expires) kids.push(el('p', { className: 'meta', textContent: tr('bambulab.ui.cloud.expires', { date: new Date(c.expires).toLocaleDateString() }) }));
    }
    kids.push(el('p', { className: 'meta', textContent: tr('bambulab.ui.cloud.hint') }));
    if (c.logged_in) {
      kids.push(this.confirmLogout
        ? el('p', { className: 'row' }, el('span', { textContent: tr('bambulab.ui.cloud.logout_confirm') }),
          button(tr('bambulab.ui.cloud.logout_yes'), () => this.logout(), 'danger'),
          button(tr('bambulab.ui.remove_no'), () => { this.confirmLogout = false; this.render(); }))
        : el('p', {}, button(tr('bambulab.ui.cloud.logout'), () => { this.confirmLogout = true; this.render(); })));
    }
    return el('section', {}, ...kids);
  }

  async logout() {
    this.confirmLogout = false;
    this.message = null;
    try {
      await call('cloud_logout');
      this.message = { kind: 'ok', text: tr('bambulab.ui.cloud.logged_out') };
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    await this.refresh(true);
  }

  /** The connection mode of a printer: a select with the modes it can use. */
  modeCell(p) {
    const cloudOk = this.data.cloud && this.data.cloud.logged_in;
    const modes = [];
    if (p.has_local) modes.push('local');
    if (cloudOk || p.mode === 'cloud') modes.push('cloud');
    if (p.has_local && cloudOk) modes.push('auto');
    if (!modes.includes(p.mode)) modes.push(p.mode);
    const select = el('select', { title: tr('bambulab.ui.col.mode') });
    for (const m of modes) {
      const o = el('option', { value: m, textContent: tr(MODES[m]) });
      o.selected = m === p.mode;
      select.append(o);
    }
    select.disabled = modes.length < 2;
    select.addEventListener('change', () => this.setMode(p, select.value));
    const kids = [select];
    if (p.transport) kids.push(el('span', { className: 'meta', textContent: ` ${tr(VIA[p.transport])}` }));
    return el('td', {}, ...kids);
  }

  async setMode(p, mode) {
    this.message = null;
    try {
      await call('set_mode', { serial: p.serial, mode });
      this.message = { kind: 'ok', text: tr('bambulab.ui.mode_set', { name: p.name, mode: tr(MODES[mode]) }) };
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    await this.refresh(true);
  }

  table(list) {
    if (list.length === 0) return el('p', { className: 'meta', textContent: tr('bambulab.ui.empty') });
    const th = (k) => el('th', { textContent: tr(k) });
    const rows = list.map((p) => el('tr', {},
      el('td', { textContent: p.name }),
      el('td', { textContent: p.model }),
      el('td', { className: 'mono', textContent: p.serial }),
      this.modeCell(p),
      el('td', { textContent: p.host || '–' }),
      el('td', { textContent: tr(p.online ? 'bambulab.ui.online.yes' : 'bambulab.ui.online.no') }),
      el('td', { textContent: stateText(p.state) }),
      el('td', { className: 'mono meta', title: p.fingerprint, textContent: p.fingerprint ? p.fingerprint.slice(0, 11) + '…' : '–' }),
      el('td', { className: 'actions' }, ...this.actionsOf(p))));
    return el('div', { className: 'table-wrap' }, el('table', {},
      el('thead', {}, el('tr', {}, th('bambulab.ui.col.name'), th('bambulab.ui.col.model'), th('bambulab.ui.col.serial'), th('bambulab.ui.col.mode'), th('bambulab.ui.col.host'),
        th('bambulab.ui.col.online'), th('bambulab.ui.col.state'), th('bambulab.ui.col.cert'), el('th'))),
      el('tbody', {}, ...rows)));
  }

  actionsOf(p) {
    if (this.confirmSerial === p.serial) {
      return [el('span', { textContent: tr('bambulab.ui.remove_confirm', { name: p.name }) }),
        button(tr('bambulab.ui.remove_yes'), () => this.remove(p), 'danger'),
        button(tr('bambulab.ui.remove_no'), () => { this.confirmSerial = null; this.render(); })];
    }
    return [button(tr('bambulab.ui.diag'), () => this.openDiag(p)),
      button(tr('bambulab.ui.remove'), () => { this.confirmSerial = p.serial; this.render(); })];
  }

  async remove(p) {
    this.confirmSerial = null;
    this.message = null;
    try {
      await call('remove', { serial: p.serial });
      this.message = { kind: 'ok', text: tr('bambulab.ui.removed', { name: p.name }) };
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    await this.refresh(true);
  }
}

if (!customElements.get('bambu-page')) customElements.define('bambu-page', BambuPage);

const emptyValues = () => ({ access_code: '', serial: '', host: '', name: '' });

/**
 * The "Gerät hinzufügen" dialog: the plugin lists the printers it hears on the
 * network, the user picks one and enters the access code from the printer's
 * display. Serial number, address and name are optional extras. No <form>: the
 * sandbox frame does not allow submitting, so the button and Enter call
 * submit() directly.
 */
class BambuAddPage extends HTMLElement {
  values = emptyValues();
  found = null; // null: searching, else the printers heard
  selected = null; // serial of the chosen printer
  shown = {};
  busy = false;
  message = null;
  result = null; // {fingerprint, warning} of the last success
  detailsOpen = false;
  inputs = {};
  tab = 'lan'; // 'lan' (search on the network) or 'cloud'
  cloud = null; // {logged_in, expired, ...} from cloud_status
  autoFallback = false; // add the printer with the cloud as a fallback
  pane = null;

  async connectedCallback() {
    if (!this.shadowRoot) this.attachShadow({ mode: 'open' });
    await loadTexts();
    this.pane = document.createElement('bambu-cloud-pane');
    this.pane.addEventListener('cloud-changed', () => this.loadCloud());
    this.render();
    await Promise.all([this.loadCloud(), this.search()]);
  }

  async loadCloud() {
    try {
      this.cloud = await call('cloud_status');
    } catch {
      this.cloud = null;
    }
    this.render();
  }

  tabs() {
    const tab = (id, key) => {
      const b = button(tr(key), () => { this.tab = id; this.render(); }, 'tab');
      b.setAttribute('aria-pressed', String(this.tab === id));
      return b;
    };
    return el('div', { className: 'tabs' }, tab('lan', 'bambulab.add.tab.lan'), tab('cloud', 'bambulab.add.tab.cloud'));
  }

  async search() {
    this.found = null;
    this.render();
    try {
      const res = await call('discover');
      this.found = sortedByName(res.printers);
      const open = this.found.filter((p) => !p.added);
      if (open.length === 1 && this.selected === null) this.selected = open[0].serial;
    } catch (e) {
      this.found = [];
      this.message = { kind: 'error', text: errorText(e) };
    }
    this.render();
  }

  field(name, labelKey, props = {}) {
    const id = `f-${name}`;
    const input = el('input', { id, type: 'text', value: this.values[name], autocomplete: 'off', spellcheck: false, ...props });
    input.disabled = this.busy;
    this.inputs[name] = input;
    const err = this.shown[name];
    if (err) input.setAttribute('aria-invalid', 'true');
    const kids = [el('span', { className: 'meta', textContent: tr(labelKey) }), input];
    if (err) kids.push(el('span', { className: 'error', role: 'alert', textContent: err }));
    input.addEventListener('input', () => {
      this.values[name] = input.value;
      // Live: update this field's message without rebuilding (keeps the focus).
      const msg = this.values[name] === '' ? undefined : validate(this.values)[name];
      this.shown[name] = msg;
      if (msg) input.setAttribute('aria-invalid', 'true');
      else input.removeAttribute('aria-invalid');
      let note = input.parentNode.querySelector('.error');
      if (msg) {
        if (!note) { note = el('span', { className: 'error', role: 'alert' }); input.parentNode.append(note); }
        note.textContent = msg;
      } else if (note) note.remove();
    });
    input.addEventListener('keydown', (ev) => {
      if (ev.key === 'Enter') { ev.preventDefault(); this.submit(); }
    });
    return el('label', { className: 'field', htmlFor: id }, ...kids);
  }

  foundList() {
    if (this.found === null) return el('p', { className: 'meta', role: 'status', textContent: tr('bambulab.add.searching') });
    if (this.found.length === 0) return el('p', { className: 'notice', role: 'status', textContent: tr('bambulab.add.none_found') });
    const items = this.found.map((p) => {
      const label = el('span', {}, el('strong', { textContent: p.name }),
        el('span', { className: 'meta', textContent: ` ${p.model ? p.model + ', ' : ''}${p.host}, ${p.serial}` }));
      const action = p.added
        ? el('span', { className: 'meta', textContent: tr('bambulab.add.added_tag') })
        : button(tr(this.selected === p.serial ? 'bambulab.add.selected' : 'bambulab.add.choose'), () => { this.selected = p.serial; this.render(); });
      return el('li', { className: this.selected === p.serial ? 'selected' : '' }, label, action);
    });
    return el('ul', { className: 'found' }, ...items);
  }

  render() {
    const details = el('details', { open: this.detailsOpen },
      el('summary', { textContent: tr('bambulab.add.more') }),
      el('p', { className: 'meta', textContent: tr('bambulab.add.more_hint') }),
      this.field('serial', 'bambulab.add.serial'),
      this.field('host', 'bambulab.add.host', { placeholder: '192.168.1.40' }),
      this.field('name', 'bambulab.add.name', { maxLength: 200, placeholder: tr('bambulab.add.name_placeholder') }));
    details.addEventListener('toggle', () => { this.detailsOpen = details.open; });
    const submit = button(tr(this.busy ? 'bambulab.add.busy' : 'bambulab.add.submit'), () => this.submit(), 'primary');
    submit.disabled = this.busy;
    const rescan = button(tr('bambulab.add.rescan'), () => this.search());
    rescan.disabled = this.busy || this.found === null;
    const resultNodes = [];
    if (this.result) {
      resultNodes.push(el('p', { className: 'meta mono', textContent: tr('bambulab.add.fingerprint', { fp: this.result.fingerprint }) }));
      if (this.result.warning === 'no_data') resultNodes.push(el('p', { className: 'notice', role: 'status', textContent: tr('bambulab.add.warning_no_data') }));
    }
    if (this.tab === 'cloud') {
      this.shadowRoot.replaceChildren(el('style', { textContent: style }), this.tabs(), this.pane);
      return;
    }
    const nodes = [el('style', { textContent: style }), this.tabs(), ...messageNodes(this.message), ...resultNodes,
      el('p', { className: 'meta', textContent: tr('bambulab.add.intro') }),
      this.foundList(), el('p', {}, rescan),
      this.field('access_code', 'bambulab.add.access_code', { placeholder: '12345678' }),
      el('p', { className: 'meta', textContent: tr('bambulab.add.access_hint') }),
      details];
    if (this.cloud && this.cloud.logged_in && !this.cloud.expired) {
      const box = el('input', { type: 'checkbox', id: 'f-auto', checked: this.autoFallback });
      box.disabled = this.busy;
      box.addEventListener('change', () => { this.autoFallback = box.checked; });
      nodes.push(el('label', { className: 'check', htmlFor: 'f-auto' }, box, el('span', { textContent: tr('bambulab.add.auto_fallback') })));
    }
    nodes.push(el('div', { className: 'row' }, submit));
    this.shadowRoot.replaceChildren(...nodes);
  }

  async submit() {
    if (this.busy) return;
    this.message = null;
    this.result = null;
    const v = this.values;
    const manual = v.serial.trim() !== '';
    const pick = !manual && this.found ? this.found.find((p) => p.serial === this.selected && !p.added) : undefined;
    this.shown = validate(v);
    if (!manual && !pick) {
      this.message = { kind: 'error', text: tr('bambulab.add.need_printer') };
      this.render();
      return;
    }
    if (Object.keys(this.shown).length > 0) {
      if (Object.keys(this.shown).some((k) => k !== 'access_code')) this.detailsOpen = true;
      this.message = { kind: 'error', text: tr('bambulab.add.fix') };
      this.render();
      return;
    }
    this.busy = true;
    this.render();
    const mode = this.autoFallback && this.cloud && this.cloud.logged_in ? 'auto' : 'local';
    const payload = manual
      ? { serial: v.serial.trim(), host: v.host.trim(), name: v.name.trim(), access_code: v.access_code, model: '', mode }
      : { serial: pick.serial, host: pick.host, name: v.name.trim() || pick.name, access_code: v.access_code, model: pick.model_code || '', mode };
    try {
      const added = await call('add', payload);
      this.message = { kind: 'ok', text: tr('bambulab.add.success', { name: added.name, host: added.host }) };
      this.result = { fingerprint: added.fingerprint, warning: added.warning };
      this.values = emptyValues();
      this.shown = {};
      this.selected = null;
      if (this.found) this.found = this.found.map((p) => (p.serial === added.serial ? { ...p, added: true } : p));
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    this.busy = false;
    this.render();
  }
}

if (!customElements.get('bambu-add-page')) customElements.define('bambu-add-page', BambuAddPage);


const emptyCloud = () => ({ region: 'world', email: '', password: '', token: '', code: '' });

/**
 * The Bambu cloud inside the "Gerät hinzufügen" dialog: log in (e-mail and
 * password, then the code or 2FA code the cloud asks for, or paste an access
 * token), then pick printers of the account. The password is sent once and
 * cleared at once; the page never sees a token. No <form>: the sandbox frame
 * does not allow submitting, buttons and Enter call the actions directly.
 */
class BambuCloudPane extends HTMLElement {
  values = emptyCloud();
  status = null; // cloud_status
  step = 'login'; // 'login' | 'token' | 'code' | 'tfa'
  session = '';
  sms = false;
  devices = null; // null: not loaded
  busy = false;
  message = null;
  notice = '';
  inputs = {};

  async connectedCallback() {
    // The add page re-inserts this element whenever it renders; a second
    // attachShadow would throw (and the sandbox ends the page on any error).
    if (this.shadowRoot) return;
    this.attachShadow({ mode: 'open' });
    await loadTexts();
    this.render();
    await this.loadStatus();
  }

  async loadStatus() {
    try {
      this.status = await call('cloud_status');
      if (this.status.logged_in && !this.status.expired) await this.loadDevices(false);
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    this.render();
  }

  async loadDevices(refresh) {
    try {
      const res = await call('cloud_devices', { refresh });
      this.devices = sortedByName(res.printers);
    } catch (e) {
      this.devices = [];
      this.message = { kind: 'error', text: errorText(e) };
    }
  }

  changed() {
    this.dispatchEvent(new CustomEvent('cloud-changed', { bubbles: true, composed: true }));
  }

  input(name, labelKey, props = {}) {
    const id = `c-${name}`;
    const input = el('input', { id, type: 'text', value: this.values[name], autocomplete: 'off', spellcheck: false, ...props });
    input.disabled = this.busy;
    this.inputs[name] = input;
    input.addEventListener('input', () => { this.values[name] = input.value; });
    input.addEventListener('keydown', (ev) => {
      if (ev.key === 'Enter') { ev.preventDefault(); this.submit(); }
    });
    return el('label', { className: 'field', htmlFor: id }, el('span', { className: 'meta', textContent: tr(labelKey) }), input);
  }

  regionField() {
    const select = el('select', { id: 'c-region' });
    for (const r of ['world', 'china']) {
      const o = el('option', { value: r, textContent: tr(REGIONS[r]) });
      o.selected = this.values.region === r;
      select.append(o);
    }
    select.disabled = this.busy;
    select.addEventListener('change', () => { this.values.region = select.value; });
    return el('label', { className: 'field', htmlFor: 'c-region' }, el('span', { className: 'meta', textContent: tr('bambulab.add.cloud.region') }), select);
  }

  render() {
    const parts = [el('style', { textContent: style }), ...messageNodes(this.message)];
    if (this.notice) parts.push(el('p', { className: 'notice', role: 'status', textContent: this.notice }));
    const s = this.status;
    if (s === null) {
      parts.push(el('p', { className: 'meta', role: 'status', textContent: tr('bambulab.add.searching') }));
    } else if (s.logged_in && !s.expired) {
      parts.push(...this.deviceList());
    } else {
      if (s.logged_in && s.expired) parts.push(el('p', { className: 'notice', role: 'alert', textContent: tr('bambulab.add.cloud.expired') }));
      parts.push(...this.loginSteps());
    }
    this.shadowRoot.replaceChildren(...parts);
  }

  loginSteps() {
    const go = (key, primary = true) => {
      const b = button(tr(this.busy ? 'bambulab.add.cloud.busy' : key), () => this.submit(), primary ? 'primary' : '');
      b.disabled = this.busy;
      return b;
    };
    const link = (key, fn) => {
      const b = button(tr(key), fn);
      b.disabled = this.busy;
      return b;
    };
    if (this.step === 'code' || this.step === 'tfa') {
      const tfa = this.step === 'tfa';
      return [
        el('p', { className: 'meta', textContent: tr(tfa ? 'bambulab.add.cloud.tfa_intro' : this.sms ? 'bambulab.add.cloud.code_intro_sms' : 'bambulab.add.cloud.code_intro') }),
        this.input('code', tfa ? 'bambulab.add.cloud.tfa_code' : 'bambulab.add.cloud.code', { inputMode: 'numeric', placeholder: '123456', maxLength: 12 }),
        el('div', { className: 'row' }, go('bambulab.add.cloud.confirm'),
          link('bambulab.add.cloud.resend', () => this.resend()),
          link('bambulab.add.cloud.cancel', () => this.reset()))];
    }
    if (this.step === 'token') {
      return [
        el('p', { className: 'meta', textContent: tr('bambulab.add.cloud.token_intro') }),
        this.regionField(),
        this.input('token', 'bambulab.add.cloud.token', { type: 'password', autocomplete: 'off' }),
        el('div', { className: 'row' }, go('bambulab.add.cloud.token_submit'),
          link('bambulab.add.cloud.back', () => { this.step = 'login'; this.message = null; this.render(); }))];
    }
    return [
      el('p', { className: 'meta', textContent: tr('bambulab.add.cloud.intro') }),
      this.regionField(),
      this.input('email', 'bambulab.add.cloud.email', { type: 'text', autocomplete: 'username', placeholder: 'name@example.com' }),
      this.input('password', 'bambulab.add.cloud.password', { type: 'password', autocomplete: 'current-password' }),
      el('p', { className: 'meta', textContent: tr('bambulab.add.cloud.password_hint') }),
      el('div', { className: 'row' }, go('bambulab.add.cloud.login'),
        link('bambulab.add.cloud.use_token', () => { this.step = 'token'; this.message = null; this.render(); })),
      el('p', { className: 'meta', textContent: tr('bambulab.add.cloud.privacy') })];
  }

  deviceList() {
    const s = this.status;
    const who = s.account || tr('bambulab.ui.cloud.token_login');
    const kids = [el('p', { textContent: tr('bambulab.ui.cloud.on', { who, region: tr(REGIONS[s.region] || REGIONS.world) }) }),
      el('p', { className: 'meta', textContent: tr('bambulab.add.cloud.lan_only') })];
    if (this.devices === null) {
      kids.push(el('p', { className: 'meta', role: 'status', textContent: tr('bambulab.add.searching') }));
    } else if (this.devices.length === 0) {
      kids.push(el('p', { className: 'notice', role: 'status', textContent: tr('bambulab.add.cloud.none') }));
    } else {
      const items = this.devices.map((p) => {
        const label = el('span', {}, el('strong', { textContent: p.name || p.serial }),
          el('span', { className: 'meta', textContent: ` ${p.model ? p.model + ', ' : ''}${p.serial}, ${tr(p.online ? 'bambulab.add.cloud.online' : 'bambulab.add.cloud.offline')}` }));
        const action = p.added
          ? el('span', { className: 'meta', textContent: tr('bambulab.add.added_tag') })
          : button(tr('bambulab.add.cloud.add'), () => this.addPrinter(p));
        if (action.tagName === 'BUTTON') action.disabled = this.busy;
        return el('li', {}, label, action);
      });
      kids.push(el('ul', { className: 'found' }, ...items));
    }
    const refresh = button(tr('bambulab.ui.refresh'), () => this.refreshDevices());
    refresh.disabled = this.busy;
    kids.push(el('p', {}, refresh));
    return kids;
  }

  reset() {
    this.step = 'login';
    this.session = '';
    this.values.code = '';
    this.values.password = '';
    this.message = null;
    this.render();
  }

  async refreshDevices() {
    this.busy = true;
    this.message = null;
    this.render();
    await this.loadDevices(true);
    this.busy = false;
    this.render();
  }

  async addPrinter(p) {
    this.busy = true;
    this.message = null;
    this.notice = '';
    this.render();
    try {
      const added = await call('add_cloud', { serial: p.serial });
      this.message = { kind: 'ok', text: tr('bambulab.add.cloud.added', { name: added.name }) };
      this.devices = this.devices.map((d) => (d.serial === p.serial ? { ...d, added: true } : d));
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    this.busy = false;
    this.render();
  }

  async resend() {
    if (this.busy) return;
    this.busy = true;
    this.message = null;
    this.render();
    try {
      const res = await call('cloud_resend', { session: this.session });
      this.step = 'code';
      this.sms = !!res.sms;
      this.notice = tr('bambulab.add.cloud.resent');
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    this.busy = false;
    this.render();
  }

  /** The reply of a login step: done, or the next step. */
  handle(res) {
    this.values.password = '';
    this.values.token = '';
    this.values.code = '';
    if (res.status === 'ok') {
      this.status = res;
      this.step = 'login';
      this.session = '';
      this.notice = '';
      this.devices = null;
      this.changed();
      return true;
    }
    this.session = res.session;
    this.sms = !!res.sms;
    this.step = res.status === 'tfa_required' ? 'tfa' : 'code';
    this.notice = res.fallback ? tr('bambulab.add.cloud.tfa_fallback') : '';
    return false;
  }

  async submit() {
    if (this.busy) return;
    this.message = null;
    this.notice = '';
    const v = this.values;
    let name;
    let payload;
    if (this.step === 'code' || this.step === 'tfa') {
      if (!/^[0-9A-Za-z]{4,12}$/.test(v.code.trim())) {
        this.message = { kind: 'error', text: tr('bambulab.val.code') };
        this.render();
        return;
      }
      name = 'cloud_verify';
      payload = { session: this.session, code: v.code.trim() };
    } else if (this.step === 'token') {
      if (!/^[A-Za-z0-9._~+\/=-]{20,4096}$/.test(v.token.trim().replace(/^Bearer /, ''))) {
        this.message = { kind: 'error', text: tr('bambulab.val.token') };
        this.render();
        return;
      }
      name = 'cloud_token';
      payload = { region: v.region, token: v.token.trim() };
    } else {
      const email = v.email.trim();
      if (email.length < 3 || /\s/.test(email) || (!email.includes('@') && v.region !== 'china')) {
        this.message = { kind: 'error', text: tr('bambulab.val.email') };
        this.render();
        return;
      }
      name = 'cloud_login';
      payload = { region: v.region, email, password: v.password };
    }
    this.busy = true;
    this.render();
    let done = false;
    try {
      const res = await call(name, payload);
      done = this.handle(res);
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
      if (['session_expired'].includes(errorCode(e))) this.step = 'login';
    }
    if (done) await this.loadDevices(false);
    this.busy = false;
    this.render();
  }
}

if (!customElements.get('bambu-cloud-pane')) customElements.define('bambu-cloud-pane', BambuCloudPane);
