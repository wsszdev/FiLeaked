import { messages } from './i18n.js';

const $ = (sel) => document.querySelector(sel);
const build = document.querySelector('meta[name=build]')?.content || '';
const buildQuery = build && !build.startsWith('__') ? `?v=${encodeURIComponent(build)}` : '';

// ---------- i18n ----------
let lang = localStorage.getItem('fileaked.lang') || (navigator.language || 'en').slice(0, 2);
if (!messages[lang]) lang = 'en';

function t(key, vars = {}) {
  const s = messages[lang][key] ?? messages.en[key] ?? key;
  return s.replace(/\{(\w+)\}/g, (_, k) => (k in vars ? vars[k] : `{${k}}`));
}

function applyLang() {
  document.documentElement.lang = lang;
  $('#lang').value = lang;
  for (const el of document.querySelectorAll('[data-i18n]')) el.textContent = t(el.dataset.i18n);
  for (const el of document.querySelectorAll('[data-i18n-html]')) el.innerHTML = t(el.dataset.i18nHtml); // static, trusted strings
  for (const el of document.querySelectorAll('[data-i18n-placeholder]')) el.placeholder = t(el.dataset.i18nPlaceholder);
  for (const el of document.querySelectorAll('[data-i18n-aria]')) el.setAttribute('aria-label', t(el.dataset.i18nAria));
  $('#key-show').textContent = t($('#key').type === 'password' ? 'key.show' : 'key.hide');
  if (!dist.file) $('#dist-drop-title').textContent = t('drop.pick');
  if (!scan.file) $('#scan-drop-title').textContent = t('scan.pick');
  if (keyState.id) setKeyStatus(t('key.ok', { id: keyState.id }), 'ok');
  renderHistory();
  if (lastScan) renderScan(lastScan);
  if (lastDist) {
    renderDist(lastDist);
    setStatus($('#dist-status'), t(lastDist.files.length === 1 ? 'dist.done.one' : 'dist.done.other', { n: lastDist.files.length }));
  }
}

function errorText(e) {
  const code = e.code || 'internal';
  const k = `err.${code}`;
  return messages[lang][k] ? t(k, { detail: e.message }) : e.message;
}

// ---------- engine (Go/WASM in a worker) ----------
class Engine {
  constructor() {
    this.pending = new Map();
    this.n = 0;
    this.worker = new Worker(`worker.js${buildQuery}`);
    this.ready = new Promise((resolve, reject) => {
      this.worker.onmessage = (ev) => {
        const m = ev.data;
        if (m.type === 'ready') resolve();
        else if (m.type === 'fatal') {
          const err = Object.assign(new Error(m.error), { code: 'engine' });
          reject(err);
          for (const p of this.pending.values()) p.reject(err);
          this.pending.clear();
        } else if (m.type === 'result') {
          const p = this.pending.get(m.id);
          this.pending.delete(m.id);
          if (!p) return;
          if (m.result.ok) p.resolve(m.result);
          else p.reject(Object.assign(new Error(m.result.error), { code: m.result.code }));
        }
      };
      this.worker.onerror = (ev) => reject(Object.assign(new Error(ev.message || 'worker error'), { code: 'engine' }));
    });
    this.ready.catch(() => {});
  }

  async call(op, args, transfer = []) {
    await this.ready;
    return new Promise((resolve, reject) => {
      const id = ++this.n;
      this.pending.set(id, { resolve, reject });
      this.worker.postMessage({ id, op, args }, transfer);
    });
  }

  async withFile(op, key, file, extra = []) {
    const buf = await file.arrayBuffer();
    return this.call(op, [key, file.name, new Uint8Array(buf), ...extra], [buf]);
  }
}

const engine = new Engine();
engine.ready.catch((e) => {
  const el = $('#fatal');
  el.textContent = t('err.engine', { detail: e.message });
  el.hidden = false;
});

// ---------- helpers ----------
function el(tag, attrs = {}, ...kids) {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k === 'class') node.className = v;
    else if (k.startsWith('on')) node.addEventListener(k.slice(2), v);
    else node.setAttribute(k, v);
  }
  for (const kid of kids.flat()) node.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  return node;
}

function setStatus(node, text, mode = '') {
  node.textContent = text;
  node.className = `status ${mode}`.trim();
}

function download(bytes, name, type = 'application/octet-stream') {
  const url = URL.createObjectURL(new Blob([bytes], { type }));
  const a = el('a', { href: url, download: name });
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 60_000);
}

const fmtDate = (iso) => new Date(iso).toLocaleString(lang, { dateStyle: 'medium', timeStyle: 'short' });
const techLabel = (tech) => t(`tech.${tech}`);

