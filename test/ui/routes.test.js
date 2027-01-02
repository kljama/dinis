// The frame: three places, their addresses, and the addresses of the previous pages
'use strict';

const { open, ui, visible, current, isOpen, active } = require('./harness');

const views = t => t.id('exploreViews').hidden ? 'none' : Array.from(t.doc.querySelectorAll('#exploreViews a[aria-current=page]')).map(a => a.getAttribute('href')).join();
const where = t => `${t.w.location.hash} ${visible(t)} ${current(t)} ${views(t)}`;

ui('frame: the three places are links in the main navigation', async () => {
  const t = await open(); await t.start();
  const links = Array.from(t.doc.querySelectorAll('nav[aria-label=Main] a'), a => `${a.getAttribute('href')} ${a.textContent.replace('(not saved)', '').trim()}`);
  return [links.join() === '#/status Status,#/explore Explore,#/settings Settings' && t.id('navUnsaved').hidden, links.join()];
});

ui('routes: each address shows one view and marks its place', async () => {
  const t = await open(); await t.start();
  const got = [where(t)];
  for (const hash of ['#/explore', '#/explore/subnets', '#/settings', '#/status']) { t.w.location.hash = hash; await t.advance(50); got.push(where(t)); }
  const want = [
    ' overview #/status none',
    '#/explore hosts #/explore #/explore',
    '#/explore/subnets subnets #/explore #/explore/subnets',
    '#/settings settings #/settings none',
    '#/status overview #/status none',
  ];
  return [got.join() === want.join() && t.doc.title === 'DINIS · Status', `${got.join()} ${t.doc.title}`];
});

ui('routes: an address of a previous page goes to its new place and adds no history', async () => {
  const want = {
    '#/overview': '#/status overview', '#overview': '#/status overview',
    '#/hosts': '#/explore hosts', '#hosts': '#/explore hosts',
    '#/subnets': '#/explore/subnets subnets', '#subnets': '#/explore/subnets subnets',
    '#settings': '#/settings settings',
  };
  const faults = [];
  for (const [old, expected] of Object.entries(want)) {
    // At the start
    const a = await open({ hash: old }); await a.start();
    if (`${a.w.location.hash} ${visible(a)}` !== expected) faults.push(`start ${old}: ${a.w.location.hash} ${visible(a)}`);
    // While the page is open
    const b = await open(); await b.start();
    const length = b.w.history.length;
    b.w.location.hash = old; await b.advance(50);
    if (`${b.w.location.hash} ${visible(b)}` !== expected || b.w.history.length !== length + 1) faults.push(`${old}: ${b.w.location.hash} ${visible(b)} ${b.w.history.length - length}`);
  }
  return [faults.length === 0, faults.join()];
});

ui('routes: an unknown address shows Status, and Back goes to the view before', async () => {
  const t = await open({ hash: '#/explore/subnets' }); await t.start();
  const got = [visible(t)];
  for (const h of ['#__proto__', '#/explore', '#%3Cimg%3E', '#/explore/subnet/', '#/explore/subnet/%E0%A4%A']) { t.w.location.hash = h; await t.advance(50); got.push(visible(t)); }
  t.w.history.back(); await t.advance(100); got.push(visible(t));
  // A subnet address with no range, or with a wrong percent code, shows all hosts
  return [got.join() === 'subnets,overview,hosts,overview,hosts,hosts,hosts', got.join()];
});

ui('routes: the address of a subnet shows only its hosts, and Show all hosts removes the filter', async () => {
  const t = await open({ hash: '#/explore/subnet/192.0.2.0%2F24' }); await t.start();
  const urls = () => t.sent.map(r => r.url).filter(u => u.startsWith('/api/hosts?'));
  const first = urls().join();
  const line = t.id('subnetFilter').textContent.replace(/\s+/g, ' ').trim();
  const shown = !t.id('subnetFilter').hidden && t.id('page-hosts').classList.contains('has-subnet') && visible(t) === 'hosts';
  t.sent.length = 0; await t.advance(4500);
  const refresh = urls().every(u => u.includes('subnet=192.0.2.0%2F24')) && urls().length > 0;
  t.sent.length = 0; t.click('#subnetFilter a'); await t.advance(100);
  const after = urls().join();
  return [first === '/api/hosts?page=1&limit=50&status=all&search=&sort=status&lightweight=true&subnet=192.0.2.0%2F24' && line === 'Only the hosts of the subnet lab (192.0.2.0/24). Show all hosts' && shown && refresh
    && after === '/api/hosts?page=1&limit=50&status=all&search=&sort=status&lightweight=true' && t.id('subnetFilter').hidden && !t.id('page-hosts').classList.contains('has-subnet'), `${first} | ${line} | ${shown} ${refresh} | ${after}`];
});

