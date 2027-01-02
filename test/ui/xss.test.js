// Data with HTML makes no element
'use strict';

const { open, ui, EVIL, toasts } = require('./harness');

ui('XSS: data of the API makes no element on any page or dialog', async () => {
  const t = await open(); t.evil = true; t.excluded = false; await t.start();
  const faults = [];
  const check = where => {
    const bad = t.doc.querySelectorAll('img, script, iframe, [onerror], [onload]').length;
    if (bad || t.w.__xss) faults.push(`${where}: ${bad} elements`);
  };
  check('overview');
  await t.go('hosts'); check('cards'); t.click('btnViewTable'); check('table');
  t.click('.btn-tbl-inspect'); await t.advance(100); check('host dialog'); t.key(t.doc.activeElement, 'Escape');
  await t.go('subnets'); check('heatmap');
  const cell = t.q('.matrix-cells-grid .matrix-cell'); cell.dispatchEvent(new t.w.MouseEvent('mouseover', { bubbles: true })); check('tooltip');
  t.click('btnOpenCIDR'); check('subnets dialog'); t.click('.btn-edit-cidr'); check('edit dialog'); t.key(t.doc.activeElement, 'Escape'); t.key(t.doc.activeElement, 'Escape');
  t.click('btnOpenExclusions'); check('exclusions'); t.key(t.doc.activeElement, 'Escape');
  await t.go('settings'); check('settings');
  t.rule = () => ({ status: 500, error: EVIL }); t.click('btnExportConfig'); await t.advance(100);
  const toast = toasts(t).includes('<img'); check('toast');
  await t.advance(4500); check('notice');
  const seen = t.doc.body.textContent.includes('<img src=x');
  return [faults.length === 0 && seen && toast, faults.join() || `text shown as text: ${seen}, in the toast: ${toast}`];
});

// An error text of DINIS can have a part of the request. Each list without data shows it.
ui('XSS: an error text of DINIS makes no element in a list without data', async () => {
  const t = await open();
  t.rule = url => url === '/health' ? null : { status: 500, error: EVIL };
  await t.start();
  const lists = ['outliersTableBody', 'matrixGridContainer', 'cidrTableBody', 'settingsSubnetsList', 'exclusionTableBody'];
  await t.go('hosts');
  await t.go('subnets');
  await t.go('settings');
  await t.advance(4500);
  const shown = lists.filter(i => t.id(i).textContent.includes('<img src=x'));
  const bad = t.doc.querySelectorAll('img, script, iframe, [onerror], [onload]').length;
  return [bad === 0 && !t.w.__xss && shown.length === lists.length && t.id('emptyStateTitle').textContent.includes('<img'), `${bad} elements, the text is in: ${shown.join()}`];
});

