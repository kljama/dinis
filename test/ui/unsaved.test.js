// Changes that are not saved, on pages and in dialogs
'use strict';

const { open, ui, DIALOGS, visible, isOpen, asks } = require('./harness');

ui('leave the dashboard: the browser asks while a dialog has typed text', async () => {
  const dialogs = {
    'add subnet': [async t => { await t.go('subnets'); t.click('btnOpenCIDR'); await t.advance(30); }, t => t.set('inputCIDRDesc', 'x'), 'formAddCIDR', t => t.set('inputCIDR', '198.51.100.0/28')],
    'edit subnet': [async t => { await t.go('subnets'); t.click('btnOpenCIDR'); await t.advance(30); t.click('.btn-edit-cidr'); }, t => t.set('editCIDRDesc', 'x'), 'formEditCIDR'],
    'exclusion': [async t => { await t.go('subnets'); t.click('btnOpenExclusions'); }, t => t.set('inputExclRule', '192.0.2.8'), 'formAddExclusion'],
    'host': [async t => { await t.go('subnets'); t.click('.matrix-single-host-view'); await t.advance(100); }, t => t.set('inputHostNotes', 'x'), 'formHostMeta'],
    'token': [async t => { t.click('btnOpenAuth'); }, t => t.set('inputApiToken', 'x'), 'formAuth'],
  };
  const got = [];
  let ok = true;
  for (const [name, [openIt, type, form, fill]] of Object.entries(dialogs)) {
    // The first entry of the history: Back leaves the dashboard, and only "beforeunload" can ask
    const t = await open(); await t.start();
    await openIt(t);
    const a = asks(t); type(t); const b = asks(t);
    t.key(t.doc.activeElement, 'Escape'); const c = asks(t);
    await openIt(t); type(t); if (fill) fill(t); t.submit(form); await t.advance(250); const d = asks(t);
    if (a || !b || c || d) ok = false;
    got.push(`${name} ${a} ${b} ${c} ${d}`);
  }
  return [ok, got.join('; ')];
});

ui('unsaved: close, reopen, reload', async () => {
  const got = [];
  let ok = true;
  for (const [name, d] of Object.entries(DIALOGS)) {
    const t = await open(); await t.start();
    await d.open(t);
    const original = t.id(d.field).value, clean = asks(t);
    t.type(d.field, 'x'); const typed = asks(t);
    t.key(t.doc.activeElement, 'Escape');
    const closed = !isOpen(t, d.modal), after = asks(t);
    await d.open(t);
    const value = t.id(d.field).value, again = asks(t);
    // As on main, "Add subnet" and "Exclusions" keep the text. The other dialogs fill again.
    if (clean || !typed || !closed || after || value !== (d.keeps ? 'x' : original) || again !== d.keeps) ok = false;
    got.push(`${name}: ${clean} ${typed} ${closed} ${after} "${value}" ${again}`);
  }
  return [ok, got.join('; ')];
});

ui('unsaved: Back and discard removes the text, Cancel keeps it', async () => {
  const got = [];
  let ok = true;
  for (const [name, d] of Object.entries(DIALOGS)) {
    if (name === 'token') continue; // Back does not close the token dialog
    const t = await open(); await t.start(); await t.go('hosts');
    await d.open(t);
    const original = t.id(d.field).value;
    t.type(d.field, 'x');
    let answer = false, asked = 0;
    t.w.confirm = () => { asked++; return answer; };
    t.w.history.back(); await t.advance(150);
    const kept = isOpen(t, d.modal) && t.id(d.field).value === 'x' && asks(t);
    answer = true; t.w.history.back(); await t.advance(150);
    const gone = !isOpen(t, d.modal) && !asks(t);
    await d.open(t);
    const value = t.id(d.field).value, again = asks(t);
    if (asked !== 2 || !kept || !gone || value !== original || again) ok = false;
    got.push(`${name}: ${asked} ${kept} ${gone} "${value}" ${again}`);
  }
  return [ok, got.join('; ')];
});