ui('routes: while the hosts of a different subnet load, the list does not show the hosts from before', async () => {
  const t = await open({ hash: '#/explore' }); await t.start();
  const before = t.doc.querySelectorAll('#hostsGrid > *').length;
  t.rule = url => url.includes('subnet=') ? { wait: 500 } : null;
  t.w.location.hash = '#/explore/subnet/192.0.2.0%2F24'; await t.advance(50);
  const hidden = t.id('hostsGrid').style.display === 'none', title = t.id('emptyStateTitle').textContent;
  await t.advance(600);
  return [before === 50 && hidden && title === 'Loading...' && t.id('hostsGrid').style.display === 'grid', `${before} ${hidden} ${title} ${t.id('hostsGrid').style.display}`];
});

ui('routes: a new page closes the dialog of the page before', async () => {
  const t = await open(); await t.start(); await t.go('subnets'); t.click('btnOpenCIDR'); await t.go('hosts');
  return [!isOpen(t, 'cidrModal') && !t.q('main').hasAttribute('inert') && visible(t) === 'hosts', `${isOpen(t, 'cidrModal')} ${visible(t)}`];
});

ui('routes: Cancel on Back with text in a dialog keeps the address of the subnet', async () => {
  const t = await open(); await t.start();
  t.w.location.hash = '#/explore/subnet/192.0.2.0%2F24'; await t.advance(80);
  t.click('#hostsGrid > *'); await t.advance(100); t.set('inputHostNotes', 'x');
  t.w.confirm = () => false;
  t.w.history.back(); await t.advance(150);
  return [t.w.location.hash === '#/explore/subnet/192.0.2.0%2F24' && isOpen(t, 'hostDetailModal') && visible(t) === 'hosts', `${t.w.location.hash} ${isOpen(t, 'hostDetailModal')} ${active(t)}`];
});

ui('routes: Cancel on a different address also keeps the address of the start', async () => {
  const t = await open({ hash: '#/explore/subnet/192.0.2.0%2F24' }); await t.start();
  t.click('#hostsGrid > *'); await t.advance(100); t.set('inputHostNotes', 'x');
  t.w.confirm = () => false;
  t.w.location.hash = '#/settings'; await t.advance(150);
  return [t.w.location.hash === '#/explore/subnet/192.0.2.0%2F24' && isOpen(t, 'hostDetailModal') && visible(t) === 'hosts', `${t.w.location.hash} ${isOpen(t, 'hostDetailModal')} ${visible(t)}`];
});

ui('hosts: Most loss first and Slowest first send their sort, then a host opens', async () => {
  const t = await open(); await t.start();
  await t.go('hosts');
  t.set('sortSelect', 'loss'); await t.advance(100);
  t.set('sortSelect', 'latency-desc'); await t.advance(100);
  t.click('#hostsGrid > *'); await t.advance(100);
  const urls = t.sent.map(r => r.url);
  const got = [urls.some(u => /hosts\?.*sort=loss/.test(u)), urls.some(u => /hosts\?.*sort=latency-desc/.test(u)),
    urls.includes('/api/hosts/10.0.0.1')];
  return [got.join() === 'true,true,true', got.join()];
});

ui('status: the outlier table shows its host, and Show host opens it', async () => {
  const t = await open(); await t.start();
  const row = t.q('#outliersTableBody tr').textContent.replace(/\s+/g, ' ').trim();
  const badge = t.id('outliersCountBadge').textContent;
  t.click('.btn-outlier-inspect'); await t.advance(100);
  const shown = isOpen(t, 'hostDetailModal') && t.id('detailHostIP').textContent;
  return [row.startsWith('CRITICAL 10.0.0.9 slow') && badge === '1' && shown === '10.0.0.9', `${row} / ${badge} / ${shown}`];
});

ui('each page refreshes its own data', async () => {
  const t = await open(); await t.start();
  const got = [];
  for (const p of ['hosts', 'subnets', 'settings', 'overview']) {
    await t.go(p); await t.advance(1200); t.sent.length = 0; await t.advance(4000);
    got.push(`${p}: ${[...new Set(t.sent.map(r => r.url.replace(/\?.*/, '')))].filter(u => u !== '/api/summary').sort().join()}`);
  }
  return [got.join('; ') === 'hosts: /api/hosts; subnets: /api/subnets/matrix; settings: /api/settings; overview: /api/outliers', got.join('; ')];
});
