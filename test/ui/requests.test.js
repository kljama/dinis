// The requests to DINIS of the start, of the functions and of the automatic refresh of the
// dashboard. A change of the layout must not change them. The test compares all requests of one
// action, in their sequence: an extra, doubled, absent or changed request is a failure.
// Limits: the test sees only the requests of the SETTLE_MS after the start and after each
// action. Headers other than the API token are not compared. A function that has no entry here
// has no protection from such a change.
'use strict';

const { open, ui } = require('./harness');

// The dashboard sends the requests of a refresh 1000 ms after it schedules them. The test waits
// longer than that, but the total stays below the first automatic refresh, at 3000 ms.
const SETTLE_MS = 1200;

const hosts = t => t.go('hosts');
const subnets = t => t.go('subnets');
const settings = t => t.go('settings');
const openCard = async t => { await t.go('hosts'); t.click('#hostsGrid > *'); await t.advance(80); };
const subnetList = async t => { await t.go('subnets'); t.click('btnOpenCIDR'); await t.advance(30); };
const exclusions = async t => { await t.go('subnets'); t.click('btnOpenExclusions'); await t.advance(30); };
const withToken = { before: w => w.localStorage.setItem('dinis_api_token', 'secret') };
const noSummary = { before: (w, t) => { t.rule = url => url === '/api/summary' ? { status: 503 } : null; } };
const window_ = name => [openCard, t => t.click(`[data-window="${name}"]`)];
const searchFor = text => async t => { t.click('btnSearch'); t.type('searchInput', text); await t.advance(300); };
const result = i => t => t.doc.querySelectorAll('#searchList [role=option]')[i].click();
const oneSubnet = t => { t.w.location.hash = '#/explore/subnet/192.0.2.0%2F24'; };
const openSubnet = async t => { oneSubnet(t); await t.advance(80); };
// The dashboard refreshes each 3 s, and it sends the requests a short time later
const refresh = t => t.advance(4000);

