// Each function of the dashboard sends these requests to DINIS. A change of the layout must
// not change them. A function that has no request here is not safe from a change.
'use strict';

const { open, ui } = require('./harness');

const openCard = async t => { await t.go('hosts'); t.click('#hostsGrid > *'); await t.advance(80); };
const subnetList = async t => { await t.go('subnets'); t.click('btnOpenCIDR'); await t.advance(30); };
const exclusions = async t => { await t.go('subnets'); t.click('btnOpenExclusions'); await t.advance(30); };

// name: [the requests that count, what the user does]
const functions = {
  'run discovery': [/discovery\/run/, async t => { await t.go('subnets'); t.click('btnRunDiscovery'); }],
  'add subnet': [/POST .*cidrs/, async t => { await t.go('subnets'); t.click('btnOpenCIDR'); t.set('inputCIDR', '198.51.100.0/28'); t.set('inputCIDRDesc', 'd'); t.set('inputCIDRInterval', '7'); t.id('checkIncludeNetBcast').checked = true; t.submit('formAddCIDR'); }],
  'edit subnet': [/PUT .*cidrs/, async t => { await subnetList(t); t.click('.btn-edit-cidr'); t.id('radioIntervalCustom').click(); t.set('editCIDRInterval', '9'); t.set('editCIDRDesc', 'n'); t.click('editCIDREnabled'); t.submit('formEditCIDR'); }],
  'edit by the interval badge': [/PUT .*cidrs/, async t => { await t.go('subnets'); t.click('#matrixGridContainer .matrix-interval-badge[data-cidr="192.0.2.0/24"]'); t.submit('formEditCIDR'); }],
  'scan one subnet': [/discovery\/run/, async t => { await subnetList(t); t.click('.btn-scan-cidr'); }],
  'scan all subnets': [/discovery\/run/, async t => { await t.go('subnets'); t.click('btnOpenCIDR'); t.click('btnCidrModalDiscoverAll'); }],
  'delete subnet': [/DELETE .*cidrs/, async t => { await subnetList(t); t.click('.btn-del-cidr'); }],
  'add exclusion': [/POST .*exclusions/, async t => { await t.go('subnets'); t.click('btnOpenExclusions'); t.set('inputExclRule', '192.0.2.8'); t.set('inputExclReason', 'r'); t.submit('formAddExclusion'); }],
  'delete exclusion': [/DELETE .*exclusions/, async t => { await exclusions(t); t.click('.btn-del-excl'); }],
  'save settings': [/PUT .*settings/, async t => { await t.go('settings'); t.set('inputTimeout', '1500'); t.set('inputDiscoveryInterval', '60'); t.submit('formSettings'); }],
  'export configuration': [/GET \/api\/config$/, async t => { await t.go('settings'); t.click('btnExportConfig'); }],
  'import configuration': [/api\/config/, async t => { await t.go('settings'); t.file('inputImportConfig', '{"a":1}'); }],
  'export CSV': [/hosts\/export/, async t => { await t.go('hosts'); t.click('btnExportHostsCSV'); }],
  'import CSV': [/hosts\/import/, async t => { await t.go('hosts'); t.file('inputImportHostsCSV', 'ip,alias,notes'); }],
  'search hosts': [/hosts\?.*search=abc/, async t => { await t.go('hosts'); t.set('hostSearchInput', 'ABC'); await t.advance(300); }],
  'filter hosts': [/hosts\?.*status=down/, async t => { await t.go('hosts'); t.click('[data-filter=down]'); }],
  'sort hosts': [/hosts\?.*sort=loss/, async t => { await t.go('hosts'); t.set('sortSelect', 'loss'); }],
  'next page': [/hosts\?.*page=2/, async t => { await t.go('hosts'); t.click('btnNextPage'); }],
  'open a host card': [/GET \/api\/hosts\/10\.0\.0\.1$/, openCard],
  'open a host from the table': [/GET \/api\/hosts\/10\.0\.0\.1$/, async t => { await t.go('hosts'); t.click('btnViewTable'); t.click('.btn-tbl-inspect'); }],
  'open a host from the heatmap': [/GET \/api\/hosts\/10\.0\.0\.2$/, async t => { await t.go('subnets'); t.click('.matrix-cells-grid [data-ip="10.0.0.2"]'); }],
  'open a single host from the heatmap': [/GET \/api\/hosts\/192\.0\.2\.9$/, async t => { await t.go('subnets'); t.click('.matrix-single-host-view'); }],
  'probe now': [/\/ping/, async t => { await openCard(t); t.click('btnDetailPingNow'); }],
  'exclude a host': [/POST .*exclusions/, async t => { await openCard(t); t.click('btnDetailToggleExclude'); }],
  'remove an exclusion of a host': [/DELETE .*exclusions/, async t => { t.excluded = true; await openCard(t); t.click('btnDetailToggleExclude'); }],
  'stop the monitoring of a host': [/enrollment/, async t => { await openCard(t); t.click('btnDetailUnenroll'); }],
  'save name and notes': [/meta/, async t => { await openCard(t); t.set('inputHostAlias', 'x'); t.set('inputHostNotes', 'y'); t.submit('formHostMeta'); }],
  'history 24 h': [/history\?window=24h/, async t => { await openCard(t); t.click('[data-window="24h"]'); }],
  'history 60 d': [/history\?window=1440h/, async t => { await openCard(t); t.click('[data-window="1440h"]'); }],
  'save the token': [/ticket|summary/, async t => { t.sent.length = 0; t.click('btnOpenAuth'); t.set('inputApiToken', 'secret'); t.submit('formAuth'); }],
};

const expected = require('./requests.expected.json');

for (const [name, [pattern, run]] of Object.entries(functions)) {
  ui(`request: ${name}`, async () => {
    const t = await open();
    await t.start();
    await run(t);
    await t.advance(150);
    const requests = t.sent.map(r => `${r.method} ${r.url}${r.auth ? ' [' + r.auth + ']' : ''}${r.body ? ' ' + r.body : ''}`)
      .filter(r => pattern.test(r.replace(/ \[Bearer [^\]]*\]/, '')));
    const got = [...new Set(requests)].sort();
    return [JSON.stringify(got) === JSON.stringify(expected[name]), JSON.stringify({ [name]: got })];
  });
}
