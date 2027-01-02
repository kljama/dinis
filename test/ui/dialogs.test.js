// Dialogs
'use strict';

const { open, ui, isOpen, active } = require('./harness');

ui('dialogs: focus goes in, Escape closes the top one, focus returns', async () => {
  const t = await open(); await t.start(); await t.go('subnets');
  t.id('btnOpenCIDR').focus(); t.click('btnOpenCIDR'); const a = active(t), inert = t.q('main').hasAttribute('inert') && t.q('header').hasAttribute('inert');
  t.q('.btn-edit-cidr').focus(); t.click('.btn-edit-cidr'); const b = active(t), lower = t.id('cidrModal').hasAttribute('inert');
  t.key(t.doc.activeElement, 'Escape'); const c = `${active(t)} ${isOpen(t, 'cidrModal')} ${isOpen(t, 'editCidrModal')}`;
  t.key(t.doc.activeElement, 'Escape'); const d = `${active(t)} ${isOpen(t, 'cidrModal')} ${t.q('main').hasAttribute('inert')}`;
  return [a === 'inputCIDR' && inert && b === 'editCIDRDesc' && lower && c === 'btn quiet btn-edit-cidr true false' && d === 'btnOpenCIDR false false', [a, inert, b, lower, c, d].join(' / ')];
});

ui('dialogs: after Save the focus is on the Edit button of the new row', async () => {
  const t = await open(); await t.start(); await t.go('subnets');
  t.click('btnOpenCIDR'); t.q('.btn-edit-cidr').focus(); t.click('.btn-edit-cidr'); t.submit('formEditCIDR'); await t.advance(200);
  return [t.doc.activeElement === t.q('.btn-edit-cidr'), active(t)];
});

ui('host dialog: after a refresh of the cards the focus returns to the card', async () => {
  const t = await open(); await t.start(); await t.go('hosts');
  const card = t.q('#hostsGrid > *'); card.focus(); t.key(card, 'Enter'); await t.advance(100);
  const opened = isOpen(t, 'hostDetailModal'), inside = active(t);
  await t.advance(4500);
  const replaced = !card.isConnected;
  t.key(t.doc.activeElement, 'Escape');
  return [opened && inside === 'btnCloseHostDetailModal' && replaced && t.doc.activeElement === t.q('#hostsGrid > *'), `${opened} ${inside} replaced ${replaced} ${active(t)}`];
});

ui('token dialog over the host dialog, then the host does not load', async () => {
  const t = await open(); await t.start(); await t.go('hosts');
  t.rule = url => /api\/hosts\/10\.0\.0\.1$/.test(url) ? { status: 401 } : null;
  const card = t.q('#hostsGrid > *'); card.focus(); card.click(); await t.advance(100);
  const got = `${isOpen(t, 'modalAuth')} ${isOpen(t, 'hostDetailModal')} ${active(t)}`;
  t.key(t.doc.activeElement, 'Escape');
  return [got === 'true false inputApiToken' && !isOpen(t, 'modalAuth') && t.doc.activeElement.dataset.ip === '10.0.0.1' && !t.q('main').hasAttribute('inert'), `${got} then ${active(t)}`];
});