// name: [what the user does first, the action that counts, options of open()]
const functions = {
  'open the page Hosts': [null, hosts],
  'open the page Subnets': [null, subnets],
  'open the page Settings': [null, settings],
  'go back to the page Overview': [hosts, t => t.go('overview')],
  'open the dialog Subnets': [subnets, t => t.click('btnOpenCIDR')],
  'open the dialog Exclusions': [subnets, t => t.click('btnOpenExclusions')],
  'run discovery': [subnets, t => t.click('btnRunDiscovery')],
  'add subnet': [subnetList, t => { t.set('inputCIDR', '198.51.100.0/28'); t.set('inputCIDRDesc', 'd'); t.set('inputCIDRInterval', '7'); t.id('checkIncludeNetBcast').checked = true; t.submit('formAddCIDR'); }],
  'edit subnet': [subnetList, t => { t.click('.btn-edit-cidr'); t.id('radioIntervalCustom').click(); t.set('editCIDRInterval', '9'); t.set('editCIDRDesc', 'n'); t.click('editCIDREnabled'); t.submit('formEditCIDR'); }],
  'edit by the interval badge': [subnets, t => { t.click('#matrixGridContainer .matrix-interval-badge[data-cidr="192.0.2.0/24"]'); t.submit('formEditCIDR'); }],
  'scan one subnet': [subnetList, t => t.click('.btn-scan-cidr')],
  'scan all subnets': [subnetList, t => t.click('btnCidrModalDiscoverAll')],
  'delete subnet': [subnetList, t => t.click('.btn-del-cidr')],
  'add exclusion': [exclusions, t => { t.set('inputExclRule', '192.0.2.8'); t.set('inputExclReason', 'r'); t.submit('formAddExclusion'); }],
  'delete exclusion': [exclusions, t => t.click('.btn-del-excl')],
  'save settings': [settings, t => { t.set('inputTimeout', '1500'); t.set('inputDiscoveryInterval', '60'); t.submit('formSettings'); }],
  'discard the changes of the settings': [async t => { await t.go('settings'); t.set('inputTimeout', '1500'); }, t => t.click('btnCancelSettings')],
  'export configuration': [settings, t => t.click('btnExportConfig')],
  'import configuration': [settings, t => t.file('inputImportConfig', '{"a":1}')],
  'export CSV': [hosts, t => t.click('btnExportHostsCSV')],
  'export CSV with a decimal comma': [hosts, t => t.click('btnExportHostsCSV'), { locale: 'de-DE' }],
  'import CSV': [hosts, t => t.file('inputImportHostsCSV', 'ip,alias,notes')],
  'search hosts': [hosts, async t => { t.set('hostSearchInput', 'ABC'); await t.advance(300); }],
  'clear the search': [async t => { await t.go('hosts'); t.set('hostSearchInput', 'ABC'); await t.advance(300); }, t => t.click('btnClearSearch')],
  'filter hosts': [hosts, t => t.click('[data-filter=down]')],
  'filter hosts that are up': [hosts, t => t.click('[data-filter=up]')],
  'filter excluded hosts': [hosts, t => t.click('[data-filter=excluded]')],
  'filter all hosts': [async t => { await t.go('hosts'); t.click('[data-filter=down]'); await t.advance(80); }, t => t.click('[data-filter=all]')],
  'sort hosts': [hosts, t => t.set('sortSelect', 'loss')],
  'next page': [hosts, t => t.click('btnNextPage')],
  'previous page': [async t => { await t.go('hosts'); t.click('btnNextPage'); await t.advance(80); }, t => t.click('btnPrevPage')],
  'open a host card': [hosts, t => t.click('#hostsGrid > *')],
  'open a host from the table': [async t => { await t.go('hosts'); t.click('btnViewTable'); }, t => t.click('.btn-tbl-inspect')],
  'open a host from the heatmap': [subnets, t => t.click('.matrix-cells-grid [data-ip="10.0.0.2"]')],
  'open a single host from the heatmap': [subnets, t => t.click('.matrix-single-host-view')],
  'open a host from the outlier table': [null, t => t.click('.btn-outlier-inspect')],
  'open a host from an outlier row': [null, t => t.click('#outliersTableBody tr')],
  'refresh the outlier table': [null, t => t.click('btnRefreshOutliers')],
  'try again after a fault': [null, t => { t.rule = null; t.click('btnRetry'); }, noSummary],
  'probe now': [openCard, t => t.click('btnDetailPingNow')],
  'exclude a host': [openCard, t => t.click('btnDetailToggleExclude')],
  'remove an exclusion of a host': [async t => { t.excluded = true; await openCard(t); }, t => t.click('btnDetailToggleExclude')],
  'remove the exclusion rule of a range': [async t => { t.rangeRule = '10.0.0.0/24'; await openCard(t); }, t => t.click('btnDetailToggleExclude')],
  'stop the monitoring of a host': [openCard, t => t.click('btnDetailUnenroll')],
  'save name and notes': [openCard, t => { t.set('inputHostAlias', 'x'); t.set('inputHostNotes', 'y'); t.submit('formHostMeta'); }],
  'history 1 h': window_('1h'),
  'history 24 h': window_('24h'),
  'history 7 d': window_('168h'),
  'history 30 d': window_('720h'),
  'history 60 d': window_('1440h'),
  'history live': [async t => { await openCard(t); t.click('[data-window="1h"]'); await t.advance(80); }, t => t.click('[data-window="realtime"]')],
  'save the token': [null, t => { t.click('btnOpenAuth'); t.set('inputApiToken', 'secret'); t.submit('formAuth'); }],
  'remove the token': [t => t.click('btnOpenAuth'), t => t.click('btnClearAuth'), withToken],
  'refresh of the page Overview': [null, refresh],
  'refresh of the page Hosts': [hosts, refresh],
  'refresh of the page Subnets': [subnets, refresh],
  'refresh of the page Settings': [settings, refresh],
  'refresh with an open host card': [openCard, refresh],
  'refresh after a lost event': [null, async t => { t.streams.at(-1).on.desync(); await t.advance(1000); }],
  'search subnets and hosts': [null, searchFor(' lab ')],
  'open a subnet from the search': [searchFor('lab'), result(0)],
  'open a host from the search': [searchFor('lab'), result(1)],
  'open the address of a subnet': [null, oneSubnet],
  'show all hosts after the hosts of one subnet': [openSubnet, t => t.click('#subnetFilter a')],
  'refresh of the hosts of one subnet': [openSubnet, refresh],
};

const expected = require('./requests.expected.json');

const line = r => `${r.method} ${r.url}${r.auth ? ' [' + r.auth + ']' : ''}${r.body ? ' ' + r.body : ''}`;
const compare = (name, got) => [JSON.stringify(got) === JSON.stringify(expected[name]), `GOT ${JSON.stringify(name)}: ${JSON.stringify(got)},`];
// The requests since the number "sent", then the event streams that opened since "streams"
const requests = (t, sent = 0, streams = 0) => [...t.sent.slice(sent).map(line), ...t.streams.slice(streams).map(s => `STREAM ${s.url}`)];

ui('request: the start of the dashboard', async () => {
  const t = await open(); await t.start(); await t.advance(SETTLE_MS);
  return compare('start', requests(t));
});

ui('request: the start with an API token', async () => {
  const t = await open(withToken); await t.start(); await t.advance(SETTLE_MS);
  return compare('start with a token', requests(t));
});

for (const [name, [first, action, options]] of Object.entries(functions)) {
  ui(`request: ${name}`, async () => {
    const t = await open(options);
    await t.start();
    if (first) await first(t);
    await t.advance(80);
    const sent = t.sent.length, streams = t.streams.length;
    await action(t);
    await t.advance(SETTLE_MS);
    return compare(name, requests(t, sent, streams));
  });
}

ui('request: each entry of the expected requests has a test', async () => {
  const names = [...Object.keys(functions), 'start', 'start with a token'].sort();
  const entries = Object.keys(expected).sort();
  return [JSON.stringify(names) === JSON.stringify(entries), `${entries.filter(n => !names.includes(n))} / ${names.filter(n => !entries.includes(n))}`];
});