ui('unsaved: no event is necessary, and a value set back is not unsaved', async () => {
  const got = [];
  let ok = true;
  for (const [name, d] of Object.entries(DIALOGS)) {
    const t = await open(); await t.start(); await d.open(t);
    const field = t.id(d.field), original = field.value;
    field.value = 'x'; const a = asks(t); // no "input", no "change"
    field.value = original; field.dispatchEvent(new t.w.Event('input', { bubbles: true })); field.dispatchEvent(new t.w.Event('change', { bubbles: true }));
    const b = asks(t);
    if (!a || b) ok = false;
    got.push(`${name}: ${a} ${b}`);
  }
  return [ok, got.join('; ')];
});

ui('unsaved: a successful add, and a refused add', async () => {
  const got = [];
  let ok = true;
  const forms = {
    'subnet': ['cidr', 'formAddCIDR', t => { t.type('inputCIDR', '198.51.100.0/28'); t.type('inputCIDRDesc', 'x'); t.click('checkIncludeNetBcast'); }, /cidrs/],
    'exclusion': ['exclusions', 'formAddExclusion', t => { t.type('inputExclRule', '192.0.2.8'); t.type('inputExclReason', 'r'); }, /exclusions/],
  };
  for (const [name, [dialog, form, fill, url]] of Object.entries(forms)) {
    const d = DIALOGS[dialog];
    const t = await open(); await t.start(); await d.open(t);
    t.rule = (u, o) => url.test(u) && o.method === 'POST' ? { status: 400 } : null;
    fill(t); t.submit(form); await t.advance(250); const refused = asks(t);
    t.rule = null; t.submit(form); await t.advance(250); const added = asks(t);
    t.key(t.doc.activeElement, 'Escape'); await d.open(t); const again = asks(t);
    if (!refused || added || again) ok = false;
    got.push(`${name}: ${refused} ${added} ${again}`);
  }
  return [ok, got.join('; ')];
});

ui('unsaved: the interval choice and the boxes of Edit subnet', async () => {
  const t = await open(); await t.start(); await DIALOGS.edit.open(t);
  const got = [];
  t.click('radioIntervalCustom'); got.push(asks(t)); // own interval
  t.click('radioIntervalDefault'); got.push(asks(t)); // back: the field for the number does not show
  t.click('editCIDREnabled'); got.push(asks(t));
  t.click('editCIDREnabled'); got.push(asks(t));
  t.click('editCIDRNetBcast'); got.push(asks(t));
  t.submit('formEditCIDR'); await t.advance(250); got.push(asks(t));
  return [got.join() === 'true,false,true,false,true,false', got.join()];
});

ui('unsaved: the host dialog after Save, also if DINIS then does not give the host', async () => {
  const got = [];
  let ok = true;
  for (const fails of [false, true]) {
    const t = await open(); await t.start(); await DIALOGS.host.open(t);
    t.type('inputHostAlias', 'new name'); const a = asks(t);
    t.rule = (u, o) => fails && /\/api\/hosts\/192\.0\.2\.9$/.test(u) ? { status: 500 } : null;
    t.submit('formHostMeta'); await t.advance(300);
    const b = asks(t);
    if (!a || b) ok = false;
    got.push(`${a} ${b}`);
  }
  return [ok, got.join('; ')];
});

ui('unsaved: the token dialog with a stored token', async () => {
  const t = await open({ before: w => w.localStorage.setItem('dinis_api_token', 'stored') });
  await t.start(); await DIALOGS.token.open(t);
  const value = t.id('inputApiToken').value, a = asks(t);
  t.type('inputApiToken', 'other'); const b = asks(t);
  const attribute = t.id('inputApiToken').getAttribute('value'); // the token is not copied into the page
  return [value === 'stored' && !a && b && attribute === null, `${value} ${a} ${b} ${attribute}`];
});

