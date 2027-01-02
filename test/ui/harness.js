// The dashboard in jsdom. The test controls each answer of fetch, the clock of the page and
// its language.
'use strict';

// The dashboard shows times in the time zone of the computer. A test gets the same result on
// each computer.
process.env.TZ = 'UTC';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { test } = require('node:test');
const { JSDOM } = require('jsdom');

// DASHBOARD_DIR gives a copy of the dashboard, for example to make sure that a test can fail
const DIR = process.env.DASHBOARD_DIR || path.join(__dirname, '../../pkg/server/web_dist');

const SETTINGS = { discoveryIntervalMin: 240, intervalSec: 30, timeoutMs: 1000, failThreshold: 3, recoveryThreshold: 2, concurrency: 1000, confirmProbeSec: 10, downProbeIntervalSec: 0 };
// A name or a note that a user can set
const EVIL = `<img src=x onerror="window.__xss=1">"'><script>window.__xss=1</script>`;

// jsdom does some of its work in a later turn of the event loop of Node.js, for example the
// event "hashchange" and Back
async function flush() {
  for (let i = 0; i < 3; i++) {
    await new Promise(r => setImmediate(r));
    await new Promise(r => setTimeout(r, 0));
  }
}

// Replaces the timers and Date of the page. Time goes on only in advance(), so a test does not
// wait and its result does not change with the load or the date of the computer.
function fakeClock(w) {
  let now = Date.parse('2027-01-02T12:00:00Z');
  let last = 0;
  const timers = new Map();
  const add = (fn, ms, every, args) => {
    timers.set(++last, { fn, at: now + Math.max(every, ms || 0), every, args });
    return last;
  };
  w.setTimeout = (fn, ms, ...args) => add(fn, ms, 0, args);
  w.setInterval = (fn, ms, ...args) => add(fn, ms, Math.max(1, ms || 0), args);
  w.clearTimeout = w.clearInterval = id => { timers.delete(id); };
  w.requestAnimationFrame = fn => add(() => fn(now), 16, 0, []);
  const RealDate = w.Date;
  w.Date = class Date extends RealDate {
    constructor(...args) {
      if (args.length === 0) super(now);
      else super(...args);
    }
    static now() { return now; }
  };
  w.AbortSignal.timeout = ms => {
    const controller = new w.AbortController();
    add(() => controller.abort(), ms, 0, []);
    return controller.signal;
  };
  return async function advance(ms) {
    const end = now + ms;
    for (;;) {
      await flush();
      let next = null;
      for (const [id, timer] of timers) {
        if (timer.at <= end && (!next || timer.at < next[1].at)) next = [id, timer];
      }
      if (!next) break;
      const [id, timer] = next;
      now = Math.max(now, timer.at);
      if (timer.every) timer.at += timer.every;
      else timers.delete(id);
      try { timer.fn(...timer.args); } catch (e) { w.console.error(e.message); }
    }
    now = end;
    await flush();
  };
}

// The dashboard uses the language of the browser for numbers, times and the delimiter of CSV.
// A test gives the page one language, not the language of the computer.
function fixLocale(w, locale) {
  const methods = [[w.Number, 'toLocaleString'], [w.Date, 'toLocaleString'], [w.Date, 'toLocaleDateString'], [w.Date, 'toLocaleTimeString']];
  for (const [type, name] of methods) {
    const real = type.prototype[name];
    type.prototype[name] = function (locales, options) { return real.call(this, locales ?? locale, options); };
  }
}

const opened = []; // closed after each test

