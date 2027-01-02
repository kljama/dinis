// Token, notices, event stream and theme
'use strict';

const { open, ui, isOpen, disabled } = require('./harness');

ui('401: the token dialog opens one time and keeps the text; the token goes in the header', async () => {
  const t = await open();
  let locked = true;
  t.rule = (url, o) => locked && url !== '/health' ? { status: 401 } : null;
  await t.start();
  const opened = isOpen(t, 'modalAuth');
  t.id('inputApiToken').value = 'half';
  await t.advance(4500);
  const kept = t.id('inputApiToken').value;
  locked = false; t.sent.length = 0;
  t.set('inputApiToken', ' secret '); t.submit('formAuth'); await t.advance(200);
  const api = t.sent.filter(r => r.url.startsWith('/api/'));
  const all = api.length > 3 && api.every(r => r.auth === 'Bearer secret') && !api.some(r => r.url.includes('secret'));
  return [opened && kept === 'half' && all && t.streams.at(-1).url === '/api/stream?ticket=tk' && !t.w.location.href.includes('secret'), `${opened} ${kept} ${all} ${t.streams.at(-1).url}`];
});

ui('notice: the text, Try now, and it goes away', async () => {
  const t = await open(); await t.start();
  const hidden = t.id('loadErrorBanner').style.display;
  let fail = true;
  const worst = '/api/outliers?limit=50';
  t.rule = url => url === worst && fail ? { status: 500 } : null;
  await t.advance(4500);
  const text = t.id('loadErrorDesc').textContent, shown = t.id('loadErrorBanner').style.display;
  fail = false; t.sent.length = 0; t.click('btnRetry'); await t.advance(100);
  const now = t.sent.some(r => r.url === worst);
  return [hidden === 'none' && shown === 'flex' && /^Not up to date since .+\. Not loaded: outliers \(fault\)\. The page tries again\.$/.test(text) && now && t.id('loadErrorBanner').style.display === 'none', `${hidden} ${shown} "${text}" at once ${now} then ${t.id('loadErrorBanner').style.display}`];
});

ui('event stream: a line shows only while it is not connected', async () => {
  const t = await open(); await t.start();
  const a = t.id('liveStatusBadge').hidden; t.streams[0].onerror(); const b = t.id('liveStatusBadge').hidden, text = t.id('liveStatusText').textContent; t.streams[0].onopen();
  return [a && !b && /connects again/.test(text) && t.id('liveStatusBadge').hidden, `${a} ${b} ${text}`];
});

ui('theme: select, keep, and the system', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  const root = t.doc.documentElement, pressed = () => Array.from(t.doc.querySelectorAll('[data-theme-set][aria-pressed=true]')).map(b => b.dataset.themeSet).join();
  const got = [`${root.dataset.theme} ${pressed()}`];
  for (const m of ['dark', 'light', 'auto']) { t.click(`[data-theme-set=${m}]`); got.push(`${root.dataset.theme} ${pressed()} ${t.w.localStorage.getItem('dinis_theme')}`); }
  const clean = disabled(t) === false;
  t.settings.timeoutMs = 2222; await t.advance(4500); // a theme button is not a change of the settings
  return [got.join() === 'undefined auto,dark dark dark,light light light,undefined auto null' && clean && t.id('inputTimeout').value === '2222', got.join() + ' ' + t.id('inputTimeout').value];
});

ui('theme: the kept selection applies at the start; a wrong value is Auto', async () => {
  const a = await open({ before: w => w.localStorage.setItem('dinis_theme', 'dark') }); await a.start();
  const b = await open({ before: w => w.localStorage.setItem('dinis_theme', '"><x') }); await b.start();
  return [a.doc.documentElement.dataset.theme === 'dark' && b.doc.documentElement.dataset.theme === undefined, `${a.doc.documentElement.dataset.theme} ${b.doc.documentElement.dataset.theme}`];
});

ui('no error in 4.5 s, and the figures are there', async () => {
  const t = await open(); await t.start(); await t.advance(4500);
  const got = ['kpiUp', 'kpiHealthRate', 'countAll'].map(i => t.id(i).textContent).join(' | ');
  return [t.errors.length === 0 && got === '120 | 100.0% up | 120', `errors: ${t.errors.join('; ') || 'none'}, ${got}`];
});
