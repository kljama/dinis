// The Settings page: Save sends only the changed fields, and no old value goes to DINIS
'use strict';

const { open, ui, active, disabled, puts, toasts, asks } = require('./harness');

ui('settings: the start on #settings fills and enables the form', async () => {
  const t = await open({ hash: '#settings' }); await t.start();
  return [!disabled(t) && t.id('inputInterval').value === '30', `disabled ${disabled(t)}, interval ${t.id('inputInterval').value}`];
});

ui('settings: disabled until the newest answer is here', async () => {
  const t = await open(); await t.start();
  t.settings.timeoutMs = 2500;
  t.rule = url => url === '/api/settings' ? { wait: 250 } : null;
  await t.go('settings'); const early = disabled(t); await t.advance(300);
  return [early && !disabled(t) && t.id('inputTimeout').value === '2500', `early disabled ${early}, later ${disabled(t)} ${t.id('inputTimeout').value}`];
});

ui('settings: a failed load keeps the form disabled, a later load enables it', async () => {
  const t = await open(); await t.start();
  let fail = true;
  t.rule = url => url === '/api/settings' && fail ? { status: 503 } : null;
  await t.go('settings'); const first = disabled(t), message = toasts(t);
  fail = false; await t.advance(5000);
  return [first && !disabled(t) && /Failed to load the settings: fault/.test(message), `first disabled ${first}, message ${message}, later ${disabled(t)}`];
});

ui('settings: a changed field is not overwritten, Discard loads again', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.set('inputTimeout', '1700'); t.settings.timeoutMs = 2500;
  await t.advance(4500);
  const kept = t.id('inputTimeout').value;
  t.click('btnCancelSettings'); await t.advance(100);
  return [kept === '1700' && t.id('inputTimeout').value === '2500', `kept ${kept}, after Discard ${t.id('inputTimeout').value}`];
});

ui('settings: a form without changes follows another user', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.settings.timeoutMs = 2500; await t.advance(4500);
  return [t.id('inputTimeout').value === '2500', t.id('inputTimeout').value];
});

ui('settings: the refresh does not take the focus from a subnet button', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.q('.btn-settings-edit-cidr').focus(); const b = t.doc.activeElement; await t.advance(4500);
  return [t.doc.activeElement === b && b.isConnected, active(t)];
});

ui('settings: an old answer after Save does not change the form back', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  let gets = 0; // the first refresh answers after 1 s, later ones do not repair the form in time
  t.rule = (url, o) => url === '/api/settings' && !o.method ? { wait: gets++ === 0 ? 1000 : 20000 } : null;
  t.sent.length = 0;
  for (let i = 0; i < 100 && !t.sent.some(r => r.url === '/api/settings'); i++) await t.advance(50); // a refresh is on the way
  const pending = t.sent.some(r => r.url === '/api/settings');
  t.set('inputTimeout', '1800'); t.submit('formSettings'); await t.advance(100);
  const after = t.id('inputTimeout').value; await t.advance(1500);
  return [pending && after === '1800' && t.id('inputTimeout').value === '1800' && t.errors.length === 0, `pending ${pending}, ${after}, ${t.id('inputTimeout').value}, ${t.errors.join()}`];
});

ui('settings: Save sends only the changed fields', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.set('inputTimeout', '1700'); t.settings.failThreshold = 9; await t.advance(4500);
  const shown = t.id('inputFailThreshold').value;
  t.submit('formSettings'); await t.advance(100);
  return [JSON.stringify(puts(t)) === '[{"timeoutMs":1700}]' && t.settings.failThreshold === 9 && shown === '9', `${JSON.stringify(puts(t))}, shown ${shown}`];
});

ui('settings: a hidden tab, then a change at once, does not write old values', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.w.__hidden = true; t.settings.failThreshold = 9; await t.advance(4500);
  t.w.__hidden = false; t.set('inputTimeout', '1700'); t.submit('formSettings'); await t.advance(100);
  return [t.settings.failThreshold === 9 && t.settings.timeoutMs === 1700, `server ${t.settings.failThreshold} ${t.settings.timeoutMs}`];
});