ui('unsaved: two dialogs, one on the other, then Back and discard', async () => {
  const t = await open(); await t.start(); await t.go('hosts'); await t.go('subnets');
  let asked = 0; t.w.confirm = () => { asked++; return true; };
  t.click('btnOpenCIDR'); await t.advance(30); t.type('inputCIDRDesc', 'below');
  t.q('.btn-edit-cidr').focus(); t.click('.btn-edit-cidr'); t.type('editCIDRDesc', 'above');
  t.w.history.back(); await t.advance(150);
  const a = `${isOpen(t, 'cidrModal')} ${isOpen(t, 'editCidrModal')} ${asks(t)}`;
  await t.go('subnets'); t.click('btnOpenCIDR'); await t.advance(30);
  const below = t.id('inputCIDRDesc').value; t.click('.btn-edit-cidr');
  return [asked === 1 && a === 'false false false' && below === '' && t.id('editCIDRDesc').value === 'lab' && !asks(t), `${asked} ${a} "${below}" ${t.id('editCIDRDesc').value}`];
});

ui('leave the dashboard: text in the dialog below keeps the question', async () => {
  const t = await open(); await t.start(); await t.go('subnets');
  t.click('btnOpenCIDR'); await t.advance(30); t.type('inputCIDRDesc', 'x');
  t.click('.btn-edit-cidr'); t.type('editCIDRDesc', 'y');
  t.key(t.doc.activeElement, 'Escape'); const a = asks(t); // the text of the subnet list dialog stays
  t.key(t.doc.activeElement, 'Escape'); const b = asks(t);
  return [a && !b, `${a} ${b}`];
});

ui('Back with typed text in a dialog asks first', async () => {
  const t = await open(); await t.start(); await t.go('hosts'); await t.go('subnets');
  const asked = []; let answer = false; t.w.confirm = text => { asked.push(text); return answer; };
  t.click('btnOpenCIDR'); await t.advance(30); t.click('.btn-edit-cidr'); t.set('editCIDRDesc', 'typed');
  t.w.history.back(); await t.advance(150);
  const a = `${isOpen(t, 'editCidrModal')} ${t.id('editCIDRDesc').value} ${visible(t)} ${t.w.location.hash}`;
  answer = true; t.w.history.back(); await t.advance(150);
  const b = `${isOpen(t, 'editCidrModal')} ${isOpen(t, 'cidrModal')} ${visible(t)}`;
  return [asked.length === 2 && a === 'true typed subnets #/explore/subnets' && b === 'false false hosts', `${asked.length} / ${a} / ${b}`];
});

ui('Back without typed text, and after a save, does not ask', async () => {
  const t = await open(); await t.start(); await t.go('hosts'); await t.go('subnets');
  let asked = 0; t.w.confirm = () => { asked++; return false; };
  t.click('btnOpenCIDR'); t.set('inputCIDR', '198.51.100.0/28'); t.submit('formAddCIDR'); await t.advance(200);
  t.w.history.back(); await t.advance(150);
  const a = `${isOpen(t, 'cidrModal')} ${visible(t)}`;
  await t.go('subnets'); t.click('btnOpenExclusions'); t.w.history.back(); await t.advance(150);
  return [asked === 0 && a === 'false hosts' && !isOpen(t, 'exclusionsModal'), `${asked} ${a} ${isOpen(t, 'exclusionsModal')}`];
});

ui('Back asks for each dialog that has typed text', async () => {
  const types = { exclusionsModal: async t => { await t.go('subnets'); t.click('btnOpenExclusions'); t.set('inputExclRule', '192.0.2.8'); }, cidrModal: async t => { await t.go('subnets'); t.click('btnOpenCIDR'); t.set('inputCIDRDesc', 'x'); }, hostDetailModal: async t => { await t.go('subnets'); t.click('.matrix-single-host-view'); await t.advance(100); t.set('inputHostNotes', 'x'); } };
  const got = [];
  for (const [modal, type] of Object.entries(types)) {
    const t = await open(); await t.start(); await t.go('hosts');
    let asked = 0; t.w.confirm = () => { asked++; return false; };
    await type(t); t.w.history.back(); await t.advance(150);
    got.push(`${modal} ${asked} ${isOpen(t, modal)}`);
  }
  return [got.join() === 'exclusionsModal 1 true,cidrModal 1 true,hostDetailModal 1 true', got.join()];
});
