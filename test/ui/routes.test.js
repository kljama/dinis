// Routes and the data of each page
'use strict';

const { open, ui, visible, current, isOpen } = require('./harness');

ui('routes: each hash shows one page and marks its link', async () => {
  const t = await open(); await t.start();
  const got = [`${visible(t)} ${current(t)}`];
  for (const p of ['hosts', 'subnets', 'settings', 'overview']) { await t.go(p); got.push(`${visible(t)} ${current(t)}`); }
  const want = ['overview', 'hosts', 'subnets', 'settings', 'overview'].map(p => `${p} #${p}`);
  return [got.join() === want.join(), got.join()];
});

ui('routes: the start with a hash, an unknown hash, Back', async () => {
  const t = await open({ hash: '#subnets' }); await t.start();
  const got = [visible(t)];
  for (const h of ['#__proto__', '#hosts', '#%3Cimg%3E']) { t.w.location.hash = h; await t.advance(50); got.push(visible(t)); }
  t.w.history.back(); await t.advance(100); got.push(visible(t));
  return [got.join() === 'subnets,overview,hosts,overview,hosts', got.join()];
});

ui('a new page closes the dialog of the page before', async () => {
  const t = await open(); await t.start(); await t.go('subnets'); t.click('btnOpenCIDR'); await t.go('hosts');
  return [!isOpen(t, 'cidrModal') && !t.q('main').hasAttribute('inert') && visible(t) === 'hosts', `${isOpen(t, 'cidrModal')} ${visible(t)}`];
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

ui('overview: the outlier table shows its host, and Show host opens it', async () => {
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

