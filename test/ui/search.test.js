// The search for subnets and hosts
'use strict';

const { open, ui, EVIL, isOpen, active, visible, asks } = require('./harness');

const press = (t, el, key, extra = {}) => {
  const event = new t.w.KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...extra });
  el.dispatchEvent(event);
  return event.defaultPrevented;
};
const searches = t => t.sent.map(r => r.url).filter(u => /[?&]search=[^&]/.test(u));
const options = t => Array.from(t.doc.querySelectorAll('#searchList [role=option]'));
const texts = t => options(t).map(o => o.textContent.replace(/\s+/g, ' ').trim());
const selected = t => options(t).findIndex(o => o.getAttribute('aria-selected') === 'true');
const status = t => t.id('searchStatus').textContent;

// A page with the search open and the results of "a"
async function results(opt) {
  const t = await open(opt); await t.start();
  t.id('btnSearch').focus(); t.click('btnSearch');
  t.type('searchInput', 'a'); await t.advance(300);
  return t;
}

ui('search: the button opens it, Escape closes it, the focus returns, and no text sends nothing', async () => {
  const t = await open(); await t.start(); t.sent.length = 0;
  t.id('btnSearch').focus(); t.click('btnSearch');
  const opened = isOpen(t, 'searchModal'), inside = active(t), inert = t.q('main').hasAttribute('inert') && t.q('header').hasAttribute('inert');
  await t.advance(500);
  const sent = searches(t).length, hint = status(t);
  press(t, t.doc.activeElement, 'Escape');
  return [opened && inside === 'searchInput' && inert && sent === 0 && hint === 'Type a name, a range or an IP address.' && !isOpen(t, 'searchModal') && active(t) === 'btnSearch' && !t.q('main').hasAttribute('inert'), `${opened} ${inside} ${inert} ${sent} ${hint} ${active(t)}`];
});

ui('search: "/" opens it from the page but not from a field; Ctrl+K and Cmd+K also from a field', async () => {
  const t = await open(); await t.start();
  const got = [];
  const state = prevented => `${prevented} ${isOpen(t, 'searchModal')}`;
  const close = () => { if (isOpen(t, 'searchModal')) press(t, t.doc.activeElement, 'Escape'); };
  got.push(state(press(t, t.doc.body, '/'))); close();
  await t.go('hosts');
  t.id('hostSearchInput').focus(); got.push(state(press(t, t.id('hostSearchInput'), '/'))); close();
  got.push(state(press(t, t.doc.body, '/', { ctrlKey: true }))); close();
  got.push(state(press(t, t.id('hostSearchInput'), 'k', { ctrlKey: true }))); close();
  got.push(state(press(t, t.id('hostSearchInput'), 'K', { metaKey: true }))); close();
  got.push(state(press(t, t.doc.body, 'k'))); close();
  got.push(state(press(t, t.doc.body, 'k', { ctrlKey: true, altKey: true }))); close();
  const want = ['true true', 'false false', 'false false', 'true true', 'true true', 'false false', 'false false'];
  return [got.join() === want.join(), got.join()];
});

ui('search: it does not open over a different dialog; with it open, Ctrl+K keeps the text and "/" is text', async () => {
  const t = await open(); await t.start(); await t.go('subnets');
  t.click('btnOpenExclusions');
  const over = `${press(t, t.doc.body, 'k', { ctrlKey: true })} ${press(t, t.doc.body, '/')} ${isOpen(t, 'searchModal')}`;
  press(t, t.doc.activeElement, 'Escape');
  press(t, t.doc.body, '/'); t.type('searchInput', 'abc');
  const again = `${press(t, t.id('searchInput'), 'k', { ctrlKey: true })} ${press(t, t.id('searchInput'), '/')} ${t.id('searchInput').value}`;
  press(t, t.doc.activeElement, 'Escape'); t.click('btnSearch');
  return [over === 'false false false' && again === 'true false abc' && t.id('searchInput').value === '', `${over} / ${again} / "${t.id('searchInput').value}"`];
});

ui('search: after a pause it asks for subnets and hosts, with the text as a value of the query', async () => {
  const t = await open(); await t.start(); t.click('btnSearch');
  t.type('searchInput', ' a'); await t.advance(50); t.type('searchInput', ' a&limit=0 #/ ');
  await t.advance(100); const early = searches(t).length;
  await t.advance(200);
  const q = 'search=a%26limit%3D0+%23%2F';
  const got = searches(t).join(' ');
  return [early === 0 && got === `/api/subnets?${q}&limit=5 /api/hosts?${q}&page=1&limit=8&sort=status&lightweight=true`, `${early} ${got}`];
});