ui('settings: a request that hangs does not let old values go to the server', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.rule = (url, o) => url === '/api/settings' && o.method !== 'PUT' ? { wait: 30000 } : null;
  t.settings.failThreshold = 9; await t.advance(5000);
  t.set('inputTimeout', '1700'); t.submit('formSettings'); await t.advance(100);
  return [t.settings.failThreshold === 9 && t.settings.timeoutMs === 1700, `server ${t.settings.failThreshold} ${t.settings.timeoutMs}`];
});

ui('settings: without a change Save sends nothing; a value set back is no change', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  const save = () => t.id('btnSaveSettings').getAttribute('aria-disabled');
  const a = save(); t.submit('formSettings'); await t.advance(100);
  t.set('inputTimeout', '1700'); const b = save(); t.set('inputTimeout', '1000'); const c = save();
  t.submit('formSettings'); await t.advance(100);
  return [puts(t).length === 0 && a === 'true' && b === 'false' && c === 'true' && t.id('settingsUnsaved').hidden, `${JSON.stringify(puts(t))} ${a} ${b} ${c}`];
});

ui('settings: a new discovery interval goes with autoDiscovery', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.set('inputDiscoveryInterval', '0'); t.submit('formSettings'); await t.advance(100);
  return [JSON.stringify(puts(t)) === '[{"discoveryIntervalMin":0,"autoDiscovery":false}]', JSON.stringify(puts(t))];
});

ui('settings: changes that are not saved stay after a page change, Back and Forward', async () => {
  const t = await open(); await t.start(); await t.go('hosts'); await t.go('settings');
  const clean = t.id('settingsUnsaved').hidden && t.id('navUnsaved').hidden;
  t.set('inputTimeout', '1700'); await t.go('hosts');
  const nav = !t.id('navUnsaved').hidden;
  t.settings.failThreshold = 9; await t.go('settings'); await t.advance(100);
  const a = `${t.id('inputTimeout').value} ${t.id('inputFailThreshold').value}`;
  t.w.history.back(); await t.advance(100); t.w.history.forward(); await t.advance(200);
  const b = t.id('inputTimeout').value, shown = !t.id('settingsUnsaved').hidden && !disabled(t);
  t.click('btnCancelSettings'); await t.advance(150);
  return [clean && nav && a === '1700 9' && b === '1700' && shown && t.id('inputTimeout').value === '1000' && t.id('navUnsaved').hidden && t.id('settingsUnsaved').hidden, `clean ${clean}, nav ${nav}, ${a}, ${b}, ${shown}, discard ${t.id('inputTimeout').value}`];
});

ui('settings: the browser asks before it closes the page only with changes', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  const a = asks(t); t.set('inputTimeout', '1700'); await t.go('hosts'); const b = asks(t); await t.go('settings');
  t.submit('formSettings'); await t.advance(150); const c = asks(t);
  return [!a && b && !c, `${a} ${b} ${c}`];
});

ui('settings: a field that changes while Save runs keeps its value', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.rule = (url, o) => o.method === 'PUT' ? { wait: 500 } : null;
  t.set('inputTimeout', '1700'); t.set('inputRecoveryThreshold', '3'); t.submit('formSettings'); await t.advance(100);
  t.set('inputFailThreshold', '7'); t.set('inputTimeout', '1800'); t.submit('formSettings'); await t.advance(800);
  const got = `${t.id('inputFailThreshold').value} ${t.id('inputTimeout').value} ${t.id('inputRecoveryThreshold').value}`;
  const count = puts(t).length, shown = !t.id('settingsUnsaved').hidden;
  t.rule = null; t.submit('formSettings'); await t.advance(150);
  return [got === '7 1800 3' && count === 1 && shown && JSON.stringify(puts(t).at(-1)) === '{"timeoutMs":1800,"failThreshold":7}' && t.id('settingsUnsaved').hidden, `${got}, PUTs ${count}, sign ${shown}, then ${JSON.stringify(puts(t).at(-1))}`];
});

