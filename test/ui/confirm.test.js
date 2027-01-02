// Each confirmation has a Cancel
'use strict';

const { open, ui, visible, isOpen } = require('./harness');

ui('Cancel in each confirmation sends no request that changes data', async () => {
  const card = async t => { await t.go('hosts'); t.click('#hostsGrid > *'); await t.advance(80); };
  const confirmations = {
    'delete subnet': async t => { await t.go('subnets'); t.click('btnOpenCIDR'); await t.advance(30); t.click('.btn-del-cidr'); },
    'remove the exclusion rule of a range': async t => { t.rangeRule = '10.0.0.0/24'; await card(t); t.click('btnDetailToggleExclude'); },
    'stop monitoring': async t => { await card(t); t.click('btnDetailUnenroll'); },
    'import CSV': async t => { await t.go('hosts'); t.file('inputImportHostsCSV', 'ip,alias,notes'); },
    'import configuration': async t => { await t.go('settings'); t.file('inputImportConfig', '{"a":1}'); },
    // This confirmation protects the page, the dialog and its text, and sends no request
    'leave a dialog with typed text': async t => {
      await t.go('hosts'); await t.go('subnets'); t.click('btnOpenExclusions'); t.set('inputExclRule', '192.0.2.8');
      t.w.history.back(); await t.advance(200);
      const kept = `${visible(t)} ${t.w.location.hash} ${isOpen(t, 'exclusionsModal')} ${t.id('inputExclRule').value}`;
      return kept === 'subnets #/explore/subnets true 192.0.2.8' ? '' : `not kept: ${kept}`;
    },
  };
  const got = [];
  let ok = true;
  for (const [name, run] of Object.entries(confirmations)) {
    const t = await open(); await t.start();
    let asked = 0; t.w.confirm = () => { asked++; return false; };
    t.sent.length = 0;
    const lost = await run(t) || '';
    await t.advance(200);
    const changes = t.sent.filter(r => r.method !== 'GET' && !/preview|dryRun|stream\/ticket/.test(r.url)).map(r => `${r.method} ${r.url}`);
    if (asked !== 1 || changes.length || lost) ok = false;
    got.push(`${name}: ${asked} ${changes.join() || 'none'} ${lost}`);
  }
  return [ok, got.join('; ')];
});
