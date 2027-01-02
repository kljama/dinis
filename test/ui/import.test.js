// Import of the configuration file, also during a Save
'use strict';

const { open, ui, disabled, puts, toasts } = require('./harness');

ui('import: Save directly after an import does not write the old values', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.rule = (url, o) => {
    if (url === '/api/config' && o.method === 'PUT') t.settings.timeoutMs = 2500; // the file has this value
    return url === '/api/settings' && !o.method ? { wait: 1000 } : null;
  };
  t.sent.length = 0;
  t.file('inputImportConfig', '{"a":1}'); await t.advance(200);
  const early = disabled(t);
  t.submit('formSettings'); await t.advance(100);
  const server = t.settings.timeoutMs; await t.advance(1200);
  return [early && server === 2500 && puts(t).length === 0 && !disabled(t) && t.id('inputTimeout').value === '2500', `disabled after import ${early}, server ${server}, PUT ${JSON.stringify(puts(t))}, then ${disabled(t)} ${t.id('inputTimeout').value}`];
});

ui('import: the form stays disabled until DINIS has the new configuration', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.rule = (url, o) => url === '/api/config' && o.method === 'PUT' ? { wait: 5000 } : null;
  t.file('inputImportConfig', '{"a":1}'); await t.advance(200);
  const first = disabled(t); await t.advance(4300); const later = disabled(t); // a refresh answered
  t.settings.timeoutMs = 2500; await t.advance(1200);
  return [first && later && !disabled(t) && t.id('inputTimeout').value === '2500', `${first} ${later} then ${disabled(t)} ${t.id('inputTimeout').value}`];
});

ui('import: a refused import gives the form back', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.rule = (url, o) => url === '/api/config' && o.method === 'PUT' ? { status: 500 } : null;
  t.set('inputTimeout', '1700'); t.file('inputImportConfig', '{"a":1}'); await t.advance(300);
  return [!disabled(t) && t.id('inputTimeout').value === '1700', `${disabled(t)} ${t.id('inputTimeout').value}`];
});

ui('import: the question tells about changes that are not saved', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  const asked = []; t.w.confirm = text => { asked.push(text); return false; };
  t.file('inputImportConfig', '{"a":1}'); await t.advance(150);
  t.set('inputTimeout', '1700'); t.file('inputImportConfig', '{"a":1}'); await t.advance(150);
  return [asked.length === 2 && !/not saved|did not save/i.test(asked[0]) && /did not save/i.test(asked[1]) && t.id('inputTimeout').value === '1700' && !disabled(t), `${asked.length} ${JSON.stringify(asked[1])} ${t.id('inputTimeout').value}`];
});

ui('import: not while a Save runs', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.rule = (url, o) => {
    if (url === '/api/config' && o.method === 'PUT') t.settings.timeoutMs = 2500; // the file has this value
    return url === '/api/settings' && o.method === 'PUT' ? { wait: 800 } : null;
  };
  t.set('inputTimeout', '1700'); t.submit('formSettings'); await t.advance(100);
  t.sent.length = 0;
  t.file('inputImportConfig', '{"a":1}'); await t.advance(200);
  const imported = t.sent.some(r => r.url === '/api/config' && r.method === 'PUT'), message = toasts(t);
  const previewed = t.sent.some(r => r.url === '/api/config/preview'); // DINIS does not start the import
  await t.advance(900);
  const saved = `${t.id('inputTimeout').value} ${t.id('settingsUnsaved').hidden}`;
  t.file('inputImportConfig', '{"a":1}'); await t.advance(200);
  t.sent.length = 0; t.submit('formSettings'); await t.advance(100);
  const end = `${t.id('inputTimeout').value} ${t.id('settingsUnsaved').hidden} ${t.settings.timeoutMs}`;
  return [!imported && !previewed && /Save/.test(message) && saved === '1700 true' && end === '2500 true 2500' && puts(t).length === 0, `imported ${imported}, "${message}", ${saved}, ${end}`];
});

ui('import: not when a Save starts while DINIS reads the file', async () => {
  const t = await open(); await t.start(); await t.go('settings');
  t.rule = url => url === '/api/config/preview' ? { wait: 500 } : url === '/api/settings' ? { wait: 1500 } : null;
  t.sent.length = 0;
  t.file('inputImportConfig', '{"a":1}'); await t.advance(100);
  t.set('inputTimeout', '1700'); t.submit('formSettings'); await t.advance(700);
  const imported = t.sent.some(r => r.url === '/api/config' && r.method === 'PUT');
  return [!imported && puts(t).length === 1, `imported ${imported}, PUTs ${puts(t).length}`];
});