ui('settings: the subnet lists follow after Save and a change by another user', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.set('inputInterval', '45'); t.submit('formSettings'); await t.advance(150);
  const a = t.id('settingsSubnetsList').textContent.includes('45s (default)');
  t.settings.intervalSec = 30; await t.advance(4500);
  const list = t.id('settingsSubnetsList').textContent.includes('30s (default)'), table = t.id('cidrTableBody').textContent.includes('Default (30s)');
  return [a && list && table, `${a} ${list} ${table}`];
});

ui('settings: a refresh during Save does not overwrite a field that was set back', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.rule = (url, o) => o.method === 'PUT' ? { wait: 5000 } : null;
  t.set('inputTimeout', '1700'); t.submit('formSettings'); await t.advance(100);
  t.set('inputTimeout', '1000'); await t.advance(5300); // the server has 1700, and a refresh got it
  return [t.id('inputTimeout').value === '1000' && !t.id('settingsUnsaved').hidden, `${t.id('inputTimeout').value} ${t.id('settingsUnsaved').hidden}`];
});

ui('settings: Discard changes waits for the Save that runs', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.rule = (url, o) => o.method === 'PUT' ? { wait: 500 } : null;
  t.set('inputTimeout', '1700'); t.submit('formSettings'); await t.advance(100);
  t.click('btnCancelSettings'); await t.advance(800);
  return [t.id('inputTimeout').value === '1700' && t.id('settingsUnsaved').hidden, `${t.id('inputTimeout').value} ${t.id('settingsUnsaved').hidden}`];
});

ui('settings: a Save without an answer stops after a time limit, and the next Save works', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.rule = (url, o) => o.method === 'PUT' ? { wait: 1e9 } : null; // DINIS does not answer
  const save = () => { t.submit('formSettings'); return t.advance(100); };
  const busy = () => t.id('btnSaveSettings').getAttribute('aria-disabled');
  t.set('inputTimeout', '1700'); await save();
  await t.advance(59000); await save();
  const before = `${puts(t).length} ${busy()} "${toasts(t)}"`;
  await t.advance(1000);
  const message = toasts(t), after = busy();
  t.rule = null; await save();
  return [before === '1 true ""' && /Failed to save settings/.test(message) && after === 'false' && puts(t).length === 2 && t.id('settingsUnsaved').hidden,
    `${before} / ${message} ${after} ${puts(t).length}`];
});

ui('settings: a Save while an import replaces the configuration sends nothing', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.rule = (url, o) => url === '/api/config' && o.method === 'PUT' ? { wait: 5000 } : null;
  t.set('inputTimeout', '1700'); t.file('inputImportConfig', '{"a":1}'); await t.advance(200);
  const replacing = t.sent.some(r => r.url === '/api/config' && r.method === 'PUT');
  t.submit('formSettings'); await t.advance(100); // for example the key Enter
  return [replacing && puts(t).length === 0, `replacing ${replacing}, PUT ${JSON.stringify(puts(t))}`];
});

ui('settings: a new visit while a Save runs keeps a field that was set back', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.rule = (url, o) => o.method === 'PUT' ? { wait: 800 } : null;
  t.set('inputTimeout', '1700'); t.submit('formSettings'); await t.advance(100);
  t.set('inputTimeout', '1000'); await t.go('hosts'); await t.go('settings'); await t.advance(1000);
  return [!disabled(t) && t.id('inputTimeout').value === '1000' && !t.id('settingsUnsaved').hidden && t.settings.timeoutMs === 1700, `${disabled(t)} ${t.id('inputTimeout').value} ${t.id('settingsUnsaved').hidden} ${t.settings.timeoutMs}`];
});

ui('settings: a new visit while a Save fails gets an enabled form again', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.rule = (url, o) => o.method === 'PUT' ? { wait: 800, status: 500 } : null;
  t.set('inputTimeout', '1700'); t.submit('formSettings'); await t.advance(100);
  t.set('inputTimeout', '1000'); await t.go('hosts'); await t.go('settings'); await t.advance(4500);
  return [!disabled(t) && t.id('inputTimeout').value === '1000' && t.id('settingsUnsaved').hidden, `${disabled(t)} ${t.id('inputTimeout').value}`];
});