function wireDrop(prefix, state) {
  const drop = $(`#${prefix}-drop`);
  const input = $(`#${prefix}-file`);
  const title = $(`#${prefix}-drop-title`);
  const choose = () => {
    state.file = input.files[0] || null;
    drop.classList.toggle('has-file', !!state.file);
    title.textContent = state.file ? state.file.name : t(prefix === 'dist' ? 'drop.pick' : 'scan.pick');
    state.onchange?.();
  };
  input.addEventListener('change', choose);
  for (const ev of ['dragenter', 'dragover']) {
    drop.addEventListener(ev, (e) => { e.preventDefault(); drop.classList.add('over'); });
  }
  for (const ev of ['dragleave', 'drop']) {
    drop.addEventListener(ev, (e) => { e.preventDefault(); drop.classList.remove('over'); });
  }
  drop.addEventListener('drop', (e) => {
    if (e.dataTransfer?.files?.length) {
      input.files = e.dataTransfer.files;
      choose();
    }
  });
}

// ---------- key ----------
const keyInput = $('#key');
const keyState = { id: null, valid: false, raw: '' };

function setKeyStatus(text, mode = '') { setStatus($('#key-status'), text, mode); }

async function validateKey(raw, { persist = true } = {}) {
  keyState.valid = false;
  keyState.id = null;
  keyState.raw = raw;
  if (!raw.trim()) { setKeyStatus(''); return false; }
  setKeyStatus(t('key.checking'), 'busy');
  try {
    const r = await engine.call('checkKey', [raw]);
    if (keyInput.value.trim() !== raw) return false; // superseded by newer input
    keyState.valid = true;
    keyState.id = r.keyId;
    setKeyStatus(t('key.ok', { id: r.keyId }), 'ok');
    if (persist) localStorage.setItem('fileaked.key', raw);
    return true;
  } catch (e) {
    if (keyInput.value.trim() === raw) setKeyStatus(errorText(e), 'err');
    return false;
  }
}

async function newKey() {
  const r = await engine.call('generateKey', []);
  keyInput.value = r.key;
  await validateKey(r.key);
}

let keyTimer;
keyInput.addEventListener('input', () => {
  clearTimeout(keyTimer);
  keyTimer = setTimeout(() => validateKey(keyInput.value.trim()), 400);
});
$('#key-show').addEventListener('click', () => {
  keyInput.type = keyInput.type === 'password' ? 'text' : 'password';
  $('#key-show').textContent = t(keyInput.type === 'password' ? 'key.show' : 'key.hide');
});
$('#key-copy').addEventListener('click', async () => {
  try {
    await navigator.clipboard.writeText(keyInput.value);
    const b = $('#key-copy');
    b.textContent = t('key.copied');
    setTimeout(() => (b.textContent = t('key.copy')), 1500);
  } catch { keyInput.type = 'text'; keyInput.select(); }
});
$('#key-save').addEventListener('click', () => {
  if (!keyInput.value) return;
  download(`FiLeaked key (keep secret)\n${keyInput.value}\nKey ID: ${keyState.id ?? '?'}\n`, 'fileaked-key.txt', 'text/plain');
});
$('#key-new').addEventListener('click', async () => {
  if (keyInput.value && !confirm(t('key.confirmNew'))) return;
  await newKey();
  $('#key-notice').hidden = false;
});

async function requireKey(statusNode) {
  const raw = keyInput.value.trim();
  if (!keyState.valid || keyState.raw !== raw) await validateKey(raw);
  if (!keyState.valid) {
    setStatus(statusNode, raw ? $('#key-status').textContent : t('err.bad_key'), 'err');
    keyInput.focus();
    return null;
  }
  return raw;
}

// ---------- tabs ----------
const tabs = ['dist', 'scan', 'hist'];
function showTab(name) {
  for (const n of tabs) {
    $(`#tab-${n}`).setAttribute('aria-selected', String(n === name));
    $(`#panel-${n}`).hidden = n !== name;
  }
  if (name === 'hist') renderHistory();
}
for (const n of tabs) $(`#tab-${n}`).addEventListener('click', () => showTab(n));

// ---------- history ----------
const HISTORY_KEY = 'fileaked.history';
const loadHistory = () => { try { return JSON.parse(localStorage.getItem(HISTORY_KEY)) || []; } catch { return []; } };
function addHistory(entry) {
  const h = [entry, ...loadHistory()].slice(0, 500);
  try { localStorage.setItem(HISTORY_KEY, JSON.stringify(h)); } catch { /* storage full or disabled: history is optional */ }
}

function renderHistory() {
  const box = $('#hist-out');
  const h = loadHistory();
  box.replaceChildren();
  if (!h.length) { box.append(el('p', { class: 'empty' }, t('hist.empty'))); return; }
  const rows = h.map((e) => el('tr', {},
    el('td', {}, fmtDate(e.when)),
    el('td', { class: 'r' }, e.file),
    el('td', { class: 'r' }, e.recipients.map((r) => r.recipient).join(', '))));
  box.append(el('table', {},
    el('thead', {}, el('tr', {}, el('th', {}, t('hist.date')), el('th', {}, t('hist.file')), el('th', {}, t('hist.recipients')))),
    el('tbody', {}, rows)));
}

$('#hist-export').addEventListener('click', () => download(JSON.stringify(loadHistory(), null, 2), 'fileaked-history.json', 'application/json'));
$('#hist-clear').addEventListener('click', () => {
  if (!confirm(t('hist.confirmClear'))) return;
  localStorage.removeItem(HISTORY_KEY);
  renderHistory();
});

