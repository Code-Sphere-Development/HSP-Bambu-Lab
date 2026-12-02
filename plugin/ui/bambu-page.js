// @ts-nocheck -- plain browser JS served as-is by the core
// bambu-page: the Bambu Lab printers of this system (list, remove) and, inside
// the "Gerät hinzufügen" dialog, the search for printers on the network and the
// access code field (bambu-add-page). DOM is built with createElement/textContent only.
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
  data = null; // {printers}
  message = null; // {kind: 'error' | 'ok', text}
  confirmSerial = null; // serial waiting for the removal confirmation

  async connectedCallback() {
    this.attachShadow({ mode: 'open' });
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
    this.render();
  }

  render() {
    const parts = [el('style', { textContent: style }), ...messageNodes(this.message)];
    if (this.data) parts.push(this.table(sortedByName(this.data.printers)));
    parts.push(el('p', {}, button(tr('bambulab.ui.refresh'), () => this.refresh())));
    this.shadowRoot.replaceChildren(...parts);
  }

  table(list) {
    if (list.length === 0) return el('p', { className: 'meta', textContent: tr('bambulab.ui.empty') });
    const th = (k) => el('th', { textContent: tr(k) });
    const rows = list.map((p) => el('tr', {},
      el('td', { textContent: p.name }),
      el('td', { textContent: p.model }),
      el('td', { className: 'mono', textContent: p.serial }),
      el('td', { textContent: p.host }),
      el('td', { textContent: tr(p.online ? 'bambulab.ui.online.yes' : 'bambulab.ui.online.no') }),
      el('td', { textContent: stateText(p.state) }),
      el('td', { className: 'mono meta', title: p.fingerprint, textContent: p.fingerprint.slice(0, 11) + '…' }),
      el('td', { className: 'actions' }, ...this.actionsOf(p))));
    return el('div', { className: 'table-wrap' }, el('table', {},
      el('thead', {}, el('tr', {}, th('bambulab.ui.col.name'), th('bambulab.ui.col.model'), th('bambulab.ui.col.serial'), th('bambulab.ui.col.host'),
        th('bambulab.ui.col.online'), th('bambulab.ui.col.state'), th('bambulab.ui.col.cert'), el('th'))),
      el('tbody', {}, ...rows)));
  }

  actionsOf(p) {
    if (this.confirmSerial === p.serial) {
      return [el('span', { textContent: tr('bambulab.ui.remove_confirm', { name: p.name }) }),
        button(tr('bambulab.ui.remove_yes'), () => this.remove(p), 'danger'),
        button(tr('bambulab.ui.remove_no'), () => { this.confirmSerial = null; this.render(); })];
    }
    return [button(tr('bambulab.ui.remove'), () => { this.confirmSerial = p.serial; this.render(); })];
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

  async connectedCallback() {
    this.attachShadow({ mode: 'open' });
    await loadTexts();
    this.render();
    await this.search();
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
    this.shadowRoot.replaceChildren(el('style', { textContent: style }), ...messageNodes(this.message), ...resultNodes,
      el('p', { className: 'meta', textContent: tr('bambulab.add.intro') }),
      this.foundList(), el('p', {}, rescan),
      this.field('access_code', 'bambulab.add.access_code', { placeholder: '12345678' }),
      el('p', { className: 'meta', textContent: tr('bambulab.add.access_hint') }),
      details, el('div', { className: 'row' }, submit));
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
    const payload = manual
      ? { serial: v.serial.trim(), host: v.host.trim(), name: v.name.trim(), access_code: v.access_code, model: '' }
      : { serial: pick.serial, host: pick.host, name: v.name.trim() || pick.name, access_code: v.access_code, model: pick.model_code || '' };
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
