// Keyboard focus
'use strict';

const { open, ui, active, disabled } = require('./harness');

ui('keyboard: a refresh keeps the focus on the host card, Space opens it', async () => {
  const t = await open(); await t.start(); await t.go('hosts');
  const card = t.doc.querySelectorAll('#hostsGrid > *')[2]; card.focus(); await t.advance(4500);
  const now = t.doc.activeElement, same = now.dataset.ip === '10.0.0.3' && now !== card;
  t.key(now, ' '); await t.advance(100);
  return [same && t.id('detailHostIP').textContent === '10.0.0.3', `${now.dataset.ip} replaced ${now !== card} ${t.id('detailHostIP').textContent}`];
});

ui('keyboard: the table and the single host of the heatmap', async () => {
  const t = await open(); await t.start(); await t.go('hosts');
  t.click('btnViewTable'); t.q('.btn-tbl-inspect').focus(); await t.advance(4500);
  const kept = active(t);
  await t.go('subnets'); const one = t.q('.matrix-single-host-view'); one.focus(); t.key(one, 'Enter'); await t.advance(100);
  return [kept === 'btn quiet btn-tbl-inspect' && one.tabIndex === 0 && t.id('detailHostIP').textContent === '192.0.2.9', `${kept} ${t.id('detailHostIP').textContent}`];
});

ui('focus: the subnet list of Settings after a sweep and after Edit and Save', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  const who = () => t.doc.activeElement.className || t.doc.activeElement.tagName;
  t.q('.btn-settings-edit-cidr').focus();
  t.streams[0].on.discovery_completed({ data: JSON.stringify({ status: { isScanning: false }, discoveredOnline: 1 }) });
  await t.advance(1300); const a = who(), fresh = t.doc.activeElement === t.q('.btn-settings-edit-cidr');
  t.click('.btn-settings-edit-cidr'); t.submit('formEditCIDR'); await t.advance(300);
  const b = who();
  return [fresh && t.doc.activeElement === t.q('.btn-settings-edit-cidr'), `${a} / ${b}`];
});

ui('focus: the exclusion table after a delete', async () => {
  const t = await open(); await t.start(); await t.go('subnets');
  t.click('btnOpenExclusions'); await t.advance(30);
  t.q('.btn-del-excl').focus(); t.click('.btn-del-excl'); await t.advance(200);
  const kept = t.doc.activeElement === t.q('.btn-del-excl'); // the rule is still in the list
  t.noExclusions = true; t.click('.btn-del-excl'); await t.advance(200);
  return [kept && active(t) === 'btnCloseExclusionsModal', `${kept} ${active(t)}`];
});

ui('focus: a subnet list without the focused row does not drop the focus', async () => {
  const t = await open(); await t.start(); await t.go('subnets');
  t.click('btnOpenCIDR'); await t.advance(30);
  t.noCIDRs = true; t.q('.btn-del-cidr').focus(); t.click('.btn-del-cidr'); await t.advance(200);
  const a = active(t);
  t.key(t.doc.activeElement, 'Escape'); t.noCIDRs = false;
  await t.go('settings'); await t.advance(100);
  t.streams[0].on.discovery_completed({ data: JSON.stringify({ status: { isScanning: false }, discoveredOnline: 1 }) });
  await t.advance(1300); t.q('.btn-settings-edit-cidr').focus();
  t.noCIDRs = true;
  t.streams[0].on.discovery_completed({ data: JSON.stringify({ status: { isScanning: false }, discoveredOnline: 1 }) });
  await t.advance(1300);
  return [a === 'btnCloseCidrModal' && active(t) === 'main', `${a} / ${active(t)}`];
});

ui('a failed background request keeps a clean form and its focus', async () => {
  const t = await open(); await t.start(); await t.go('settings'); t.id('inputTimeout').focus();
  t.rule = url => url === '/api/settings' ? { status: 500 } : null; await t.advance(4500);
  return [!disabled(t) && active(t) === 'inputTimeout' && t.id('loadErrorBanner').style.display === 'flex', `${disabled(t)} ${active(t)} ${t.id('loadErrorBanner').style.display}`];
});

ui('focus: the Hosts list that becomes empty', async () => {
  const places = {
    'card': async t => t.q('#hostsGrid > *'),
    'table row': async t => { t.click('btnViewTable'); return t.q('.btn-tbl-inspect'); },
    'table region': async t => { t.click('btnViewTable'); return t.id('hostsTableWrapper'); },
    'next page': async t => t.id('btnNextPage'),
  };
  const got = [];
  let ok = true;
  for (const [name, place] of Object.entries(places)) {
    const t = await open(); await t.start(); await t.go('hosts');
    const target = await place(t); target.focus();
    const had = t.doc.activeElement === target;
    t.total = 0; await t.advance(4500);
    // A browser moves the focus from a hidden element to <body>, and jsdom does the same
    const a = t.doc.activeElement;
    const hidden = !!a.closest('[hidden]') || (() => { for (let n = a; n && n.style; n = n.parentElement) if (n.style.display === 'none') return true; return false; })();
    if (!had || a !== t.id('main') || hidden) ok = false;
    got.push(`${name}: ${had} ${active(t)}${hidden ? ' (hidden)' : ''}`);
  }
  return [ok, got.join('; ')];
});