// ---------- distribute ----------
const dist = { file: null };
let lastDist = null;
wireDrop('dist', dist);

const parseRecipients = (s) => [...new Set(s.split(/[\n,;]+/).map((x) => x.trim()).filter(Boolean))];

function renderDist(r) {
  const box = $('#dist-out');
  box.replaceChildren();
  const list = el('ul', { class: 'results' });
  for (const f of r.files) {
    list.append(el('li', {},
      el('div', { class: 'who' },
        el('strong', {}, f.recipient),
        el('small', {}, f.name),
        f.techniques.map((x) => el('span', { class: 'badge' }, techLabel(x))),
        f.warnings.map((w) => el('div', { class: 'banner warn' }, `${t('warn')}: ${w}`))),
      el('button', { type: 'button', onclick: () => download(f.data, f.name) }, t('dist.download'))));
  }
  box.append(list);
  if (r.zip) {
    box.append(el('button', { type: 'button', class: 'primary zip', onclick: () => download(r.zip, r.zipName, 'application/zip') }, t('dist.zip')));
  }
}

$('#dist-form').addEventListener('submit', async (ev) => {
  ev.preventDefault();
  const status = $('#dist-status');
  const go = $('#dist-go');
  if (!dist.file) return setStatus(status, t('dist.pickFile'), 'err');
  const recipients = parseRecipients($('#recipients').value);
  if (!recipients.length) return setStatus(status, t('dist.needRecipients'), 'err');
  const key = await requireKey(status);
  if (!key) return;

  go.disabled = true;
  lastDist = null;
  $('#dist-out').replaceChildren();
  setStatus(status, t(recipients.length === 1 ? 'dist.working.one' : 'dist.working.other', { n: recipients.length }), 'busy');
  try {
    const r = await engine.withFile('distribute', key, dist.file, [recipients]);
    const stem = dist.file.name.replace(/\.[^.]*$/, '') || 'copies';
    lastDist = { files: r.files, zip: r.zip, zipName: `${stem}__fingerprinted.zip` };
    renderDist(lastDist);
    addHistory({ when: new Date().toISOString(), file: dist.file.name, recipients: r.files.map((f) => ({ recipient: f.recipient, id: f.id })) });
    setStatus(status, t(r.files.length === 1 ? 'dist.done.one' : 'dist.done.other', { n: r.files.length }));
  } catch (e) {
    setStatus(status, errorText(e), 'err');
  } finally {
    go.disabled = false;
  }
});

// ---------- scan ----------
const scan = { file: null };
let lastScan = null;
wireDrop('scan', scan);

function renderScan(r) {
  const box = $('#scan-out');
  box.replaceChildren();
  if (!r.matches.length) {
    box.append(el('div', { class: 'verdict none' },
      el('h3', {}, t('scan.none')),
      el('p', {}, t('scan.noneHelp')),
      r.foreign ? el('div', { class: 'banner warn' }, t('scan.foreign', { n: r.foreign })) : ''));
    return;
  }
  const [m, ...earlier] = r.matches;
  box.append(el('div', { class: 'verdict ok' },
    el('h3', {}, t('scan.found')),
    el('div', { class: 'name' }, m.recipient),
    el('dl', {},
      el('dt', {}, t('scan.issued')), el('dd', {}, fmtDate(m.issuedAt)),
      el('dt', {}, t('scan.copy')), el('dd', {}, m.id),
      el('dt', {}, t('scan.type')), el('dd', {}, t(`kind.${r.kind}`)),
      el('dt', {}, t('scan.layers')), el('dd', {}, m.techniques.map((x) => el('span', { class: 'badge' }, techLabel(x))))),
    earlier.length
      ? el('div', { class: 'chain' }, t('scan.earlier'),
        el('ul', {}, earlier.map((e) => el('li', {}, `${e.recipient} - ${fmtDate(e.issuedAt)} (${e.id})`))))
      : '',
    r.foreign ? el('div', { class: 'banner warn' }, t('scan.foreign', { n: r.foreign })) : ''));
}

async function runScan() {
  const status = $('#scan-status');
  $('#scan-out').replaceChildren();
  lastScan = null;
  if (!scan.file) return setStatus(status, '');
  const key = await requireKey(status);
  if (!key) return;
  setStatus(status, t('scan.working'), 'busy');
  try {
    lastScan = await engine.withFile('scan', key, scan.file);
    renderScan(lastScan);
    setStatus(status, '');
  } catch (e) {
    setStatus(status, errorText(e), 'err');
  }
}
scan.onchange = runScan;

// ---------- boot ----------
$('#lang').addEventListener('change', (e) => {
  lang = e.target.value;
  localStorage.setItem('fileaked.lang', lang);
  applyLang();
});
applyLang();

(async () => {
  let stored = null;
  try { stored = localStorage.getItem('fileaked.key'); } catch { /* storage disabled */ }
  try {
    if (stored) {
      keyInput.value = stored;
      await validateKey(stored, { persist: false });
    } else {
      await newKey();
      $('#key-notice').hidden = false;
    }
  } catch { /* engine failure is reported by the #fatal banner */ }
})();