ui('search: spaces around the text and capital letters are permitted', async () => {
  const t = await open(); await t.start(); t.click('btnSearch'); t.sent.length = 0;
  // A pasted text can have a tab or a space that does not break a line
  t.type('searchInput', ' \t\u00a0Core-SW.Example \u00a0 '); await t.advance(300);
  const got = searches(t).join(' ');
  // DINIS compares upper-case and lower-case letters as equal (a Go test shows this)
  const want = '/api/subnets?search=Core-SW.Example&limit=5 /api/hosts?search=Core-SW.Example&page=1&limit=8&sort=status&lightweight=true';
  return [got === want && options(t).length === 9, `${got} ${options(t).length}`];
});

ui('search: the results show subnets, then hosts, with the number of each', async () => {
  const t = await results();
  const headings = Array.from(t.doc.querySelectorAll('#searchList h3'), h => h.textContent);
  const got = texts(t);
  return [headings.join() === 'Subnets,Hosts: 8 of 120' && got.length === 9 && got[0] === 'lab 10.0.0.0/24 3 down' && got[1] === 'alias-10.0.0.1 10.0.0.1 Up' && status(t) === 'Subnets: 1. Hosts: 120.' && t.id('searchInput').getAttribute('aria-expanded') === 'true', `${headings.join()} | ${got.slice(0, 2).join()} | ${got.length} | ${status(t)}`];
});

ui('search: the arrow keys select a result, and the field keeps the focus', async () => {
  const t = await results();
  const input = t.id('searchInput');
  const got = [selected(t)];
  for (const key of ['ArrowDown', 'ArrowDown', 'ArrowUp', 'ArrowUp', 'ArrowUp', 'ArrowDown']) {
    press(t, input, key);
    got.push(selected(t));
    if (input.getAttribute('aria-activedescendant') !== options(t)[selected(t)].id) got.push('wrong descendant');
  }
  return [got.join() === '0,1,2,1,0,8,0' && active(t) === 'searchInput', `${got.join()} ${active(t)}`];
});

ui('search: Enter opens the selected host, and a close returns the focus to the button', async () => {
  const t = await results();
  press(t, t.id('searchInput'), 'ArrowDown'); press(t, t.id('searchInput'), 'Enter'); await t.advance(150);
  const got = `${isOpen(t, 'searchModal')} ${isOpen(t, 'hostDetailModal')} ${t.id('detailHostIP').textContent}`;
  press(t, t.doc.activeElement, 'Escape');
  return [got === 'false true 10.0.0.1' && active(t) === 'btnSearch', `${got} ${active(t)}`];
});

ui('search: Enter on a subnet shows only its hosts, without the filter and the search from before', async () => {
  const t = await open(); await t.start(); await t.go('hosts');
  t.click('[data-filter=down]'); t.set('hostSearchInput', 'x'); await t.advance(300);
  await t.go('settings');
  t.click('btnSearch'); t.type('searchInput', 'lab'); await t.advance(300);
  t.sent.length = 0;
  press(t, t.id('searchInput'), 'Enter'); await t.advance(300);
  const urls = [...new Set(t.sent.map(r => r.url).filter(u => u.startsWith('/api/hosts?')))].join();
  const pressed = t.q('.filter-chips [aria-pressed=true]').dataset.filter;
  return [!isOpen(t, 'searchModal') && visible(t) === 'hosts' && t.w.location.hash === '#/explore/subnet/10.0.0.0%2F24' && urls === '/api/hosts?page=1&limit=50&status=all&search=&sort=status&lightweight=true&subnet=10.0.0.0%2F24'
    && t.id('hostSearchInput').value === '' && pressed === 'all' && active(t) === 'main', `${visible(t)} ${t.w.location.hash} ${urls} "${t.id('hostSearchInput').value}" ${pressed} ${active(t)}`];
});

ui('search: the subnet that already shows loads again without the filter', async () => {
  const t = await open({ hash: '#/explore/subnet/10.0.0.0%2F24' }); await t.start();
  t.click('[data-filter=down]'); await t.advance(100);
  t.click('btnSearch'); t.type('searchInput', 'lab'); await t.advance(300);
  t.sent.length = 0; options(t)[0].click(); await t.advance(100);
  const urls = t.sent.map(r => r.url).filter(u => u.startsWith('/api/hosts?')).join();
  return [urls === '/api/hosts?page=1&limit=50&status=all&search=&sort=status&lightweight=true&subnet=10.0.0.0%2F24' && !isOpen(t, 'searchModal'), urls];
});