// Gives a page that did not start. Call start() after you prepare the answers. opt.locale is
// the language of the browser.
async function open(opt = {}) {
  // jsdom does not run the script elements of the page and loads no file: start() does
  const html = fs.readFileSync(path.join(DIR, 'index.html'), 'utf8');
  const dom = new JSDOM(html, { url: 'http://dinis.test/' + (opt.hash || ''), runScripts: 'outside-only', pretendToBeVisual: true });
  const w = dom.window;
  // Read the script elements, then remove them: the XSS tests count the script elements that
  // the data makes
  const scripts = Array.from(w.document.querySelectorAll('script'), s => ({ name: s.getAttribute('src'), module: s.type === 'module' }));
  w.document.querySelectorAll('script').forEach(script => script.remove());
  opened.push(w);
  const t = { w, doc: w.document, sent: [], settings: { ...SETTINGS }, total: 120, rule: null, errors: [], streams: [], evil: false, excluded: false, history: null };
  fixLocale(w, opt.locale || 'en-US');
  t.advance = fakeClock(w);
  Object.defineProperty(w.document, 'hidden', { get: () => !!w.__hidden });
  const ctx = new Proxy({}, { get: (o, k) => k in o ? o[k] : () => ctx, set: (o, k, v) => { o[k] = v; return true; } });
  w.HTMLCanvasElement.prototype.getContext = () => ctx;
  w.EventSource = class { constructor(url) { this.url = url; this.on = {}; t.streams.push(this); } addEventListener(n, f) { this.on[n] = f; } close() {} };
  w.console.error = (...a) => t.errors.push(a.join(' '));
  w.console.warn = () => {};
  w.addEventListener('error', e => t.errors.push(e.message));
  w.confirm = () => true;
  w.alert = () => {};
  w.URL.createObjectURL = () => 'blob:x';
  w.URL.revokeObjectURL = () => {};
  // A click on a link that downloads a file records the name. Other links work as in jsdom.
  const click = w.HTMLElement.prototype.click;
  w.HTMLAnchorElement.prototype.click = function () { if (this.download) t.download = this.download; else click.call(this); };

  const e = s => t.evil ? EVIL : s;
  const host = ip => ({ ip: e(ip), cidr: e('10.0.0.0/24'), lastSeen: t.lastSeen, status: t.evil ? 'DOWN' : 'UP', latencyMs: 1, alias: e('alias-' + ip), notes: e('notes-' + ip), lastError: e(''), exclusionRule: t.rangeRule || (t.excluded ? ip : ''), latencyHistory: [1, 2, 3], packetLoss: 0, sentPackets: 3, recvPackets: 3, avgLatencyMs: 2, minLatencyMs: 1, maxLatencyMs: 3, downSince: t.evil ? '2027-01-01T10:00:00Z' : undefined });
  const answer = (status, body) => ({ ok: status < 300, status, json: async () => body, blob: async () => new w.Blob(['x']), headers: new Map() });
  const body = (url, o) => {
    const u = new URL(url, 'http://dinis.test');
    const p = u.pathname;
    if (p === '/api/settings') {
      if (o.method === 'PUT') t.settings = { ...t.settings, ...JSON.parse(o.body) };
      return { ...t.settings };
    }
    if (p === '/api/summary') return { totalTargets: t.total, subnetCapacity: 254, upCount: t.total, downCount: 0, pendingCount: 0, avgLatencyMs: 1, packetsPerSec: 1, excludedCount: 0, pacedDelayMs: 1 };
    if (p === '/api/discovery/status') return { isScanning: false };
    if (p === '/api/subnets') return t.noSubnets ? { total: 0, subnets: [] } : { total: 1, subnets: [{ name: e('lab'), range: e('10.0.0.0/24'), up: 1, down: 3 }] };
    if (p === '/api/cidrs') return o.method && o.method !== 'GET' ? { totalHosts: 254 } : t.noCIDRs ? [] : [{ cidr: e('192.0.2.0/24'), description: e('lab'), enabled: true }];
    if (p === '/api/exclusions') return o.method && o.method !== 'GET' ? {} : t.noExclusions ? [] : [{ rule: e('192.0.2.7'), reason: e('why'), enabled: true }];
    if (p === '/api/outliers') return [{ ip: e('10.0.0.9'), alias: e('slow'), subnet: e('10.0.0.0/24'), severity: t.evil ? EVIL : 'CRITICAL', packetLossPct: 5, avgLatencyMs: 2, p95LatencyMs: 3, jitterMs: 1, sampleCount: 25 }];
    if (p === '/api/subnets/matrix') return [
      // With hostile data, the first block is a part of a larger subnet
      { cidr: e('10.0.0.0/24'), parentCidr: t.evil ? EVIL + 'parent' : undefined, parentDescription: t.evil ? EVIL : undefined, offlineCount: 1, onlineCount: 2, healthPct: 66, cells: [{ ip: e('10.0.0.1'), alias: e('a'), status: 'UP', latencyMs: 1 }, { ip: e('10.0.0.2'), status: 'DOWN' }, { ip: e('10.0.0.3'), status: 'UP', latencyMs: 40 }] },
      { cidr: e('192.0.2.9/32'), offlineCount: 0, onlineCount: 1, healthPct: 100, cells: [{ ip: e('192.0.2.9'), alias: e('one'), status: t.evil ? EVIL : 'UP', latencyMs: 1 }] }];
    if (p === '/api/hosts') {
      // As DINIS, a page with "limit" hosts
      const page = Number(u.searchParams.get('page')), limit = Number(u.searchParams.get('limit')), first = (page - 1) * limit + 1, hosts = [];
      for (let i = first; i <= Math.min(t.total, first + limit - 1); i++) hosts.push(host(`10.0.0.${i}`));
      return { page, totalPages: Math.ceil(t.total / limit), total: t.total, hosts };
    }
    if (p === '/api/config/preview') return { valid: true, total: 1, cidrs: { added: ['10.9.0.0/24'] }, exclusions: {}, settings: [] };
    if (p === '/api/hosts/import') return { rows: 1, updated: 1, unchanged: 0 };
    if (p === '/api/stream/ticket') return { ticket: 'tk' };
    if (/history$/.test(p)) return t.history || [];
    if (/\/ping$/.test(p)) return { Success: true, LatencyMs: 2 };
    if (/^\/api\/hosts\//.test(p)) return { ...host(p.split('/')[3]), isExcluded: t.excluded || !!t.rangeRule };
    return {};
  };
  // t.rule gives a delay ({ wait }, in the time of the page) or an error ({ status, error }).
  // As fetch of a browser, a request ends with an error when its signal aborts.
  w.fetch = async (url, o = {}) => {
    const entry = { url, method: o.method || 'GET', body: o.body, auth: o.headers && o.headers.Authorization };
    const n = t.sent.push(entry);
    const rule = t.rule && t.rule(url, o, n);
    const data = rule && rule.status ? null : body(url, o); // a refused request changes nothing
    if (rule && rule.wait) {
      await new Promise((resolve, reject) => {
        w.setTimeout(resolve, rule.wait);
        if (o.signal) o.signal.addEventListener('abort', () => reject(o.signal.reason), { once: true });
      });
    }
    if (rule && rule.status) return answer(rule.status, { error: rule.error || 'fault' });
    return answer(200, data);
  };

  t.id = i => w.document.getElementById(i);
  t.q = s => w.document.querySelector(s);
  // A browser fires "change" on a field with new text when the focus moves from it. jsdom does
  // not do this. t.type types as a user does: the "change" comes later.
  const uncommitted = new Set();
  w.document.addEventListener('change', event => uncommitted.delete(event.target), true);
  const focus = w.HTMLElement.prototype.focus;
  w.HTMLElement.prototype.focus = function (options) {
    const old = w.document.activeElement;
    if (old !== this && uncommitted.delete(old)) old.dispatchEvent(new w.Event('change', { bubbles: true }));
    focus.call(this, options);
  };
  const fire = (el, type) => el.dispatchEvent(new w.Event(type, { bubbles: true, cancelable: true }));
  t.type = (i, v) => { const el = t.id(i); el.focus(); el.value = v; uncommitted.add(el); fire(el, 'input'); };
  t.click = x => (typeof x === 'string' ? (t.id(x) || t.q(x)) : x).click();
  t.set = (i, v) => { const el = t.id(i); el.value = v; fire(el, 'input'); fire(el, 'change'); };
  t.submit = i => fire(t.id(i), 'submit');
  t.file = (i, text) => { Object.defineProperty(t.id(i), 'files', { configurable: true, value: [{ text: async () => text }] }); fire(t.id(i), 'change'); };
  t.key = (el, key) => el.dispatchEvent(new w.KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
  t.go = async page => { w.location.hash = ADDRESS[page]; await t.advance(80); };
  t.start = async () => {
    // jsdom parses the page in a later turn: wait, as a browser does for a module
    if (w.document.readyState === 'loading') await new Promise(r => w.document.addEventListener('DOMContentLoaded', r));
    if (opt.before) opt.before(w, t);
    await runScripts(dom, scripts);
    await t.advance(120);
  };
  return t;
}

const ADDRESS = { overview: '#/status', hosts: '#/explore', subnets: '#/explore/subnets', settings: '#/settings' };

// jsdom does not run modules. Node.js runs them in the window of jsdom, and an import gets
// the file of the dashboard.
async function runScripts(dom, scripts) {
  const context = dom.getInternalVMContext();
  const modules = new Map();
  const load = name => {
    if (!modules.has(name)) modules.set(name, new vm.SourceTextModule(fs.readFileSync(path.join(DIR, name), 'utf8'), { context, identifier: name }));
    return modules.get(name);
  };
  for (const { name, module } of scripts) {
    if (!module) {
      dom.window.eval(fs.readFileSync(path.join(DIR, name), 'utf8'));
      continue;
    }
    const entry = load(name);
    await entry.link(specifier => load(specifier.replace(/^\.\//, '')));
    await entry.evaluate();
  }
}

// One test. "run" gives [passed, text], and the text shows what the page did.
function ui(name, run) {
  test(name, { timeout: 30000 }, async () => {
    try {
      const [ok, text] = await run();
      assert.ok(ok, text);
    } finally {
      opened.splice(0).forEach(w => w.close());
    }
  });
}

// ---------- what a test reads from the page ----------

const visible = t => ['overview', 'hosts', 'subnets', 'settings'].filter(p => !t.id('page-' + p).hidden).join();
const current = t => Array.from(t.doc.querySelectorAll('.nav a[aria-current=page]')).map(a => a.getAttribute('href')).join();
const isOpen = (t, i) => t.id(i).style.display === 'flex';
const active = t => { const a = t.doc.activeElement; return a.id || a.className || a.tagName; };
const disabled = t => t.id('settingsFields').disabled;
const puts = t => t.sent.filter(r => r.method === 'PUT' && r.url === '/api/settings').map(r => JSON.parse(r.body));
const toasts = t => Array.from(t.doc.querySelectorAll('.toast')).map(x => x.textContent.trim()).join(';');
// Does the browser ask before it leaves the dashboard?
const asks = t => { const e = new t.w.Event('beforeunload', { cancelable: true }); t.w.dispatchEvent(e); return e.defaultPrevented; };

// Each dialog with fields: how to open it, one field, and whether a close keeps the text
const DIALOGS = {
  cidr: { modal: 'cidrModal', field: 'inputCIDRDesc', keeps: true, open: async t => { await t.go('subnets'); t.click('btnOpenCIDR'); await t.advance(30); } },
  edit: { modal: 'editCidrModal', field: 'editCIDRDesc', keeps: false, open: async t => { await t.go('subnets'); t.click('btnOpenCIDR'); await t.advance(30); t.q('.btn-edit-cidr').focus(); t.click('.btn-edit-cidr'); } },
  exclusions: { modal: 'exclusionsModal', field: 'inputExclRule', keeps: true, open: async t => { await t.go('subnets'); t.id('btnOpenExclusions').focus(); t.click('btnOpenExclusions'); await t.advance(30); } },
  host: { modal: 'hostDetailModal', field: 'inputHostNotes', keeps: false, open: async t => { await t.go('subnets'); const one = t.q('.matrix-single-host-view'); one.focus(); one.click(); await t.advance(150); } },
  token: { modal: 'modalAuth', field: 'inputApiToken', keeps: false, open: async t => { t.click('btnOpenAuth'); } },
};

module.exports = { open, ui, DIALOGS, EVIL, visible, current, isOpen, active, disabled, puts, toasts, asks };