ui('search: a click opens a result', async () => {
  const t = await results();
  options(t)[3].click(); await t.advance(150);
  return [!isOpen(t, 'searchModal') && t.id('detailHostIP').textContent === '10.0.0.3', t.id('detailHostIP').textContent];
});

ui('search: an old answer does not replace the results of the newer text', async () => {
  const t = await open(); await t.start(); t.click('btnSearch');
  // The first search answers after 1 s, the second one after 20 s
  t.rule = url => /search=old/.test(url) ? { wait: 1000 } : /search=new/.test(url) ? { wait: 20000 } : null;
  t.type('searchInput', 'old'); await t.advance(300); t.type('searchInput', 'new'); await t.advance(1500);
  const got = `${options(t).length} ${status(t)}`;
  await t.advance(20000);
  return [got === '0 Wait for the results.' && options(t).length === 9, `${got} then ${options(t).length}`];
});

ui('search: Enter directly after a change of the text does not open a result of the old text', async () => {
  const t = await results();
  t.type('searchInput', 'ab'); press(t, t.id('searchInput'), 'Enter'); await t.advance(100);
  return [isOpen(t, 'searchModal') && !isOpen(t, 'hostDetailModal') && options(t).length === 0, `${isOpen(t, 'searchModal')} ${options(t).length}`];
});

ui('search: an answer that comes after a close does not show', async () => {
  const t = await open(); await t.start(); t.click('btnSearch');
  t.rule = url => /search=/.test(url) ? { wait: 1000 } : null;
  t.type('searchInput', 'a'); await t.advance(300); press(t, t.doc.activeElement, 'Escape'); await t.advance(1500);
  return [options(t).length === 0, `${options(t).length}`];
});

ui('search: no result, one failed request, and two failed requests have different texts', async () => {
  const t = await open(); await t.start(); t.click('btnSearch');
  const got = [];
  const search = async (text, rule) => { t.rule = rule; t.type('searchInput', text); await t.advance(300); got.push(`${options(t).length} ${status(t)}`); };
  t.total = 0; t.noSubnets = true;
  await search('a');
  await search('b', url => url.startsWith('/api/subnets?') ? { status: 429 } : null);
  t.total = 3; t.noSubnets = false;
  await search('c', url => url.startsWith('/api/hosts?') ? { status: 500 } : null);
  await search('d', url => /search=d/.test(url) ? { status: 500 } : null);
  const want = ['0 DINIS found no subnet and no host.', '0 Not loaded: subnets (fault). Hosts: 0.', '1 Not loaded: hosts (fault). Subnets: 1.', '0 Not loaded: subnets (fault), hosts (fault).'];
  return [got.join('|') === want.join('|'), got.join('|')];
});

ui('search: its requests have the API token', async () => {
  const t = await results({ before: w => w.localStorage.setItem('dinis_api_token', 'secret') });
  const auth = t.sent.filter(r => /search=a/.test(r.url)).map(r => r.auth);
  return [auth.join() === 'Bearer secret,Bearer secret', auth.join()];
});

ui('search: its text is not a change that you did not save', async () => {
  const t = await open(); await t.start(); await t.go('hosts'); await t.go('subnets');
  let asked = 0; t.w.confirm = () => { asked++; return false; };
  t.click('btnSearch'); t.type('searchInput', 'abc');
  const leave = asks(t);
  t.w.history.back(); await t.advance(150);
  return [!leave && asked === 0 && !isOpen(t, 'searchModal') && visible(t) === 'hosts', `${leave} ${asked} ${isOpen(t, 'searchModal')} ${visible(t)}`];
});

ui('search: data with HTML makes no element, in the results and in the subnet filter', async () => {
  const t = await open(); t.evil = true; await t.start();
  t.click('btnSearch'); t.type('searchInput', 'a'); await t.advance(300);
  const bad = () => t.doc.querySelectorAll('img, script, iframe, [onerror], [onload]').length;
  const first = bad(), seen = texts(t)[0].includes('<img src=x') && texts(t)[1].includes('<img src=x');
  press(t, t.id('searchInput'), 'Enter'); await t.advance(200);
  const line = t.id('subnetFilter').textContent.includes('<img src=x');
  t.rule = url => /search=/.test(url) ? { status: 500, error: EVIL } : null;
  t.click('btnSearch'); t.type('searchInput', 'b'); await t.advance(300);
  return [first === 0 && bad() === 0 && !t.w.__xss && seen && line && status(t).includes('<img'), `${first} ${bad()} ${seen} ${line} ${status(t).slice(0, 40)}`];
});
