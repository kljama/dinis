/**
 * DINIS — Enterprise-Scale ICMP Network Monitor Web Application
 * Handles 20,000+ monitored endpoints with Subnet Heatmaps, Exception Queues,
 * Time-Series Rollups, and Virtualized Rendering.
 */

(function() {
  'use strict';

  // The four pages of the header. The hash of the URL selects one (#hosts).
  const PAGES = ['overview', 'hosts', 'subnets', 'settings'];

  // The theme follows the system. Settings can select light or dark; this browser keeps the
  // selection. The browser can refuse the storage, then the selection is for this page only.
  const THEME_KEY = 'dinis_theme';
  const THEMES = ['auto', 'light', 'dark'];

  function savedTheme() {
    try {
      const theme = localStorage.getItem(THEME_KEY);
      return THEMES.includes(theme) ? theme : 'auto';
    } catch (_) {
      return 'auto';
    }
  }

  function applyTheme(theme) {
    if (theme === 'auto') delete document.documentElement.dataset.theme;
    else document.documentElement.dataset.theme = theme;
  }

  applyTheme(savedTheme()); // before the first data, so the page does not change its colors later

  // The value of a color token of style.css, for the charts
  function cssColor(token) {
    return getComputedStyle(document.documentElement).getPropertyValue(token).trim();
  }

  // The shape of a status: 'up', 'down', 'excl' or 'pend'. Give only these values.
  function statusMark(kind) {
    return `<svg class="mk ${kind}" aria-hidden="true"><use href="#s-${kind}"></use></svg>`;
  }

  function statusKind(host) {
    if (host.isExcluded || host.status === 'EXCLUDED') return 'excl';
    if (host.status === 'DOWN') return 'down';
    if (host.status === 'UP') return 'up';
    return 'pend';
  }

  const STATUS_WORDS = { up: 'Up', down: 'Down', excl: 'Excluded', pend: 'Not probed' };

  function statusState(kind) {
    return `<span class="state ${kind}">${statusMark(kind)}${STATUS_WORDS[kind]}</span>`;
  }

  // Application State
  const state = {
    page: 'overview', // one of PAGES
    hosts: new Map(),      // IP -> Host object (current page / cache)
    subnetsMatrix: [],     // SubnetMatrixBlock[]
    // The subnets that a link of the overview shows: {down: true}, {cidr, name}, or null for all
    subnetFilter: null,
    summary: null,
    // Data of the overview
    fleet: null,           // answer of /api/fleet/history?window=7d
    fleetClock: 0,         // time of DINIS minus time of the browser, in ms
    trendWindow: '24h',    // '24h' or '7d'
    worstSubnets: null,    // subnets with a large outage, 5 or less
    subnetsDown: 0,        // number of subnets with DOWN hosts
    health: null,          // answer of /health
    discoveryStatus: {
      isScanning: false,
      lastRun: null,
      nextRun: null,
      lastDiscoveredCount: 0,
      subnetCapacity: 0,
      intervalMin: 240
    },
    cidrs: [],
    exclusions: [],
    settings: {
      intervalSec: 60.0,
      timeoutMs: 1000,
      failThreshold: 2,
      recoveryThreshold: 2,
      concurrency: 1000,
      discoveryIntervalMin: 240,
      autoDiscovery: true
    },
    // Explorer pagination & filters
    filter: 'all',
    search: '',
    sort: 'status',
    viewMode: 'grid',
    currentPage: 1,
    pageSize: 50,
    totalPages: 1,
    totalHostsCount: 0,

    // Detail modal & historical charts
    selectedHostIP: null,
    selectedHostData: null,
    chartWindow: 'realtime', // 'realtime', '1h', '24h', '168h', '720h', '1440h'
    historyLoad: { key: '', at: 0 }, // last history request of a long window (see loadHostHistory)
    historyPoints: [],

    sseConnected: false,

    // Unsaved edits in the host detail alias/notes form
    metaFormDirty: false,

    // Throttled render flag
    renderPending: false
  };

  // DOM Elements
  const el = {
    // Header
    liveStatusBadge: document.getElementById('liveStatusBadge'),
    liveStatusText: document.getElementById('liveStatusText'),
    loadErrorBanner: document.getElementById('loadErrorBanner'),
    loadErrorDesc: document.getElementById('loadErrorDesc'),
    btnRetry: document.getElementById('btnRetry'),
    btnRunDiscovery: document.getElementById('btnRunDiscovery'),
    btnDiscoveryText: document.getElementById('btnDiscoveryText'),
    // Overview
    pageOverview: document.getElementById('page-overview'),
    monitorProblem: document.getElementById('monitorProblem'),
    monitorLine: document.getElementById('monitorLine'),
    overviewEmpty: document.getElementById('overviewEmpty'),
    overviewData: document.getElementById('overviewData'),
    btnEmptyAddSubnet: document.getElementById('btnEmptyAddSubnet'),
    btnEmptyImport: document.getElementById('btnEmptyImport'),
    linkHealth: document.getElementById('linkHealth'),
    healthShare: document.getElementById('healthShare'),
    healthLabel: document.getElementById('healthLabel'),
    linkUp: document.getElementById('linkUp'),
    overviewUp: document.getElementById('overviewUp'),
    linkDown: document.getElementById('linkDown'),
    overviewDown: document.getElementById('overviewDown'),
    noneDown: document.getElementById('noneDown'),
    linkPending: document.getElementById('linkPending'),
    overviewPending: document.getElementById('overviewPending'),
    healthDelta: document.getElementById('healthDelta'),
    trendChart: document.getElementById('trendChart'),
    trendButtons: document.querySelectorAll('[data-trend]'),
    titleWorst: document.getElementById('titleWorst'),
    worstMissing: document.getElementById('worstMissing'),
    worstSubnets: document.getElementById('worstSubnets'),
    linkSubnetsDown: document.getElementById('linkSubnetsDown'),
    // Pages
    main: document.getElementById('main'),
    header: document.querySelector('.top'),
    navLinks: document.querySelectorAll('.nav a'),
    themeButtons: document.querySelectorAll('[data-theme-set]'),

    // View 1: Subnet Matrix
    matrixGridContainer: document.getElementById('matrixGridContainer'),
    matrixSubnetCount: document.getElementById('matrixSubnetCount'),
    subnetFilter: document.getElementById('subnetFilter'),
    subnetFilterText: document.getElementById('subnetFilterText'),
    btnShowAllSubnets: document.getElementById('btnShowAllSubnets'),

    // View 3: Explorer Toolbar & Controls
    hostSearchInput: document.getElementById('hostSearchInput'),
    btnClearSearch: document.getElementById('btnClearSearch'),
    filterChips: document.querySelectorAll('.filter-chips .chip'),
    countAll: document.getElementById('countAll'),
    countDown: document.getElementById('countDown'),
    countUp: document.getElementById('countUp'),
    countExcluded: document.getElementById('countExcluded'),
    countPending: document.getElementById('countPending'),
    sortSelect: document.getElementById('sortSelect'),
    btnViewGrid: document.getElementById('btnViewGrid'),
    btnViewTable: document.getElementById('btnViewTable'),
    hostsGrid: document.getElementById('hostsGrid'),
    hostsTableWrapper: document.getElementById('hostsTableWrapper'),
    hostsTableBody: document.getElementById('hostsTableBody'),
    emptyState: document.getElementById('emptyState'),
    emptyStateTitle: document.getElementById('emptyStateTitle'),
    emptyStateDesc: document.getElementById('emptyStateDesc'),

    // Pagination
    paginationBar: document.getElementById('paginationBar'),
    pageRangeStart: document.getElementById('pageRangeStart'),
    pageRangeEnd: document.getElementById('pageRangeEnd'),
    pageTotalCount: document.getElementById('pageTotalCount'),
    currentPageNum: document.getElementById('currentPageNum'),
    totalPageCount: document.getElementById('totalPageCount'),
    btnPrevPage: document.getElementById('btnPrevPage'),
    btnNextPage: document.getElementById('btnNextPage'),

    // Buttons of the Subnets page
    btnOpenCIDR: document.getElementById('btnOpenCIDR'),
    btnOpenExclusions: document.getElementById('btnOpenExclusions'),

    // CIDR Modal
    cidrModal: document.getElementById('cidrModal'),
    btnCloseCidrModal: document.getElementById('btnCloseCidrModal'),
    btnCidrModalDiscoverAll: document.getElementById('btnCidrModalDiscoverAll'),
    formAddCIDR: document.getElementById('formAddCIDR'),
    inputCIDR: document.getElementById('inputCIDR'),
    inputCIDRDesc: document.getElementById('inputCIDRDesc'),
    inputCIDRInterval: document.getElementById('inputCIDRInterval'),
    checkIncludeNetBcast: document.getElementById('checkIncludeNetBcast'),
    cidrFeedback: document.getElementById('cidrFeedback'),
    cidrTableBody: document.getElementById('cidrTableBody'),

    // Edit CIDR Modal
    editCidrModal: document.getElementById('editCidrModal'),
    btnCloseEditCidrModal: document.getElementById('btnCloseEditCidrModal'),
    formEditCIDR: document.getElementById('formEditCIDR'),
    editCIDRValue: document.getElementById('editCIDRValue'),
    editCIDRDesc: document.getElementById('editCIDRDesc'),
    radioIntervalDefault: document.getElementById('radioIntervalDefault'),
    radioIntervalCustom: document.getElementById('radioIntervalCustom'),
    editCustomIntervalWrapper: document.getElementById('editCustomIntervalWrapper'),
    editCIDRInterval: document.getElementById('editCIDRInterval'),
    spanGlobalDefaultLabel: document.getElementById('spanGlobalDefaultLabel'),
    editIntervalHint: document.getElementById('editIntervalHint'),
    editCIDREnabled: document.getElementById('editCIDREnabled'),
    editCIDRNetBcast: document.getElementById('editCIDRNetBcast'),
    btnCancelEditCIDR: document.getElementById('btnCancelEditCIDR'),
    btnSaveEditCIDR: document.getElementById('btnSaveEditCIDR'),

    // Exclusions Modal
    exclusionsModal: document.getElementById('exclusionsModal'),
    btnCloseExclusionsModal: document.getElementById('btnCloseExclusionsModal'),
    formAddExclusion: document.getElementById('formAddExclusion'),
    inputExclRule: document.getElementById('inputExclRule'),
    inputExclReason: document.getElementById('inputExclReason'),
    exclusionTableBody: document.getElementById('exclusionTableBody'),

    // Host Detail Modal
    hostDetailModal: document.getElementById('hostDetailModal'),
    btnCloseHostDetailModal: document.getElementById('btnCloseHostDetailModal'),
    detailStatusDot: document.getElementById('detailStatusDot'),
    detailHostIP: document.getElementById('detailHostIP'),
    detailHostAlias: document.getElementById('detailHostAlias'),
    detailChartTitle: document.getElementById('detailChartTitle'),
    detailCurrentRTT: document.getElementById('detailCurrentRTT'),
    detailSparklineCanvas: document.getElementById('detailSparklineCanvas'),
    detailWindowTabs: document.getElementById('detailWindowTabs'),
    detailMinRTT: document.getElementById('detailMinRTT'),
    detailAvgRTT: document.getElementById('detailAvgRTT'),
    detailP95RTT: document.getElementById('detailP95RTT'),
    detailP95Label: document.getElementById('detailP95Label'),
    detailJitterLabel: document.getElementById('detailJitterLabel'),
    detailMaxRTT: document.getElementById('detailMaxRTT'),
    detailLoss: document.getElementById('detailLoss'),
    detailJitter: document.getElementById('detailJitter'),
    detailPackets: document.getElementById('detailPackets'),
    detailLastSeen: document.getElementById('detailLastSeen'),
    detailDownSection: document.getElementById('detailDownSection'),
    detailDownSince: document.getElementById('detailDownSince'),
    detailDownReason: document.getElementById('detailDownReason'),
    btnDetailPingNow: document.getElementById('btnDetailPingNow'),
    btnDetailToggleExclude: document.getElementById('btnDetailToggleExclude'),
    btnDetailUnenroll: document.getElementById('btnDetailUnenroll'),
    detailExcludeText: document.getElementById('detailExcludeText'),
    formHostMeta: document.getElementById('formHostMeta'),
    inputHostAlias: document.getElementById('inputHostAlias'),
    inputHostNotes: document.getElementById('inputHostNotes'),
    btnSaveHostMeta: document.getElementById('btnSaveHostMeta'),

    // Settings page
    btnCancelSettings: document.getElementById('btnCancelSettings'),
    formSettings: document.getElementById('formSettings'),
    settingsFields: document.getElementById('settingsFields'),
    settingsUnsaved: document.getElementById('settingsUnsaved'),
    navUnsaved: document.getElementById('navUnsaved'),
    btnSaveSettings: document.getElementById('btnSaveSettings'),
    inputDiscoveryInterval: document.getElementById('inputDiscoveryInterval'),
    inputInterval: document.getElementById('inputInterval'),
    inputTimeout: document.getElementById('inputTimeout'),
    inputFailThreshold: document.getElementById('inputFailThreshold'),
    inputConfirmProbe: document.getElementById('inputConfirmProbe'),
    inputRecoveryThreshold: document.getElementById('inputRecoveryThreshold'),
    inputConcurrency: document.getElementById('inputConcurrency'),
    inputDownProbeInterval: document.getElementById('inputDownProbeInterval'),
    settingsSubnetsList: document.getElementById('settingsSubnetsList'),
    btnSettingsOpenSubnets: document.getElementById('btnSettingsOpenSubnets'),
    btnExportConfig: document.getElementById('btnExportConfig'),
    btnImportConfig: document.getElementById('btnImportConfig'),
    inputImportConfig: document.getElementById('inputImportConfig'),

    // Host CSV export and import (explorer)
    btnExportHostsCSV: document.getElementById('btnExportHostsCSV'),
    btnImportHostsCSV: document.getElementById('btnImportHostsCSV'),
    inputImportHostsCSV: document.getElementById('inputImportHostsCSV'),
    chartTab60d: document.getElementById('chartTab60d'),

    // Toast Container
    toastContainer: document.getElementById('toastContainer'),

    // Auth Modal
    btnOpenAuth: document.getElementById('btnOpenAuth'),
    modalAuth: document.getElementById('modalAuth'),
    btnCloseAuthModal: document.getElementById('btnCloseAuthModal'),
    btnClearAuth: document.getElementById('btnClearAuth'),
    formAuth: document.getElementById('formAuth'),
    inputApiToken: document.getElementById('inputApiToken')
  };

  // -------------------------------------------------------------
  // DIALOGS
  // -------------------------------------------------------------

  // The open dialogs, the top one last. Each has the element that gets the focus again.
  const openDialogs = [];
  const dialogElements = [el.cidrModal, el.editCidrModal, el.exclusionsModal, el.hostDetailModal, el.modalAuth];
  // Changes in a dialog that the user did not save: a field has a different value than the one
  // it had when DINIS filled or reset its form. The check looks at the fields at that moment,
  // so the order of the events does not matter. The values are not in attributes of the page,
  // because one of them is the API token.
  const filledValues = new WeakMap();
  const fieldsOf = element => element.querySelectorAll('input, textarea, select');
  const isBox = field => field.type === 'checkbox' || field.type === 'radio';
  const fieldValue = field => isBox(field) ? field.checked : field.value;
  // A field that DINIS did not fill has the value of the page
  const filledValue = field => filledValues.has(field) ? filledValues.get(field) : (isBox(field) ? field.defaultChecked : field.defaultValue);

  // Call this after DINIS fills or resets the fields of a form
  function rememberValues(form) {
    fieldsOf(form).forEach(field => filledValues.set(field, fieldValue(field)));
  }

  // A field that does not show does not count: for example, the number of an own interval
  // while the subnet uses the default interval
  function hasUnsavedText(modal) {
    return Array.from(fieldsOf(modal)).some(field => !inHiddenPart(field) && fieldValue(field) !== filledValue(field));
  }

  function discardText(modal) {
    fieldsOf(modal).forEach(field => {
      if (isBox(field)) field.checked = filledValue(field);
      else if (field.value !== filledValue(field)) field.value = filledValue(field);
    });
  }

  // A host card, a table row and a list entry get a new element at each refresh. The key finds
  // the new one.
  const FOCUS_KEYS = ['ip', 'cidr', 'rule'];

  function focusKey(element) {
    const item = element && element.closest && element.closest(FOCUS_KEYS.map(k => `[data-${k}]`).join());
    if (!item) return null;
    const container = item.parentElement && item.parentElement.closest('[id]');
    if (!container) return null;
    const attribute = FOCUS_KEYS.find(k => item.dataset[k] !== undefined);
    return { container: container.id, attribute, value: item.dataset[attribute], tag: element.tagName, classes: element.className };
  }

  function findByFocusKey(key) {
    const container = key && document.getElementById(key.container);
    if (!container) return null;
    const items = Array.from(container.querySelectorAll(`[data-${key.attribute}]`)).filter(i => i.dataset[key.attribute] === key.value);
    const same = e => e.tagName === key.tag && e.className === key.classes;
    for (const item of items) {
      if (same(item)) return item;
      const inner = Array.from(item.querySelectorAll('*')).find(same);
      if (inner) return inner;
    }
    return items[0] || null;
  }

  // Builds a list again and keeps the keyboard focus on the same item
  function keepFocus(container, render) {
    const focused = document.activeElement;
    const key = container.contains(focused) ? focusKey(focused) : null;
    render();
    if (key && !focused.isConnected) {
      const again = findByFocusKey(key);
      if (again) {
        again.focus({ preventScroll: true });
        return;
      }
      // The entry is gone. Do not focus a different entry: its button can delete it.
      const dialog = dialogElements.find(m => m.contains(container));
      (dialog ? dialog.querySelector('button') : el.main).focus({ preventScroll: true });
    }
  }

  // Only the top dialog can get the focus and clicks. The toasts stay usable.
  function updateInert() {
    const top = openDialogs.length ? openDialogs[openDialogs.length - 1].modal : null;
    [el.header, el.main, ...dialogElements].forEach(element => {
      element.toggleAttribute('inert', !!top && element !== top);
    });
  }

  function openModal(modal, focusTarget) {
    if (!openDialogs.some(d => d.modal === modal)) {
      const opener = document.activeElement;
      openDialogs.push({ modal, opener, key: focusKey(opener) });
    }
    modal.style.display = 'flex';
    hoveredMatrixEl = null; // the tooltip must not stay over the dialog
    hideMatrixTooltip();
    // A later dialog is over the earlier ones, whatever their order in the page
    modal.style.zIndex = 30 + openDialogs.length;
    updateInert();
    if (!modal.contains(document.activeElement) && focusTarget) focusTarget.focus();
  }

  function closeModal(modal) {
    const index = openDialogs.findIndex(d => d.modal === modal);
    modal.style.display = 'none';
    if (index < 0) return;
    const [closed] = openDialogs.splice(index, 1);
    // A dialog over the closed one was opened from it: it takes over its opener
    const over = openDialogs[index];
    if (over && modal.contains(over.opener)) {
      over.opener = closed.opener;
      over.key = closed.key;
    }
    updateInert();
    const active = document.activeElement;
    if (active && active !== document.body && !modal.contains(active)) return;
    const opener = closed.opener;
    const usable = opener && opener.isConnected && opener !== document.body && !opener.closest('[hidden], [inert]') && !inClosedDialog(opener);
    const target = usable ? opener : findByFocusKey(closed.key);
    if (target && !target.closest('[hidden], [inert]') && !inClosedDialog(target)) target.focus();
    else if (openDialogs.length) openDialogs[openDialogs.length - 1].modal.querySelector('button').focus();
    else el.main.focus();
  }

  function inClosedDialog(element) {
    return dialogElements.some(m => m.contains(element) && !openDialogs.some(d => d.modal === m));
  }

  const dialogClosers = new Map([
    [el.cidrModal, () => closeCIDRModal()],
    [el.editCidrModal, () => closeEditCIDRModal()],
    [el.exclusionsModal, () => closeExclusionsModal()],
    [el.hostDetailModal, () => closeHostDetailModal()],
    [el.modalAuth, () => closeAuthModal()]
  ]);

  function closeTopDialog() {
    if (openDialogs.length) dialogClosers.get(openDialogs[openDialogs.length - 1].modal)();
  }

  // Create single floating tooltip for the Subnet Matrix
  const matrixTooltip = document.createElement('div');
  matrixTooltip.className = 'matrix-floating-tooltip';
  matrixTooltip.style.display = 'none';
  document.body.appendChild(matrixTooltip);

  // Latest matrix cell data by IP. Cells only carry a data-ip attribute; hover and click
  // handlers are delegated to the matrix container and always read the current data here.
  const matrixCellsByIP = new Map();
  let hoveredMatrixEl = null;

  // Initialize Application
  async function init() {
    setupEventListeners();
    updateHistoryTabs();
    showPage(pageFromHash()); // loadAll() gets its data
    showThemeSelection();

    // Refresh the visible view as soon as a backgrounded tab becomes visible again
    document.addEventListener('visibilitychange', () => {
      if (!document.hidden) {
        scheduleRefresh('summary', ...currentViewKinds(), ...failedKinds());
      }
    });

    // Periodic auto-sync (every 3 seconds) of the active view only, paused while the tab is hidden.
    // The summary comes over SSE. While SSE is down, it is polled.
    // Data that did not load is requested again until it loads.
    setInterval(() => {
      if (document.hidden) return;
      const kinds = [...currentViewKinds(), ...failedKinds()];
      if (!state.sseConnected) kinds.push('summary');
      scheduleRefresh(...kinds);
      if (state.selectedHostIP && el.hostDetailModal && el.hostDetailModal.style.display !== 'none') {
        const requestedIP = state.selectedHostIP;
        apiFetch(`/api/hosts/${requestedIP}`).then(async res => {
          if (res.ok && state.selectedHostIP === requestedIP && el.hostDetailModal.style.display !== 'none') {
            const h = await res.json();
            if (state.selectedHostIP !== requestedIP) return;
            state.selectedHostData = h;
            populateHostDetailModal(h);
          } else if (state.selectedHostIP === requestedIP) {
            showHostNotCurrent(await errorText(res));
          }
        }).catch(e => {
          if (state.selectedHostIP === requestedIP) showHostNotCurrent(e.message);
        });
      }
    }, 3000);

    // After the start of the refresh: one slow answer must not stop the refresh of the other data
    connectSSE();
    await loadAll();
  }

  // Coalesced data refresh. SSE events and polling request refreshes by kind; requests are
  // batched into at most one round per second, and a fetch never overlaps itself. Without
  // this, every host state change triggered several full-snapshot fetches,
  // flooding the server during mass outages.
  const REFRESH_INTERVAL_MS = 1000;
  const refreshFetchers = {
    summary: () => fetchSummary(),
    matrix: () => fetchSubnetsMatrix(),
    worst: () => fetchWorstSubnets(),
    netsDown: () => fetchSubnetsDown(),
    health: () => fetchHealth(),
    fleet: () => fetchFleet(),
    hosts: () => fetchHosts(state.currentPage),
    settings: () => fetchSettings(),
    discovery: () => fetchDiscoveryStatus(),
    cidrs: () => fetchCIDRs(),
    exclusions: () => fetchExclusions()
  };
  const pendingRefresh = new Set();
  const inFlightRefresh = new Set();
  let refreshTimer = null;

  function scheduleRefresh(...kinds) {
    kinds.forEach(kind => {
      if (kind && refreshFetchers[kind]) pendingRefresh.add(kind);
    });
    if (pendingRefresh.size > 0 && !refreshTimer) {
      refreshTimer = setTimeout(flushRefresh, REFRESH_INTERVAL_MS);
    }
  }

  function flushRefresh() {
    refreshTimer = null;
    const kinds = Array.from(pendingRefresh);
    pendingRefresh.clear();
    kinds.forEach(kind => {
      if (inFlightRefresh.has(kind)) {
        // Still loading from the previous round; retry in the next one
        pendingRefresh.add(kind);
        return;
      }
      inFlightRefresh.add(kind);
      Promise.resolve(refreshFetchers[kind]()).finally(() => inFlightRefresh.delete(kind));
    });
    if (pendingRefresh.size > 0 && !refreshTimer) {
      refreshTimer = setTimeout(flushRefresh, REFRESH_INTERVAL_MS);
    }
  }

  // The data of the page that is open, which the periodic refresh gets
  function currentViewKinds() {
    const overview = ['worst', 'netsDown', 'health'];
    // A new sample comes each 5 minutes, and the answer has all samples of 7 days
    if (Date.now() - fleetRequestedAt >= FLEET_REFRESH_MS) overview.push('fleet');
    return {
      overview,
      hosts: ['hosts'],
      subnets: ['matrix'],
      settings: ['settings'] // so the form shows the changes of other users
    }[state.page];
  }

  // -------------------------------------------------------------
  // PAGES
  // -------------------------------------------------------------

  function pageFromHash() {
    const name = location.hash.slice(1);
    return PAGES.includes(name) ? name : 'overview';
  }

  function showPage(name) {
    state.page = name;
    PAGES.forEach(page => { document.getElementById(`page-${page}`).hidden = page !== name; });
    el.navLinks.forEach(link => {
      if (link.getAttribute('href') === `#${name}`) link.setAttribute('aria-current', 'page');
      else link.removeAttribute('aria-current');
    });
    document.title = `DINIS · ${name[0].toUpperCase()}${name.slice(1)}`;
    // The filter of a link of the overview is for one visit of the page
    if (name !== 'subnets' && state.subnetFilter) showSubnets(null);
    // The chart takes the width of the page, and a hidden page has no width
    if (name === 'overview') renderOverview();
  }

  // The hash changed: a link, or Back and Forward of the browser
  function route() {
    const name = pageFromHash();
    if (name === state.page) return;
    // Dialogs are for the page that the user leaves. The token dialog is for all pages.
    const dialogs = openDialogs.map(d => d.modal).filter(m => m !== el.modalAuth);
    if (dialogs.some(hasUnsavedText)) {
      if (!confirm('You did not save the changes in the dialog. If you go to a different page, the dashboard discards them. Do you want to continue?')) {
        history.pushState(null, '', `#${state.page}`); // stay on the page, without "hashchange"
        return;
      }
      dialogs.forEach(discardText); // some dialogs keep their fields when they close
    }
    dialogs.reverse().forEach(m => dialogClosers.get(m)());
    hoveredMatrixEl = null;
    hideMatrixTooltip();
    showPage(name);
    document.documentElement.scrollTop = 0;

    if (name === 'overview') fetchOverview();
    else if (name === 'hosts') fetchHosts(state.currentPage);
    else if (name === 'subnets') fetchSubnetsMatrix();
    else loadSettingsForm();
  }

  function showThemeSelection() {
    const theme = document.documentElement.dataset.theme || 'auto';
    el.themeButtons.forEach(button => button.setAttribute('aria-pressed', String(button.dataset.themeSet === theme)));
  }

  function selectTheme(theme) {
    try {
      if (theme === 'auto') localStorage.removeItem(THEME_KEY);
      else localStorage.setItem(THEME_KEY, theme);
    } catch (_) { /* the selection is for this page only */ }
    applyTheme(theme);
    showThemeSelection();
    redrawCharts();
  }

  // A canvas keeps its colors, so a change of the theme draws the charts again
  function redrawCharts() {
    renderHosts();
    if (!state.selectedHostIP || !state.selectedHostData) return;
    if (state.chartWindow === 'realtime') loadHostHistory(state.selectedHostIP, 'realtime');
    else if (state.historyPoints.length) {
      drawHistoricalChart(el.detailSparklineCanvas, state.historyPoints, CHART_WINDOWS[state.chartWindow].ms);
    }
  }

  // Event Listeners
  function setupEventListeners() {
    window.addEventListener('hashchange', route);
    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && openDialogs.length) {
        e.preventDefault();
        closeTopDialog();
      }
    });

    el.themeButtons.forEach(button => button.addEventListener('click', () => selectTheme(button.dataset.themeSet)));
    if (window.matchMedia) {
      const dark = window.matchMedia('(prefers-color-scheme: dark)');
      if (dark.addEventListener) dark.addEventListener('change', redrawCharts);
    }

    // The notice "Not up to date": do not wait for the next refresh
    el.btnRetry.addEventListener('click', () => {
      failedKinds().forEach(kind => scheduleRefresh(kind));
      flushRefresh();
      if (!state.sseConnected) connectSSE();
    });

    // Subnet matrix: delegated hover and click handling (see matrixCellsByIP)
    el.matrixGridContainer.addEventListener('keydown', activateOnKey);
    el.matrixGridContainer.addEventListener('click', (e) => {
      const badge = e.target.closest('.matrix-interval-badge');
      if (badge) {
        openEditCIDRModal(badge.dataset.cidr);
        return;
      }
      const target = e.target.closest('[data-ip]');
      if (target && el.matrixGridContainer.contains(target)) {
        openHostDetailModal(target.dataset.ip);
      }
    });
    el.matrixGridContainer.addEventListener('mouseover', (e) => {
      const target = e.target.closest('[data-ip]');
      if (target === hoveredMatrixEl) return;
      hoveredMatrixEl = target;
      if (target) {
        showMatrixTooltip(target);
      } else {
        hideMatrixTooltip();
      }
    });
    el.matrixGridContainer.addEventListener('mouseleave', () => {
      hoveredMatrixEl = null;
      hideMatrixTooltip();
    });

    // The links of the overview and the filter that they set
    setupOverviewListeners();

    // Explorer Pagination
    el.btnPrevPage.addEventListener('click', () => {
      if (state.currentPage > 1) {
        fetchHosts(state.currentPage - 1);
      }
    });
    el.btnNextPage.addEventListener('click', () => {
      if (state.currentPage < state.totalPages) {
        fetchHosts(state.currentPage + 1);
      }
    });

    // Explorer Search with 200ms debounce
    let searchDebounceTimer = null;
    el.hostSearchInput.addEventListener('input', (e) => {
      state.search = e.target.value.trim().toLowerCase();
      el.btnClearSearch.style.display = state.search ? 'block' : 'none';
      clearTimeout(searchDebounceTimer);
      searchDebounceTimer = setTimeout(() => {
        state.currentPage = 1;
        fetchHosts(1);
      }, 200);
    });

    el.btnClearSearch.addEventListener('click', () => {
      el.hostSearchInput.value = '';
      state.search = '';
      el.btnClearSearch.style.display = 'none';
      state.currentPage = 1;
      fetchHosts(1);
    });

    // Filter Chips
    el.filterChips.forEach(chip => {
      chip.addEventListener('click', () => {
        el.filterChips.forEach(c => setSelected(c, c === chip));
        state.filter = chip.dataset.filter;
        state.currentPage = 1;
        fetchHosts(1);
      });
    });

    // Sort Dropdown
    el.sortSelect.addEventListener('change', (e) => {
      state.sort = e.target.value;
      state.currentPage = 1;
      fetchHosts(1);
    });

    // View Grid / Table Toggle
    el.btnViewGrid.addEventListener('click', () => {
      state.viewMode = 'grid';
      setSelected(el.btnViewGrid, true);
      setSelected(el.btnViewTable, false);
      renderHosts();
    });

    el.btnViewTable.addEventListener('click', () => {
      state.viewMode = 'table';
      setSelected(el.btnViewTable, true);
      setSelected(el.btnViewGrid, false);
      renderHosts();
    });

    // Discovery Button
    el.btnRunDiscovery.addEventListener('click', () => triggerDiscovery());

    // CIDR Modal
    el.btnOpenCIDR.addEventListener('click', openCIDRModal);
    el.btnCloseCidrModal.addEventListener('click', closeCIDRModal);
    el.formAddCIDR.addEventListener('submit', handleAddCIDR);
    el.btnCidrModalDiscoverAll.addEventListener('click', () => {
      closeCIDRModal();
      triggerDiscovery();
    });

    // Edit Subnet Modal
    if (el.btnCloseEditCidrModal) el.btnCloseEditCidrModal.addEventListener('click', closeEditCIDRModal);
    if (el.btnCancelEditCIDR) el.btnCancelEditCIDR.addEventListener('click', closeEditCIDRModal);
    if (el.formEditCIDR) el.formEditCIDR.addEventListener('submit', handleSaveEditCIDR);
    if (el.radioIntervalDefault) {
      el.radioIntervalDefault.addEventListener('change', () => {
        if (el.radioIntervalDefault.checked) {
          if (el.editCustomIntervalWrapper) el.editCustomIntervalWrapper.style.display = 'none';
          const defaultSec = state.settings.intervalSec || 60;
          if (el.editIntervalHint) el.editIntervalHint.textContent = `Uses the default interval of ${defaultSec} seconds from Settings.`;
        }
      });
    }
    if (el.radioIntervalCustom) {
      el.radioIntervalCustom.addEventListener('change', () => {
        if (el.radioIntervalCustom.checked) {
          if (el.editCustomIntervalWrapper) el.editCustomIntervalWrapper.style.display = 'block';
          if (el.editCIDRInterval && !el.editCIDRInterval.value) {
            el.editCIDRInterval.value = (state.settings.intervalSec || 60);
          }
          if (el.editIntervalHint) el.editIntervalHint.textContent = 'DINIS sends probes to this subnet at its own interval.';
          if (el.editCIDRInterval) el.editCIDRInterval.focus();
        }
      });
    }
    el.btnSettingsOpenSubnets.addEventListener('click', openCIDRModal);

    // Exclusions Modal
    el.btnOpenExclusions.addEventListener('click', openExclusionsModal);
    el.btnCloseExclusionsModal.addEventListener('click', closeExclusionsModal);
    el.formAddExclusion.addEventListener('submit', handleAddExclusion);

    // Settings page
    el.btnCancelSettings.addEventListener('click', async () => {
      if (savingSettings) return; // the request is gone, and its answer fills the form
      discardSettingsChanges();
      await loadSettingsForm();
      // The button was disabled during the load, so it lost the focus
      if (state.page === 'settings' && document.activeElement === document.body) el.btnCancelSettings.focus();
    });
    el.formSettings.addEventListener('submit', handleSaveSettings);
    el.formSettings.addEventListener('input', showUnsavedSettings);
    el.formSettings.addEventListener('change', showUnsavedSettings);
    // Before a reload or a close of the page, and before the browser leaves the dashboard
    // (for example with Back on the first entry of the history), the browser asks
    window.addEventListener('beforeunload', (e) => {
      if (changedSettings().length === 0 && !openDialogs.some(d => hasUnsavedText(d.modal))) return;
      e.preventDefault();
      e.returnValue = '';
    });

    // Configuration file and host CSV
    if (el.btnExportConfig) el.btnExportConfig.addEventListener('click', () => downloadFromAPI('/api/config', 'dinis-config.json'));
    if (el.btnImportConfig) el.btnImportConfig.addEventListener('click', () => el.inputImportConfig.click());
    if (el.inputImportConfig) el.inputImportConfig.addEventListener('change', handleImportConfig);
    if (el.btnExportHostsCSV) {
      el.btnExportHostsCSV.addEventListener('click', () => {
        // Excel with a comma as decimal separator (for example German) expects semicolons
        const delimiter = (1.5).toLocaleString().includes(',') ? 'semicolon' : 'comma';
        downloadFromAPI(`/api/hosts/export?delimiter=${delimiter}`, 'dinis-hosts.csv');
      });
    }
    if (el.btnImportHostsCSV) el.btnImportHostsCSV.addEventListener('click', () => el.inputImportHostsCSV.click());
    if (el.inputImportHostsCSV) el.inputImportHostsCSV.addEventListener('change', handleImportHostsCSV);

    // Host Detail Modal
    el.btnCloseHostDetailModal.addEventListener('click', closeHostDetailModal);
    el.formHostMeta.addEventListener('submit', handleSaveHostMeta);
    el.inputHostAlias.addEventListener('input', () => { state.metaFormDirty = true; });
    el.inputHostNotes.addEventListener('input', () => { state.metaFormDirty = true; });
    el.btnDetailPingNow.addEventListener('click', handleDetailManualPing);
    el.btnDetailToggleExclude.addEventListener('click', handleDetailToggleExclude);
    el.btnDetailUnenroll.addEventListener('click', handleDetailUnenroll);
    // Historical Time Window Selector Tabs
    if (el.detailWindowTabs) {
      el.detailWindowTabs.querySelectorAll('.chart-tab').forEach(tab => {
        tab.addEventListener('click', () => {
          el.detailWindowTabs.querySelectorAll('.chart-tab').forEach(t => setSelected(t, t === tab));
          state.chartWindow = tab.dataset.window;
          state.historyLoad = { key: '', at: 0 };
          showWindowStats({ p95: null, jitter: null }, state.chartWindow);
          loadHostHistory(state.selectedHostIP, state.chartWindow);
        });
      });
    }

    // Auth Modal
    if (el.btnOpenAuth) el.btnOpenAuth.addEventListener('click', openAuthModal);
    if (el.btnCloseAuthModal) el.btnCloseAuthModal.addEventListener('click', closeAuthModal);
    if (el.btnClearAuth) {
      el.btnClearAuth.addEventListener('click', () => {
        setAPIToken('');
        if (el.inputApiToken) el.inputApiToken.value = '';
        closeAuthModal();
        showToast('API token cleared', 'info');
        connectSSE();
        loadAll();
      });
    }
    if (el.formAuth) {
      el.formAuth.addEventListener('submit', (e) => {
        e.preventDefault();
        const t = el.inputApiToken ? el.inputApiToken.value.trim() : '';
        setAPIToken(t);
        closeAuthModal();
        showToast('API token saved', 'success');
        connectSSE();
        loadAll();
      });
    }
  }

  let currentSSE = null;
  let sseReconnectTimer = null;
  let sseGeneration = 0;

  // The selected button of a group
  function setSelected(button, selected) {
    button.classList.toggle('active', selected);
    button.setAttribute('aria-pressed', String(selected));
  }

  function markSSEDisconnected() {
    state.sseConnected = false;
    // Quiet while all is well: the line shows only without the event stream
    el.liveStatusBadge.hidden = false;
    el.liveStatusText.textContent = 'No live events. DINIS connects again.';
    if (!sseReconnectTimer) {
      sseReconnectTimer = setTimeout(() => {
        sseReconnectTimer = null;
        connectSSE();
      }, 3000);
    }
  }

  // EventSource cannot send headers, so with an API token configured the stream is
  // opened with a short-lived single-use ticket instead of putting the token in the URL.
  async function fetchStreamTicket(token) {
    const res = await fetch('/api/stream/ticket', {
      method: 'POST',
      headers: { 'Authorization': `Bearer ${token}` }
    });
    if (!res.ok) throw new Error(`ticket request failed (${res.status})`);
    const data = await res.json();
    return data.ticket;
  }

  // SSE Stream Connection
  async function connectSSE() {
    const generation = ++sseGeneration;
    if (currentSSE) {
      currentSSE.close();
      currentSSE = null;
    }
    if (sseReconnectTimer) {
      clearTimeout(sseReconnectTimer);
      sseReconnectTimer = null;
    }
    let sseUrl = '/api/stream';
    const token = getAPIToken();
    if (token) {
      try {
        const ticket = await fetchStreamTicket(token);
        sseUrl += `?ticket=${encodeURIComponent(ticket)}`;
      } catch (err) {
        console.warn('SSE ticket error:', err);
        if (generation === sseGeneration) markSSEDisconnected();
        return;
      }
    }
    // A newer connectSSE() call superseded this one while the ticket was in flight
    if (generation !== sseGeneration) return;

    const sse = new EventSource(sseUrl);
    currentSSE = sse;

    sse.onopen = () => {
      state.sseConnected = true;
      el.liveStatusBadge.hidden = true;
      el.liveStatusText.textContent = '';
    };

    sse.onerror = () => {
      // The browser's own auto-reconnect would reuse the spent ticket; reconnect ourselves
      if (token) sse.close();
      markSSEDisconnected();
    };

    sse.addEventListener('desync', () => {
      console.warn('SSE desync event received, performing full state refresh');
      scheduleRefresh('summary', ...currentViewKinds());
    });

    sse.addEventListener('summary_update', (e) => {
      try {
        state.summary = JSON.parse(e.data);
        markLoaded('summary');
        renderKPIs();
      } catch (err) {
        console.error('Failed to parse summary_update:', err);
      }
    });

    sse.addEventListener('host_state_change', (e) => {
      try {
        const payload = JSON.parse(e.data);
        const host = payload.host;

        // Update local map if present
        if (state.hosts.has(host.ip)) {
          state.hosts.set(host.ip, host);
        }

        scheduleRender();
        // Summary arrives via summary_update; refetch the rest at most once per second
        if (state.page === 'subnets') {
          scheduleRefresh('matrix');
        }

        // The overview has only counts of the fleet, so it shows no message with a host
        if (state.page === 'overview') return;
        if (payload.newStatus === 'DOWN') {
          showToast(`Host ${host.ip} (${host.alias || host.cidr}) is DOWN!`, 'error');
        } else if (payload.oldStatus === 'DOWN' && payload.newStatus === 'UP') {
          showToast(`Host ${host.ip} has recovered (UP).`, 'success');
        }
      } catch (err) {
        console.error('Failed to parse host_state_change:', err);
      }
    });

    sse.addEventListener('discovery_started', () => {
      state.discoveryStatus.isScanning = true;
      updateDiscoveryUI();
      showToast('The discovery sweep started', 'info');
    });

    sse.addEventListener('discovery_completed', (e) => {
      try {
        const payload = JSON.parse(e.data);
        state.discoveryStatus = payload.status;
        updateDiscoveryUI();
        showToast(`The discovery sweep is complete. Hosts that reply: ${payload.discoveredOnline}.`, 'success');
        scheduleRefresh('matrix', 'hosts');
        fetchCIDRs();
      } catch (err) {
        console.error('Failed to parse discovery_completed:', err);
      }
    });
  }

  // Throttled RAF render trigger
  function scheduleRender() {
    if (state.renderPending) return;
    state.renderPending = true;
    requestAnimationFrame(() => {
      state.renderPending = false;
      renderKPIs();
      if (state.page === 'hosts') {
        renderHosts();
      }
    });
  }

  // Authentication Helpers & Fetch Wrapper
  // The token comes only from the token dialog. Do not read it from the URL of the page: the
  // request for the page then has the token, and a proxy can write it to its access log.
  function getAPIToken() {
    return localStorage.getItem('dinis_api_token') || '';
  }

  function setAPIToken(token) {
    if (token) {
      localStorage.setItem('dinis_api_token', token.trim());
    } else {
      localStorage.removeItem('dinis_api_token');
    }
  }

  function openAuthModal() {
    if (el.inputApiToken) {
      el.inputApiToken.value = getAPIToken();
      rememberValues(el.formAuth);
    }
    openModal(el.modalAuth, el.inputApiToken);
  }

  function closeAuthModal() {
    closeModal(el.modalAuth);
  }

  async function apiFetch(url, options = {}) {
    options = options || {};
    options.headers = options.headers || {};
    const token = getAPIToken();
    if (token) {
      if (options.headers instanceof Headers) {
        options.headers.set('Authorization', `Bearer ${token}`);
      } else {
        options.headers['Authorization'] = `Bearer ${token}`;
      }
    }

    const res = await fetch(url, options);
    // While the dialog is open, do not replace the text that the user enters
    if (res.status === 401 && (!el.modalAuth || el.modalAuth.style.display !== 'flex')) {
      openAuthModal();
      showToast('Authentication required (401 Unauthorized)', 'error');
    }
    return res;
  }

  // -------------------------------------------------------------
  // DATA OF THE PAGE
  // -------------------------------------------------------------

  // Each kind of data that the page loads. "render" shows it again when a request fails: a list
  // without data must not say that all hosts are online.
  function newDataKind(label, render, options) {
    return { label, render, request: 0, latest: null, loadedAt: 0, error: '', ...options };
  }

  const dataKinds = {
    summary: newDataKind('summary', () => renderKPIs()),
    matrix: newDataKind('subnet heatmap', () => renderSubnetMatrix()),
    worst: newDataKind('subnets to look at', () => renderOverview()),
    netsDown: newDataKind('subnets with hosts down', () => renderOverview()),
    // /health answers 503 with its report if the monitoring does not work
    health: newDataKind('health report', () => renderOverview(), { reportStatus: 503 }),
    fleet: newDataKind('fleet history', () => renderOverview()),
    hosts: newDataKind('hosts', () => renderHosts()),
    // The form keeps its values if this fails: Save sends only the changed fields
    settings: newDataKind('settings', () => {}),
    discovery: newDataKind('discovery', () => {}),
    cidrs: newDataKind('subnets', () => { renderCIDRTable(); renderSettingsSubnetsList(); }),
    exclusions: newDataKind('exclusions', () => renderExclusionTable())
  };

  // Loads one kind of data and gives it to "apply". If this fails, the page keeps the old data
  // and shows the error, and the periodic refresh tries again. An answer that comes after a newer
  // request of the same kind started is ignored: it can have an older search or page. The result
  // is true if the newest request worked.
  function loadData(kind, url, apply) {
    const load = dataKinds[kind];
    load.latest = requestData(kind, url, apply);
    return load.latest;
  }

  async function requestData(kind, url, apply) {
    const load = dataKinds[kind];
    const request = ++load.request;
    let data = null;
    let error = '';
    let response = null;
    try {
      // Without a time limit, a request that hangs stops the refresh of its kind of data
      const res = await apiFetch(url, { signal: AbortSignal.timeout(60000) });
      response = res;
      if (!res.ok && res.status !== load.reportStatus) {
        error = await errorText(res);
      } else {
        data = await res.json().catch(() => { error = 'the answer is not valid'; });
      }
    } catch (e) {
      error = 'no answer from DINIS';
    }
    if (request !== load.request) return load.latest;

    if (!error) {
      markLoaded(kind);
      try {
        apply(data, response);
      } catch (e) {
        console.error(`Failed to show ${load.label}:`, e);
        error = 'the page cannot show the answer';
      }
    }
    if (error) {
      load.error = error;
      renderLoadErrors();
      load.render();
    }
    return !error;
  }

  function markLoaded(kind) {
    const load = dataKinds[kind];
    const hadError = load.error !== '';
    load.error = '';
    load.loadedAt = Date.now();
    if (hadError) renderLoadErrors();
  }

  function failedKinds() {
    return Object.keys(dataKinds).filter(kind => dataKinds[kind].error);
  }

  // An empty list has a meaning (for example "no large outage") only if the last request worked. If
  // not, this gives the text to show in its place.
  function missingDataText(kind) {
    const load = dataKinds[kind];
    if (load.error) return `Not available: ${load.error}`;
    return load.loadedAt ? '' : 'Loading...';
  }

  function renderLoadErrors() {
    const failed = failedKinds().map(kind => dataKinds[kind]);
    el.loadErrorBanner.style.display = failed.length > 0 ? 'flex' : 'none';
    if (failed.length === 0) return;

    const labels = new Map(); // error -> labels
    failed.forEach(load => labels.set(load.error, [...(labels.get(load.error) || []), load.label]));
    const reasons = Array.from(labels, ([error, list]) => `${list.join(', ')} (${error})`).join('; ');

    const oldest = Math.min(...failed.map(load => load.loadedAt));
    const since = oldest ? `Not up to date since ${new Date(oldest).toLocaleTimeString()}.` : 'Not up to date. Some data did not load.';
    const text = `${since} Not loaded: ${reasons}. The page tries again.`;
    // The notice is a live region: the same text again can be read again
    if (el.loadErrorDesc.textContent !== text) el.loadErrorDesc.textContent = text;
  }

  // Loads all data of the page: at the start, and after a change of the API token
  async function loadAll() {
    await Promise.all([
      fetchSettings(),
      fetchDiscoveryStatus(),
      fetchCIDRs(),
      fetchExclusions(),
      fetchSummary(),
      fetchSubnetsMatrix(),
      fetchOverview(),
      fetchHosts(1)
    ]);
    renderAll(); // some parts show two kinds of data
  }

  function fetchSummary() {
    return loadData('summary', '/api/summary', data => {
      state.summary = data;
      renderKPIs();
    });
  }

  // The data of the overview. The summary has its own request and the event stream.
  function fetchOverview() {
    return Promise.all([fetchWorstSubnets(), fetchSubnetsDown(), fetchHealth(), fetchFleet()]);
  }

  // The server selects the subnets with a large outage: at least 3 hosts down and at least
  // 10 % of the subnet down. Many small subnets with one host down can be at the top of the
  // order "worst", so the dashboard cannot do this with a page of all subnets.
  function fetchWorstSubnets() {
    return loadData('worst', '/api/subnets?minDown=3&minDownPercent=10&sort=worst&limit=5', data => {
      state.worstSubnets = data.subnets.slice(0, 5);
      renderOverview();
    });
  }

  function fetchSubnetsDown() {
    return loadData('netsDown', '/api/subnets?down=true&limit=1', data => {
      state.subnetsDown = data.total;
      renderOverview();
    });
  }

  function fetchHealth() {
    return loadData('health', '/health', report => {
      if (!report.probing) throw new Error('no health report');
      state.health = report;
      renderOverview();
    });
  }

  // The answer for 7 days is also good for 24 hours
  const FLEET_REFRESH_MS = 60000;
  let fleetRequestedAt = 0;

  function fetchFleet() {
    fleetRequestedAt = Date.now();
    return loadData('fleet', '/api/fleet/history?window=7d', (data, response) => {
      if (!Array.isArray(data.samples)) throw new Error('no samples');
      state.fleet = data;
      // The samples have the time of DINIS. The clock of the browser can be wrong.
      const date = Date.parse(response.headers.get('Date') || '');
      state.fleetClock = date ? date - Date.now() : 0;
      renderOverview();
    });
  }

  // -------------------------------------------------------------
  // OVERVIEW: only counts of the fleet
  // -------------------------------------------------------------

  const DAY_MS = 24 * 60 * 60 * 1000;
  const TREND_WINDOWS = {
    '24h': { ms: DAY_MS, name: 'the last 24 hours' },
    '7d': { ms: 7 * DAY_MS, name: 'the last 7 days' }
  };

  function setupOverviewListeners() {
    // A link opens a page with a filter. With a modifier key, the browser opens a new tab,
    // and the filter of this tab does not change.
    const onLink = (link, set) => link.addEventListener('click', e => {
      if (e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
      set(e);
      el.main.focus({ preventScroll: true }); // the link goes out of view
    });
    onLink(el.linkHealth, () => showHosts('all', 'status'));
    onLink(el.linkUp, () => showHosts('up', 'status'));
    onLink(el.linkDown, () => showHosts('down', 'downsince-desc'));
    onLink(el.linkPending, () => showHosts('pending', 'status'));
    onLink(el.linkSubnetsDown, () => showSubnets({ down: true }));
    el.worstSubnets.addEventListener('click', e => {
      const row = e.target.closest('a[data-cidr]');
      if (!row || e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
      showSubnets({ cidr: row.dataset.cidr, name: row.dataset.name });
      el.main.focus({ preventScroll: true });
    });
    el.btnShowAllSubnets.addEventListener('click', () => {
      showSubnets(null);
      el.main.focus({ preventScroll: true }); // the button goes out of view
    });

    el.trendButtons.forEach(button => button.addEventListener('click', () => {
      state.trendWindow = button.dataset.trend;
      el.trendButtons.forEach(b => setSelected(b, b === button));
      renderTrend();
    }));
    window.addEventListener('resize', () => renderTrend());

    el.btnEmptyAddSubnet.addEventListener('click', openCIDRModal);
    el.btnEmptyImport.addEventListener('click', () => el.inputImportConfig.click());
  }

  // Sets the filter of the Hosts page. The link then opens the page, and that loads the hosts.
  function showHosts(filter, sort) {
    el.filterChips.forEach(chip => setSelected(chip, chip.dataset.filter === filter));
    state.filter = filter;
    state.sort = sort;
    el.sortSelect.value = sort;
    state.search = '';
    el.hostSearchInput.value = '';
    el.btnClearSearch.style.display = 'none';
    state.currentPage = 1;
  }

  function showSubnets(filter) {
    state.subnetFilter = filter;
    // Make all cards again: a card that comes back must not go to the end of the list
    el.matrixGridContainer.textContent = '';
    renderSubnetMatrix();
  }

  // Sets the HTML code of an element only if it changes, so that a refresh does not make
  // the same elements again
  const shownHtml = new WeakMap();

  function setHtml(element, html) {
    if (shownHtml.get(element) === html) return;
    shownHtml.set(element, html);
    element.innerHTML = html;
  }

  // The same for a text: a live region can read the same text again
  function setText(element, text) {
    if (element.textContent !== text) element.textContent = text;
  }

  // A share of hosts (0 to 1). Only a share of all hosts shows as 100 %.
  function formatShare(share) {
    if (share >= 1) return '100 %';
    return `${Math.min(99.9, Math.round(share * 1000) / 10).toFixed(1)} %`;
  }

  // The share of hosts up. Excluded hosts and hosts without a result do not count.
  function shareUp(up, down) {
    return up + down > 0 ? up / (up + down) : null;
  }

  function fleetNow() {
    return Date.now() + state.fleetClock;
  }

  function fleetPoints() {
    return (state.fleet ? state.fleet.samples : [])
      .map(s => ({ time: Date.parse(s.time), share: shareUp(s.up, s.down) }))
      .filter(p => p.share !== null && !isNaN(p.time));
  }

  function renderOverview() {
    const focused = document.activeElement;
    const s = state.summary;
    const empty = !!s && s.upCount + s.downCount + s.pendingCount === 0;
    el.overviewEmpty.hidden = !empty;
    el.overviewData.hidden = empty;
    // The line is a part of the data, and with no hosts it is not in view. The box is.
    renderMonitor();
    if (!empty) {
      renderHealthFigure();
      renderTrend();
      renderWorstSubnets();
    }
    // A link or a list that is hidden now cannot keep the focus
    if (focused && el.pageOverview.contains(focused) && focused.closest('[hidden]')) {
      el.main.focus({ preventScroll: true });
    }
  }

  function renderHealthFigure() {
    const s = state.summary;
    const share = s ? shareUp(s.upCount, s.downCount) : null;
    setText(el.healthShare, share === null ? '--' : formatShare(share));

    let label = 'of hosts up';
    if (!s) label = missingDataText('summary') || 'Loading...';
    else if (share === null) label = 'No host has a result.';
    else if (dataKinds.summary.error && dataKinds.summary.loadedAt) label += ` at ${formatTime(dataKinds.summary.loadedAt)}`;
    setText(el.healthLabel, label);

    el.linkUp.hidden = !s;
    el.linkDown.hidden = !s || s.downCount === 0;
    el.noneDown.hidden = !s || s.downCount > 0;
    // Hosts that wait for their first probe show only if they are more than 1 % of the hosts
    el.linkPending.hidden = !s || s.pendingCount * 100 <= s.upCount + s.downCount + s.pendingCount;
    if (s) {
      setText(el.overviewUp, `${s.upCount.toLocaleString()} up`);
      setText(el.overviewDown, `${s.downCount.toLocaleString()} down`);
      setText(el.overviewPending, `${s.pendingCount.toLocaleString()} not probed`);
    }
    renderComparison(share);
  }

  // Better, worse or the same as the sample of 24 hours before (15 minutes more or less)
  function renderComparison(share) {
    let kind = '';
    let text = '';
    const none = 'DINIS cannot compare with 24 h before.';
    if (share !== null && !state.fleet) {
      text = dataKinds.fleet.error ? `${none} ${missingDataText('fleet')}` : '';
    } else if (share !== null) {
      const target = fleetNow() - DAY_MS;
      const tolerance = 15 * 60 * 1000;
      const points = fleetPoints();
      const distance = p => Math.abs(p.time - target);
      const then = points.filter(p => distance(p) <= tolerance).sort((a, b) => distance(a) - distance(b))[0];
      if (!then) {
        if (points.length === 0) text = `${none} The fleet history is empty.`;
        else if (points[0].time > target) text = `${none} The fleet history starts at ${formatTime(points[0].time)}.`;
        else text = `${none} There is no fleet sample from that time.`;
      } else {
        const change = (share - then.share) * 100; // in points
        if (Math.abs(change) < 0.1) {
          text = 'The same as 24 h before';
        } else {
          kind = change < 0 ? 'worse' : 'better';
          text = `${change < 0 ? 'Worse' : 'Better'} than 24 h before (${formatShare(then.share)})`;
        }
      }
    }
    el.healthDelta.className = `delta ${kind}`.trim();
    const arrow = kind ? `<svg class="i" aria-hidden="true"><use href="#${kind === 'worse' ? 'i-down' : 'i-up'}"></use></svg>` : '';
    setHtml(el.healthDelta, text ? `${arrow}<span>${escapeHtml(text)}</span>` : '');
  }

  // The chart of the share of hosts up. It has a gap where DINIS has no sample. The y axis
  // does not start at 0, and it shows at least 1 %, so that small changes do not look large.
  function renderTrend() {
    const win = TREND_WINDOWS[state.trendWindow];
    // A full minute: the chart is not made again at each refresh
    const now = Math.ceil(fleetNow() / 60000) * 60000;
    const start = now - win.ms;
    const points = fleetPoints().filter(p => p.time >= start);
    if (points.length === 0) {
      const missing = state.fleet ? 'No samples in this time range. DINIS saves one sample each 5 minutes.' : missingDataText('fleet') || 'Loading...';
      setHtml(el.trendChart, `<p>${escapeHtml(missing)}</p>`);
      return;
    }

    const lowest = points.reduce((min, p) => Math.min(min, p.share), 1);
    const min = lowest * 100;
    const step = [0.1, 0.5, 1, 2, 5, 10, 25, 50].find(v => (100 - min) / v <= 3.6) || 50;
    const low = Math.max(0, Math.min(99, 100 - step * Math.max(1, Math.ceil((100 - min) / step + 0.15))));
    const gap = 100 - low <= 1.0001 ? 0.5 : step;

    const width = el.trendChart.clientWidth || 800;
    const height = 150, bottom = 20, left = 52;
    const x = time => (left + Math.min(1, (time - start) / win.ms) * (width - left - 3)).toFixed(1);
    const y = percent => (8 + (100 - percent) / (100 - low) * (height - bottom - 8)).toFixed(1);

    let grid = '';
    for (let i = 0; 100 - i * gap >= low - 1e-9; i++) {
      const tick = Math.round((100 - i * gap) * 10) / 10;
      grid += `<line class="grid-line" x1="${left}" x2="${width}" y1="${y(tick)}" y2="${y(tick)}"></line>` +
        `<text x="${left - 8}" y="${Number(y(tick)) + 4}" text-anchor="end">${tick} %</text>`;
    }

    // Each part of the clock time has a maximum of one sample. A part without a sample is a gap.
    const interval = (state.fleet.intervalSec || 300) * 1000;
    const part = p => Math.floor(p.time / interval);
    const segments = [];
    points.forEach((p, i) => {
      if (i === 0 || part(p) - part(points[i - 1]) > 1) segments.push([]);
      segments[segments.length - 1].push(`${x(p.time)} ${y(p.share * 100)}`);
    });
    const line = segments.map(seg => `M${seg.join('L')}${seg.length === 1 ? 'h0.1' : ''}`).join('');

    const s = state.summary;
    const current = s ? shareUp(s.upCount, s.downCount) : null;
    const label = `Percentage of hosts up in ${win.name}. Lowest ${formatShare(Math.min(lowest, current === null ? 1 : current))}.` +
      (current === null ? '' : ` At this time ${formatShare(current)}.`);
    setHtml(el.trendChart, `<svg viewBox="0 0 ${width} ${height}" role="img" aria-label="${escapeHtml(label)}">${grid}` +
      `<path class="trend-line" d="${line}"></path>` +
      `<text x="${left}" y="${height - 3}">${escapeHtml(formatAxisTime(start))}</text>` +
      `<text x="${width}" y="${height - 3}" text-anchor="end">${escapeHtml(formatAxisTime(now))}</text></svg>`);
  }

  // The time at an end of the chart, without seconds. The date shows if it is not today.
  function formatAxisTime(value) {
    const date = new Date(value);
    const time = date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
    return date.toDateString() === new Date().toDateString() ? time : `${date.toLocaleDateString()} ${time}`;
  }

  function renderWorstSubnets() {
    const list = state.worstSubnets || [];
    const missing = missingDataText('worst');
    // Only an answer of the last request can tell that no subnet has a large outage
    setText(el.titleWorst, list.length === 0 && !missingDataText('worst') ? 'No subnet has a large outage' : 'Subnets to look at');
    el.worstMissing.hidden = !missing;
    setText(el.worstMissing, missing);

    const rows = list.map(net => {
      const probed = net.up + net.down;
      const percent = probed ? Math.round(net.down / probed * 100) : 0;
      const name = net.name || net.range;
      return `<a class="worst" href="#subnets" data-cidr="${escapeHtml(net.range)}" data-name="${escapeHtml(name)}">` +
        `<b>${escapeHtml(name)}</b> ` +
        `<svg class="bar" aria-hidden="true"><rect class="bar-track" width="100%" height="8" rx="4"></rect>` +
        `<rect class="bar-fill" width="${percent}%" height="8" rx="4"></rect></svg> ` +
        `<span>${Number(net.down).toLocaleString()} of ${probed.toLocaleString()} down</span></a>`;
    }).join('');
    keepFocus(el.worstSubnets, () => setHtml(el.worstSubnets, rows));

    const total = state.subnetsDown;
    el.linkSubnetsDown.hidden = total === 0;
    setText(el.linkSubnetsDown, `All ${total.toLocaleString()} ${total === 1 ? 'subnet' : 'subnets'} with hosts down`);
  }

  // The state of DINIS itself, from /health: a quiet line if all is well, and a warning box
  // if the probes are late or the export fails
  function renderMonitor() {
    const report = state.health;
    const problems = [];
    if (report && report.probing.status !== 'ok') {
      problems.push({
        title: report.probing.status === 'fail' ? 'The monitoring does not operate.' : 'The probes have a problem.',
        text: 'The numbers on this page can be incorrect.',
        message: report.probing.message
      });
    }
    const influx = report && report.influxdb;
    if (influx && influx.status !== 'ok') {
      problems.push({
        title: 'The InfluxDB export does not operate.',
        text: 'Grafana gets no new data. Thus its alerts possibly do not fire.',
        message: influx.message
      });
    }
    setHtml(el.monitorProblem, problems.length === 0 ? '' :
      `<div class="problem">${statusMark('warn')}<div>${problems.map(p =>
        `<p><strong>${p.title}</strong> ${p.text}${p.message ? ` DINIS: ${escapeHtml(p.message)}.` : ''}</p>`).join('')}</div></div>`);

    const missing = missingDataText('health');
    let line = '';
    if (missing) line = `<span>Health report: ${escapeHtml(missing)}</span>`;
    else if (problems.length === 0) {
      line = `${statusMark('up')}<span>DINIS sends the probes at the correct time.${influx ? ' The InfluxDB export operates.' : ''}</span>`;
    }
    setHtml(el.monitorLine, line);
  }

  let shownSettings = ''; // the settings that the lists of subnets show

  function applySettings(settings) {
    state.settings = settings;
    // The lists show the default interval. Do not make them again without a change.
    const json = JSON.stringify(settings);
    if (json === shownSettings) return;
    shownSettings = json;
    renderCIDRTable();
    renderSettingsSubnetsList();
  }

  function fetchSettings() {
    return loadData('settings', '/api/settings', data => {
      applySettings(data);
      // While a Save runs, its answer fills the form. These values can be newer than the
      // values that the form compares with, and then a field that the user set back is lost.
      if (!savingSettings) fillSettingsForm();
    });
  }

  function fetchDiscoveryStatus() {
    return loadData('discovery', '/api/discovery/status', data => {
      state.discoveryStatus = data;
      updateDiscoveryUI();
    });
  }

  function fetchCIDRs() {
    return loadData('cidrs', '/api/cidrs', data => {
      state.cidrs = data || [];
      renderCIDRTable();
      renderSettingsSubnetsList();
    });
  }

  function fetchExclusions() {
    return loadData('exclusions', '/api/exclusions', data => {
      state.exclusions = data || [];
      renderExclusionTable();
    });
  }

  function fetchSubnetsMatrix() {
    return loadData('matrix', '/api/subnets/matrix', data => {
      state.subnetsMatrix = data || [];
      renderSubnetMatrix();
    });
  }

  // Fetch Paginated Hosts (Explorer)
  let requestedHostsQuery = '';
  let loadedHostsQuery = '';

  async function fetchHosts(page = 1) {
    // The periodic refresh requests this page too, also if this request fails
    state.currentPage = page;
    const query = new URLSearchParams({
      page: page,
      limit: state.pageSize,
      status: state.filter,
      search: state.search,
      sort: state.sort,
      lightweight: 'true'
    }).toString();
    requestedHostsQuery = query;

    await loadData('hosts', `/api/hosts?${query}`, data => {
      const lastPage = data.totalPages || 1;
      if (page > lastPage) { // there are fewer hosts now
        fetchHosts(lastPage);
        return;
      }
      loadedHostsQuery = query;
      state.currentPage = data.page || page;
      state.totalPages = data.totalPages || 1;
      state.totalHostsCount = data.total || 0;
      state.hosts.clear();
      for (const h of data.hosts || []) {
        state.hosts.set(h.ip, h);
      }
      updatePaginationUI(); // first: renderHosts looks at what is hidden
      renderHosts();
    });
  }

  // -------------------------------------------------------------
  // RENDERING FUNCTIONS
  // -------------------------------------------------------------

  function renderAll() {
    try { renderKPIs(); } catch (e) { console.error('renderKPIs error:', e); }
    try { renderSubnetMatrix(); } catch (e) { console.error('renderSubnetMatrix error:', e); }
    try { renderHosts(); } catch (e) { console.error('renderHosts error:', e); }
    try { renderCIDRTable(); } catch (e) { console.error('renderCIDRTable error:', e); }
    try { renderExclusionTable(); } catch (e) { console.error('renderExclusionTable error:', e); }
  }

  // The figures of the summary: the overview, and the numbers of the filters of Hosts
  function renderKPIs() {
    renderOverview();
    const s = state.summary;
    if (!s) return;

    // Filter Chip Badge Counts
    if (el.countAll) el.countAll.textContent = (s.totalTargets || 0).toLocaleString();
    if (el.countDown) el.countDown.textContent = (s.downCount || 0).toLocaleString();
    if (el.countUp) el.countUp.textContent = (s.upCount || 0).toLocaleString();
    if (el.countExcluded) el.countExcluded.textContent = (s.excludedCount || 0).toLocaleString();
    el.countPending.textContent = (s.pendingCount || 0).toLocaleString();
  }

  // -------------------------------------------------------------
  // VIEW 1: Subnet Heatmap Matrix (/24 256-Grid)
  // -------------------------------------------------------------

  function renderSubnetMatrix() {
    keepFocus(el.matrixGridContainer, renderSubnetCards);
  }

  function renderSubnetCards() {
    const all = state.subnetsMatrix || [];
    const filter = state.subnetFilter;
    // A subnet larger than /24 has one block for each /24. parentCidr is the subnet.
    const blocks = !filter ? all : all.filter(b => filter.cidr
      ? (b.parentCidr || b.cidr) === filter.cidr
      : b.offlineCount > 0);

    el.subnetFilter.hidden = !filter;
    setText(el.subnetFilterText, !filter ? '' : filter.cidr ? `Only the subnet ${filter.name}` : 'Only subnets with hosts down');

    matrixCellsByIP.clear();
    blocks.forEach(block => {
      (block.cells ?? block.Cells ?? []).forEach(cell => {
        const ip = cell.ip ?? cell.IP;
        if (ip) matrixCellsByIP.set(ip, cell);
      });
    });

    el.matrixSubnetCount.textContent = `${blocks.length} subnet${blocks.length === 1 ? '' : 's'}`;

    if (blocks.length === 0) {
      const missing = missingDataText('matrix');
      if (missing) el.matrixSubnetCount.textContent = '-- subnets';
      hoveredMatrixEl = null;
      hideMatrixTooltip();
      let title = 'No subnets';
      let hint = 'Add a subnet to see its hosts.';
      if (filter && all.length > 0) {
        title = filter.cidr ? 'This subnet has no hosts.' : 'No subnet has hosts down.';
        hint = '';
      }
      el.matrixGridContainer.innerHTML = `
        <div class="empty">
          <h2>${escapeHtml(missing || title)}</h2>
          <p>${missing ? '' : hint}</p>
        </div>
      `;
      return;
    }

    const emptyState = el.matrixGridContainer.querySelector('.empty');
    if (emptyState) emptyState.remove();

    const existingCards = new Map();
    el.matrixGridContainer.querySelectorAll('.subnet-matrix-card').forEach(card => {
      if (card.dataset.cidr) {
        existingCards.set(card.dataset.cidr, card);
      }
    });

    const activeCidrs = new Set();
    blocks.forEach(block => {
      const cidr = block.cidr ?? block.CIDR ?? 'Subnet';
      activeCidrs.add(cidr);

      const existingCard = existingCards.get(cidr);
      if (existingCard) {
        updateSubnetMatrixCard(existingCard, block);
      } else {
        const newCard = createSubnetMatrixCard(block);
        el.matrixGridContainer.appendChild(newCard);
      }
    });

    existingCards.forEach((card, cidr) => {
      if (!activeCidrs.has(cidr)) {
        card.remove();
      }
    });

    refreshMatrixTooltip();
  }

  function getCellClass(cellData) {
    const status = cellData.status ?? cellData.Status ?? 'PENDING';
    const latencyMs = cellData.latencyMs ?? cellData.LatencyMs ?? 0;

    if (status === 'DOWN') {
      return 'cell-down';
    } else if (status === 'EXCLUDED') {
      return 'cell-excl';
    } else if (status === 'PENDING') {
      return 'cell-pending';
    } else if (status === 'UP') {
      if (latencyMs < 5.0) return 'cell-fast';
      else if (latencyMs <= 25.0) return 'cell-normal';
      else if (latencyMs <= 100.0) return 'cell-slow';
      return 'cell-degraded';
    }
    return 'cell-pending';
  }

  function createSubnetMatrixCard(block) {
    const card = document.createElement('div');
    const offlineCount = block.offlineCount ?? block.OfflineCount ?? 0;
    const onlineCount = block.onlineCount ?? block.OnlineCount ?? 0;
    const healthPct = block.healthPct ?? block.HealthPct ?? 100.0;
    const avgLatencyMs = block.avgLatencyMs ?? block.AvgLatencyMs ?? 0;
    const cidr = block.cidr ?? block.CIDR ?? 'Subnet';
    const cells = block.cells ?? block.Cells ?? [];

    const hasOutage = offlineCount > 0;
    card.className = `subnet-matrix-card ${hasOutage ? 'has-outage' : ''}`;
    card.dataset.cidr = cidr;

    const parentCidr = block.parentCidr || block.ParentCIDR || (function() {
      const match = findParentCIDR(cidr);
      return match ? match.cidr : cidr;
    })();

    const cidrCfg = state.cidrs.find(c => c.cidr === parentCidr || c.cidr === cidr);
    const defaultSec = state.settings.intervalSec || 60;
    const isCustom = (cidrCfg && cidrCfg.intervalSec > 0) || !!(block.isCustomInterval ?? block.IsCustomInterval);
    const intervalVal = (cidrCfg && cidrCfg.intervalSec > 0)
      ? cidrCfg.intervalSec
      : (block.intervalSec ?? block.IntervalSec ?? defaultSec);

    const isSubBlock = parentCidr && parentCidr !== cidr;
    const badgeTitle = intervalBadgeTitle(intervalVal, isCustom, isSubBlock, parentCidr);

    const intervalBadgeHtml = `<button type="button" class="matrix-interval-badge ${isCustom ? 'custom' : 'default'}" data-cidr="${escapeHtml(parentCidr)}" title="${escapeHtml(badgeTitle)}">each ${intervalVal}s</button>`;

    const healthClass = healthPct >= 99.0 ? 'good' : (healthPct >= 80.0 ? 'warn' : 'bad');

    const parentDesc = (cidrCfg && cidrCfg.description) || block.parentDescription || block.ParentDescription || '';
    const parentLabelHtml = isSubBlock
      ? `<span class="matrix-parent-label mono" title="Part of the subnet ${escapeHtml(parentCidr)}${parentDesc ? ' (' + escapeHtml(parentDesc) + ')' : ''}">(part of ${escapeHtml(parentCidr)})</span>`
      : '';

    card.innerHTML = `
      <div class="matrix-card-header">
        <div class="matrix-card-title">
          <div class="matrix-card-line">
            <h2 class="matrix-cidr-label">${escapeHtml(cidr)}</h2>
            ${parentLabelHtml}
            ${intervalBadgeHtml}
          </div>
          <span class="matrix-cidr-stats">${onlineCount} up · ${offlineCount} down · ${avgLatencyMs ? avgLatencyMs.toFixed(1) + ' ms' : '--'} average (${cells.length} hosts)</span>
        </div>
        <span class="matrix-health-pill ${healthClass}">${healthPct.toFixed(1)}% up</span>
      </div>
      <div class="matrix-cells-grid"></div>
    `;

    renderMatrixCells(card, cells);
    return card;
  }

  function intervalBadgeTitle(intervalVal, isCustom, isSubBlock, parentCidr) {
    const source = isCustom ? 'own interval' : 'default interval';
    return isSubBlock
      ? `Probe interval: ${intervalVal}s (${source} of ${parentCidr}). Click to edit that subnet.`
      : `Probe interval: ${intervalVal}s (${source}). Click to edit the subnet.`;
  }

  function updateSubnetMatrixCard(card, block) {
    const offlineCount = block.offlineCount ?? block.OfflineCount ?? 0;
    const onlineCount = block.onlineCount ?? block.OnlineCount ?? 0;
    const healthPct = block.healthPct ?? block.HealthPct ?? 100.0;
    const avgLatencyMs = block.avgLatencyMs ?? block.AvgLatencyMs ?? 0;
    const cidr = block.cidr ?? block.CIDR ?? 'Subnet';
    const cells = block.cells ?? block.Cells ?? [];

    const hasOutage = offlineCount > 0;
    card.classList.toggle('has-outage', hasOutage);

    const parentCidr = block.parentCidr || block.ParentCIDR || (function() {
      const match = findParentCIDR(cidr);
      return match ? match.cidr : cidr;
    })();

    const cidrCfg = state.cidrs.find(c => c.cidr === parentCidr || c.cidr === cidr);
    const defaultSec = state.settings.intervalSec || 60;
    const isCustom = (cidrCfg && cidrCfg.intervalSec > 0) || !!(block.isCustomInterval ?? block.IsCustomInterval);
    const intervalVal = (cidrCfg && cidrCfg.intervalSec > 0)
      ? cidrCfg.intervalSec
      : (block.intervalSec ?? block.IntervalSec ?? defaultSec);

    const isSubBlock = parentCidr && parentCidr !== cidr;

    const badge = card.querySelector('.matrix-interval-badge');
    if (badge) {
      badge.className = `matrix-interval-badge ${isCustom ? 'custom' : 'default'}`;
      badge.textContent = `each ${intervalVal}s`;
      badge.dataset.cidr = parentCidr;
      badge.title = intervalBadgeTitle(intervalVal, isCustom, isSubBlock, parentCidr);
    }

    const statsEl = card.querySelector('.matrix-cidr-stats');
    if (statsEl) {
      statsEl.textContent = `${onlineCount} up · ${offlineCount} down · ${avgLatencyMs ? avgLatencyMs.toFixed(1) + ' ms' : '--'} average (${cells.length} hosts)`;
    }

    const healthPill = card.querySelector('.matrix-health-pill');
    if (healthPill) {
      const healthClass = healthPct >= 99.0 ? 'good' : (healthPct >= 80.0 ? 'warn' : 'bad');
      healthPill.className = `matrix-health-pill ${healthClass}`;
      healthPill.textContent = `${healthPct.toFixed(1)}% up`;
    }

    renderMatrixCells(card, cells);
  }

  // Renders a card's cells: a single-host row for one host, a cell grid otherwise. The grid
  // element is replaced when the layout changes; otherwise cells are updated in place.
  function renderMatrixCells(card, cells) {
    const single = cells.length === 1;
    let grid = card.querySelector('.matrix-cells-grid, .matrix-single-host-view');
    const isSingle = !!grid && grid.classList.contains('matrix-single-host-view');
    if (!grid || isSingle !== single) {
      const fresh = document.createElement('div');
      fresh.className = single ? 'matrix-single-host-view' : 'matrix-cells-grid';
      if (single) {
        fresh.tabIndex = 0;
        fresh.setAttribute('role', 'button');
      }
      if (grid) {
        grid.replaceWith(fresh);
      } else {
        card.appendChild(fresh);
      }
      grid = fresh;
    }

    if (single) {
      renderSingleHostView(grid, cells[0]);
    } else {
      syncMatrixCellGrid(grid, cells);
    }
  }

  function renderSingleHostView(grid, cellData) {
    const ip = cellData.ip ?? cellData.IP ?? '';
    const status = cellData.status ?? cellData.Status ?? 'PENDING';
    const latencyMs = cellData.latencyMs ?? cellData.LatencyMs ?? 0;
    const rttText = status === 'UP' ? `${latencyMs.toFixed(2)} ms` : status;
    const aliasText = cellData.alias ? `· ${escapeHtml(cellData.alias)}` : '';

    grid.dataset.ip = ip;
    grid.innerHTML = `
      <div class="matrix-cell ${getCellClass(cellData)}"></div>
      <div class="single-host-text">
        <strong class="mono">${escapeHtml(ip)} <span class="muted">${aliasText}</span></strong>
        <span>${escapeHtml(rttText)}</span>
      </div>
    `;
  }

  function syncMatrixCellGrid(grid, cells) {
    if (grid.children.length !== cells.length) {
      const frag = document.createDocumentFragment();
      cells.forEach(cellData => frag.appendChild(createMatrixCellEl(cellData)));
      grid.replaceChildren(frag);
      return;
    }
    for (let i = 0; i < cells.length; i++) {
      const cellData = cells[i];
      const cellEl = grid.children[i];
      const cls = `matrix-cell ${getCellClass(cellData)}`;
      const ip = cellData.ip ?? cellData.IP ?? '';
      if (cellEl.className !== cls) cellEl.className = cls;
      if (cellEl.dataset.ip !== ip) cellEl.dataset.ip = ip;
    }
  }

  function createMatrixCellEl(cellData) {
    const cellEl = document.createElement('div');
    cellEl.className = `matrix-cell ${getCellClass(cellData)}`;
    cellEl.dataset.ip = cellData.ip ?? cellData.IP ?? '';
    return cellEl;
  }

  function showMatrixTooltip(target) {
    const cell = matrixCellsByIP.get(target.dataset.ip);
    if (!cell) {
      hideMatrixTooltip();
      return;
    }
    const rect = target.getBoundingClientRect();
    const ip = cell.ip ?? cell.IP ?? '';
    const alias = cell.alias ?? cell.Alias ?? '';
    const status = cell.status ?? cell.Status ?? 'PENDING';
    const latencyMs = cell.latencyMs ?? cell.LatencyMs ?? 0;
    const packetLossPct = cell.packetLossPct ?? cell.PacketLossPct ?? 0;

    const rtt = status === 'UP' ? `${latencyMs.toFixed(2)} ms` : status;
    const loss = packetLossPct > 0 ? `Loss: ${packetLossPct.toFixed(1)}%` : '0% Loss';

    matrixTooltip.innerHTML = `
      <strong class="mono">${escapeHtml(ip)}</strong>
      ${alias ? `<span>${escapeHtml(alias)}</span>` : ''}
      <span>Reply: <strong>${escapeHtml(rtt)}</strong> · ${loss}</span>
    `;

    matrixTooltip.style.left = `${rect.left + rect.width / 2}px`;
    matrixTooltip.style.top = `${rect.top - 8}px`;
    matrixTooltip.style.display = 'flex';
  }

  function hideMatrixTooltip() {
    matrixTooltip.style.display = 'none';
  }

  // After a matrix refresh, show the hovered cell's new data, or hide the tooltip if the
  // cell is gone.
  function refreshMatrixTooltip() {
    if (!hoveredMatrixEl) return;
    if (!hoveredMatrixEl.isConnected) {
      hoveredMatrixEl = null;
      hideMatrixTooltip();
      return;
    }
    showMatrixTooltip(hoveredMatrixEl);
  }

  // -------------------------------------------------------------
  // VIEW 3: Host Explorer (List & Cards)
  // -------------------------------------------------------------

  function renderHosts() {
    const focused = document.activeElement;
    const container = state.viewMode === 'grid' ? el.hostsGrid : el.hostsTableBody;
    keepFocus(container, renderHostList);
    // An empty list hides the hosts and the page buttons, and does not remove them. The
    // browser then moves the focus from the hidden element to <body>.
    if (inHiddenPart(focused)) el.main.focus({ preventScroll: true });
  }

  function inHiddenPart(element) {
    for (let e = element; e && e.style; e = e.parentElement) {
      if (e.style.display === 'none') return true;
    }
    return false;
  }

  function renderHostList() {
    let list = Array.from(state.hosts.values());
    if (dataKinds.hosts.error && requestedHostsQuery !== loadedHostsQuery) {
      list = []; // these hosts are for an older filter, search or page
      el.paginationBar.style.display = 'none';
    } else if (dataKinds.hosts.error) {
      updatePaginationUI(); // a failed request for a different page can have hidden it
    }

    if (list.length === 0) {
      const missing = missingDataText('hosts');
      el.emptyStateTitle.textContent = missing || 'No hosts found';
      el.emptyStateDesc.style.display = missing ? 'none' : '';
      el.emptyState.style.display = 'block';
      el.hostsGrid.style.display = 'none';
      el.hostsTableWrapper.style.display = 'none';
      return;
    }

    el.emptyState.style.display = 'none';

    if (state.viewMode === 'grid') {
      el.hostsGrid.style.display = 'grid';
      el.hostsTableWrapper.style.display = 'none';
      renderGridView(list);
    } else {
      el.hostsGrid.style.display = 'none';
      el.hostsTableWrapper.style.display = 'block';
      renderTableView(list);
    }
  }

  function renderGridView(hosts) {
    el.hostsGrid.innerHTML = '';
    hosts.forEach(h => {
      const card = createHostCard(h);
      el.hostsGrid.appendChild(card);
      const canvas = card.querySelector('.sparkline-canvas');
      if (canvas) {
        drawSparkline(canvas, h.latencyHistory || [], h.status);
      }
    });
  }

  function createHostCard(h) {
    const card = document.createElement('div');
    const kind = statusKind(h);

    card.className = `host-card status-${kind}`;
    card.dataset.ip = h.ip;
    card.tabIndex = 0;
    card.setAttribute('role', 'button');

    const latencyDisplay = (h.status === 'UP' && h.latencyMs > 0) 
      ? `<span class="latency-value">${h.latencyMs.toFixed(2)} ms</span>`
      : `<span class="latency-value bad">${h.isExcluded ? 'Excluded' : escapeHtml(h.lastError || 'No reply')}</span>`;

    const downSinceHtml = h.downSince
      ? `<div class="small bad">Down since ${escapeHtml(formatTime(h.downSince))}</div>`
      : '';

    card.innerHTML = `
      <div class="host-card-header">
        <div class="host-names">
          <span class="host-ip">${escapeHtml(h.ip)}</span>
          <span class="host-alias">${escapeHtml(h.alias || h.cidr || '')}</span>
        </div>
        ${statusState(kind)}
      </div>

      <div class="latency-row">
        <span class="muted">Reply</span>
        ${latencyDisplay}
      </div>
      <canvas class="sparkline-canvas" width="260" height="36"></canvas>
      ${downSinceHtml}

      <div class="host-card-stats">
        <span>Loss: <strong class="${h.packetLoss > 0 ? 'bad' : ''}">${h.packetLoss}%</strong></span>
        <span title="Mean of the replies to the last 25 scheduled probes">Average: <strong>${h.avgLatencyMs ? h.avgLatencyMs.toFixed(1) + ' ms' : '--'}</strong></span>
        <span>Sent: <strong>${h.sentPackets || 0}</strong></span>
      </div>
    `;

    card.addEventListener('click', () => openHostDetailModal(h.ip));
    card.addEventListener('keydown', activateOnKey);
    return card;
  }

  // Enter and Space work on an element with the role "button" as on a button
  function activateOnKey(e) {
    if (e.key !== 'Enter' && e.key !== ' ') return;
    const target = e.target.closest('[role="button"]');
    if (!target) return;
    e.preventDefault();
    target.click();
  }

  function renderTableView(hosts) {
    el.hostsTableBody.innerHTML = '';
    hosts.forEach(h => {
      const tr = createHostTableRow(h);
      el.hostsTableBody.appendChild(tr);

      const canvas = tr.querySelector('.table-sparkline');
      if (canvas) {
        drawSparkline(canvas, h.latencyHistory || [], h.status);
      }
    });
  }

  function createHostTableRow(h) {
    const tr = document.createElement('tr');
    tr.dataset.ip = h.ip;
    if (h.status === 'DOWN') tr.className = 'row-down';

    const rttText = (h.status === 'UP' && h.latencyMs > 0) ? `${h.latencyMs.toFixed(2)} ms` : '--';
    const lastCheckAt = h.lastChecked || h.lastSeen;
    const lastSeenText = lastCheckAt ? formatTimeAgo(new Date(lastCheckAt)) : 'None';

    tr.innerHTML = `
      <td>
        ${statusState(statusKind(h))}
        ${h.downSince ? `<span class="sub">since ${escapeHtml(formatTime(h.downSince))}</span>` : ''}
      </td>
      <td>
        <strong class="mono">${escapeHtml(h.ip)}</strong>
        <span class="sub">${escapeHtml(h.alias || '')}</span>
      </td>
      <td class="muted mono">${escapeHtml(h.cidr || '--')}</td>
      <td class="nowrap"><strong>${rttText}</strong></td>
      <td><canvas class="table-sparkline" width="90" height="24"></canvas></td>
      <td class="nowrap">${h.packetLoss}% (${h.recvPackets}/${h.sentPackets})</td>
      <td class="muted nowrap">${lastSeenText}</td>
      <td>
        <button type="button" class="btn quiet btn-tbl-inspect" data-ip="${escapeHtml(h.ip)}">Show</button>
      </td>
    `;

    tr.querySelector('.btn-tbl-inspect').addEventListener('click', (e) => {
      e.stopPropagation();
      openHostDetailModal(h.ip);
    });
    tr.addEventListener('click', () => openHostDetailModal(h.ip));

    return tr;
  }

  function updatePaginationUI() {
    if (state.totalHostsCount <= state.pageSize && state.currentPage === 1) {
      el.paginationBar.style.display = 'none';
      return;
    }

    el.paginationBar.style.display = 'flex';
    const start = (state.currentPage - 1) * state.pageSize + 1;
    const end = Math.min(state.currentPage * state.pageSize, state.totalHostsCount);

    el.pageRangeStart.textContent = start.toLocaleString();
    el.pageRangeEnd.textContent = end.toLocaleString();
    el.pageTotalCount.textContent = state.totalHostsCount.toLocaleString();

    el.currentPageNum.textContent = state.currentPage;
    el.totalPageCount.textContent = state.totalPages;

    el.btnPrevPage.disabled = (state.currentPage <= 1);
    el.btnNextPage.disabled = (state.currentPage >= state.totalPages);
  }

  // -------------------------------------------------------------
  // TIME-SERIES & SPARKLINE CHART RENDERER
  // -------------------------------------------------------------

  function drawSparkline(canvas, data, status) {
    const ctx = canvas.getContext('2d');
    const width = canvas.width;
    const height = canvas.height;

    ctx.clearRect(0, 0, width, height);

    if (!data || data.length < 2) {
      ctx.fillStyle = cssColor('--sunken');
      ctx.fillRect(0, 0, width, height);
      return;
    }

    const validPoints = data.filter(v => v >= 0);
    const min = validPoints.length > 0 ? Math.min(...validPoints) * 0.8 : 0;
    const max = validPoints.length > 0 ? Math.max(...validPoints) * 1.2 : 10;
    const range = max - min || 1;
    const step = width / (data.length - 1);

    ctx.beginPath();
    let started = false;

    for (let i = 0; i < data.length; i++) {
      const val = data[i];
      const x = i * step;
      if (val < 0) {
        const y = height - 2;
        if (!started) { ctx.moveTo(x, y); started = true; }
        else { ctx.lineTo(x, y); }
      } else {
        const normalized = (val - min) / range;
        const y = height - (normalized * (height - 8)) - 4;
        if (!started) { ctx.moveTo(x, y); started = true; }
        else { ctx.lineTo(x, y); }
      }
    }

    let strokeColor = cssColor('--accent');
    if (status === 'DOWN') strokeColor = cssColor('--down');
    else if (status === 'EXCLUDED') strokeColor = cssColor('--cell-off');

    ctx.strokeStyle = strokeColor;
    ctx.lineWidth = 1.5;
    ctx.lineJoin = 'round';
    ctx.stroke();
  }

  // Historical time series chart for the host modal. Points are placed by their timestamp in
  // the window; the line breaks at missing buckets and at buckets without a reply.
  // Shows a text in place of a chart (no data, or an error)
  function drawChartMessage(canvas, text, isError = false) {
    const ctx = canvas.getContext('2d');
    ctx.clearRect(0, 0, canvas.width, canvas.height);
    ctx.fillStyle = cssColor(isError ? '--down' : '--text-3');
    ctx.font = '12px Inter, sans-serif';
    ctx.textAlign = 'center';
    const maxChars = Math.max(20, Math.floor(canvas.width / 7));
    const shown = text.length > maxChars ? text.slice(0, maxChars - 1) + '…' : text;
    ctx.fillText(shown, canvas.width / 2, canvas.height / 2);
  }

  function drawHistoricalChart(canvas, points, windowMs) {
    const ctx = canvas.getContext('2d');
    const width = canvas.width;
    const height = canvas.height;

    ctx.clearRect(0, 0, width, height);

    if (!points || points.length === 0) {
      drawChartMessage(canvas, 'No history.');
      return;
    }

    const end = Date.now();
    const start = end - (windowMs || 3600e3);
    const xOf = t => ((t - start) / (end - start)) * width;
    // The middle of a bucket, but not later than now (the hour in progress)
    const centerOf = p => Math.min(new Date(p.timestamp).getTime() + (p.bucketDurationSec || 60) * 500, end);
    const hasLatency = p => (p.upRatio || 0) > 0 && p.avgLatencyMs > 0;

    const avgs = points.filter(hasLatency).map(p => p.avgLatencyMs);
    const minVal = avgs.length > 0 ? Math.min(...avgs) * 0.8 : 0;
    const maxVal = avgs.length > 0 ? Math.max(...avgs) * 1.2 : 10;
    const range = maxVal - minVal || 1;
    const yOf = v => height - ((v - minVal) / range) * (height - 20) - 10;

    // Draw background grid lines
    ctx.strokeStyle = cssColor('--line');
    ctx.lineWidth = 1;
    ctx.beginPath();
    ctx.moveTo(0, height / 2);
    ctx.lineTo(width, height / 2);
    ctx.stroke();

    // Line segments: a new segment starts after a missing bucket or a bucket without replies
    const segments = [];
    let seg = [];
    let prevT = null;
    points.forEach(p => {
      const t = new Date(p.timestamp).getTime();
      const bucketMs = (p.bucketDurationSec || 60) * 1000;
      const gap = prevT !== null && t - prevT > bucketMs * 1.5;
      if (seg.length > 0 && (gap || !hasLatency(p))) {
        segments.push(seg);
        seg = [];
      }
      if (hasLatency(p)) seg.push({ x: xOf(centerOf(p)), y: yOf(p.avgLatencyMs) });
      prevT = t;
    });
    if (seg.length > 0) segments.push(seg);

    const accent = cssColor('--accent');

    segments.forEach(sg => {
      if (sg.length === 1) {
        ctx.fillStyle = accent;
        ctx.beginPath();
        ctx.arc(sg[0].x, sg[0].y, 2.5, 0, 2 * Math.PI);
        ctx.fill();
        return;
      }
      ctx.beginPath();
      sg.forEach((pt, i) => (i === 0 ? ctx.moveTo(pt.x, pt.y) : ctx.lineTo(pt.x, pt.y)));
      ctx.strokeStyle = accent;
      ctx.lineWidth = 1.5;
      ctx.stroke();
    });

    // Loss bars, one bucket wide
    ctx.fillStyle = cssColor('--down');
    ctx.globalAlpha = 0.6;
    points.forEach(p => {
      if (p.packetLossPct > 0) {
        const bucketPx = ((p.bucketDurationSec || 60) * 1000 / (end - start)) * width;
        const barWidth = Math.max(2, Math.min(10, bucketPx));
        const barHeight = (p.packetLossPct / 100.0) * height;
        ctx.fillRect(xOf(centerOf(p)) - barWidth / 2, height - barHeight, barWidth, barHeight);
      }
    });
    ctx.globalAlpha = 1;
  }

  // Windows of the host detail chart and of its P95 and jitter values
  const CHART_WINDOWS = {
    realtime: { label: 'last 25 probes' },
    '1h': { label: 'last hour', ms: 3600e3 },
    '24h': { label: 'last 24 h', ms: 24 * 3600e3 },
    '168h': { label: 'last 7 days', ms: 168 * 3600e3 },
    '720h': { label: 'last 30 days', ms: 720 * 3600e3 },
    '1440h': { label: 'last 60 days', ms: 1440 * 3600e3 }
  };

  // Windows longer than this come from InfluxDB (if it is configured). DINIS caches those
  // answers for 60 s, so the modal does not request them more often.
  const LONG_WINDOW_MS = 2 * 3600e3;
  const LONG_WINDOW_REFRESH_MS = 60e3;

  // P95 and jitter of the live latency history (-1 marks a lost probe)
  function liveStats(history) {
    const valid = (history || []).filter(v => v >= 0);
    let p95 = null;
    let jitter = null;
    if (valid.length > 0) {
      const sorted = valid.slice().sort((a, b) => a - b);
      p95 = sorted[Math.max(0, Math.ceil(0.95 * sorted.length) - 1)];
    }
    if (valid.length > 1) {
      let sum = 0;
      for (let i = 1; i < valid.length; i++) sum += Math.abs(valid[i] - valid[i - 1]);
      jitter = sum / (valid.length - 1);
    }
    return { p95, jitter };
  }

  // P95 and jitter of a whole history window. A point has the percentiles of its own bucket
  // only, so the window P95 is estimated from the mixture of the bucket distributions
  // (piecewise linear through min, P50, P95, P99 and max, weighted by successful probes).
  // Jitter is the mean of the bucket jitters, weighted the same way.
  const KNOT_PROBS = [0, 0.5, 0.95, 0.99, 1];

  function bucketCdf(knots, x) {
    if (x < knots[0]) return 0;
    if (x >= knots[4]) return 1;
    for (let k = 0; k < 4; k++) {
      const a = knots[k];
      const b = knots[k + 1];
      if (x < b) {
        return b > a ? KNOT_PROBS[k] + (KNOT_PROBS[k + 1] - KNOT_PROBS[k]) * (x - a) / (b - a) : KNOT_PROBS[k + 1];
      }
    }
    return 1;
  }

  function windowStats(points) {
    const buckets = [];
    let jitterSum = 0;
    let jitterWeight = 0;
    (points || []).forEach(p => {
      const w = (p.sampleCount || 0) * (p.upRatio || 0);
      if (w <= 0) return;
      const knots = [p.minLatencyMs, p.p50LatencyMs, p.p95LatencyMs, p.p99LatencyMs, p.maxLatencyMs].map(v => v || 0);
      for (let k = 1; k < knots.length; k++) knots[k] = Math.max(knots[k], knots[k - 1]);
      buckets.push({ w, knots });
      if (p.jitterMs !== null && p.jitterMs !== undefined) {
        jitterSum += p.jitterMs * w;
        jitterWeight += w;
      }
    });
    if (buckets.length === 0) return { p95: null, jitter: null };

    const total = buckets.reduce((sum, b) => sum + b.w, 0);
    const cdf = x => buckets.reduce((sum, b) => sum + b.w * bucketCdf(b.knots, x), 0) / total;
    let lo = Math.min(...buckets.map(b => b.knots[0]));
    let hi = Math.max(...buckets.map(b => b.knots[4]));
    let p95 = lo;
    if (cdf(lo) < 0.95) {
      for (let i = 0; i < 60; i++) {
        const mid = (lo + hi) / 2;
        if (cdf(mid) >= 0.95) hi = mid; else lo = mid;
      }
      p95 = hi;
    }
    return { p95, jitter: jitterWeight > 0 ? jitterSum / jitterWeight : null };
  }

  function showWindowStats(stats, windowKey) {
    const label = (CHART_WINDOWS[windowKey] || CHART_WINDOWS.realtime).label;
    if (el.detailP95Label) el.detailP95Label.textContent = `P95 reply time (${label})`;
    if (el.detailJitterLabel) el.detailJitterLabel.textContent = `Jitter (${label})`;
    el.detailP95RTT.textContent = stats.p95 !== null ? `${stats.p95.toFixed(2)} ms` : '-- ms';
    el.detailJitter.textContent = stats.jitter !== null ? `${stats.jitter.toFixed(2)} ms` : '-- ms';
  }

  // -------------------------------------------------------------
  // HOST DETAIL MODAL
  // -------------------------------------------------------------

  async function openHostDetailModal(ip) {
    if (state.selectedHostIP !== ip) {
      state.metaFormDirty = false;
      state.historyPoints = [];
      showWindowStats({ p95: null, jitter: null }, state.chartWindow);
      // The form still has the alias and the notes of the host before
      state.selectedHostData = null;
      setHostMetaForm('', '', true);
      el.detailStatusDot.innerHTML = '';
    }
    state.selectedHostIP = ip;
    if (el.detailHostIP) el.detailHostIP.textContent = ip;
    if (el.detailHostAlias) el.detailHostAlias.textContent = 'Wait for the host data.';
    openModal(el.hostDetailModal, el.btnCloseHostDetailModal);

    try {
      const res = await apiFetch(`/api/hosts/${ip}`);
      if (!res.ok) throw new Error(await errorText(res));
      const host = await res.json();
      if (state.selectedHostIP !== ip) return;
      state.selectedHostData = host;
      populateHostDetailModal(host);
    } catch (e) {
      if (state.selectedHostIP !== ip) return;
      showToast(`Failed to load host ${ip}: ${e.message}`, 'error');
      // Without data, the dialog still has the values of the host before
      if (state.selectedHostData) showHostNotCurrent(e.message);
      else closeHostDetailModal();
    }
  }

  function setHostMetaForm(alias, notes, disabled) {
    el.inputHostAlias.value = alias;
    el.inputHostNotes.value = notes;
    el.inputHostAlias.disabled = disabled;
    el.inputHostNotes.disabled = disabled;
    el.btnSaveHostMeta.disabled = disabled;
    rememberValues(el.formHostMeta);
  }

  function showHostNotCurrent(error) {
    el.detailHostAlias.textContent = `Not up to date: ${error}`;
  }

  function closeHostDetailModal() {
    closeModal(el.hostDetailModal);
    state.selectedHostIP = null;
    state.selectedHostData = null;
    state.metaFormDirty = false;
  }

  async function loadHostHistory(ip, window) {
    if (window === 'realtime') {
      if (state.selectedHostData) {
        drawSparkline(el.detailSparklineCanvas, state.selectedHostData.latencyHistory || [], state.selectedHostData.status);
        showWindowStats(liveStats(state.selectedHostData.latencyHistory), window);
      }
      return;
    }

    // The periodic refresh of the modal requests a long window at most once a minute
    const windowMs = CHART_WINDOWS[window] ? CHART_WINDOWS[window].ms : undefined;
    const key = `${ip}|${window}`;
    if (windowMs > LONG_WINDOW_MS) {
      if (state.historyLoad.key === key && Date.now() - state.historyLoad.at < LONG_WINDOW_REFRESH_MS) return;
      state.historyLoad = { key, at: Date.now() };
    }

    try {
      const res = await apiFetch(`/api/hosts/${ip}/history?window=${window}`);
      // Another host or window was selected while this request ran
      if (ip !== state.selectedHostIP || window !== state.chartWindow) return;
      if (!res.ok) {
        let msg = `History is not available (HTTP ${res.status})`;
        try {
          const body = await res.json();
          if (body && body.error) msg = body.error;
        } catch (_) { /* no JSON body */ }
        state.historyPoints = [];
        state.historyLoad = { key: '', at: 0 }; // try again at the next refresh
        drawChartMessage(el.detailSparklineCanvas, msg, true);
        showWindowStats({ p95: null, jitter: null }, window);
        return;
      }
      const points = await res.json();
      state.historyPoints = points || [];
      drawHistoricalChart(el.detailSparklineCanvas, state.historyPoints, windowMs);
      showWindowStats(windowStats(state.historyPoints), window);
    } catch (e) {
      state.historyLoad = { key: '', at: 0 };
      console.error('Failed to load host history:', e);
    }
  }

  function populateHostDetailModal(h) {
    if (!h) return;
    if (el.detailHostIP) el.detailHostIP.textContent = h.ip || state.selectedHostIP || '';
    const defaultSec = state.settings.intervalSec || 60;
    const cidrCfg = state.cidrs.find(c => c.cidr === h.cidr);
    const isCustom = cidrCfg && cidrCfg.intervalSec > 0;
    const intervalVal = isCustom ? cidrCfg.intervalSec : defaultSec;
    const intervalStr = ` · probe interval ${intervalVal}s`;
    el.detailHostAlias.textContent = (h.alias ? `${h.alias} (${h.cidr || 'single host'})` : (h.cidr || 'Single host')) + intervalStr;

    // Status shape and word
    el.detailStatusDot.innerHTML = statusState(statusKind(h));

    // Metrics
    el.detailCurrentRTT.textContent = (h.status === 'UP' && h.latencyMs > 0) ? `${h.latencyMs.toFixed(2)} ms` : '--';
    el.detailMinRTT.textContent = h.minLatencyMs > 0 ? `${h.minLatencyMs.toFixed(2)} ms` : '--';
    el.detailAvgRTT.textContent = h.avgLatencyMs > 0 ? `${h.avgLatencyMs.toFixed(2)} ms` : '--';
    el.detailMaxRTT.textContent = h.maxLatencyMs > 0 ? `${h.maxLatencyMs.toFixed(2)} ms` : '--';
    el.detailLoss.textContent = `${h.packetLoss}%`;
    el.detailPackets.textContent = `${h.sentPackets || 0} / ${h.recvPackets || 0}`;
    el.detailLastSeen.textContent = h.lastSeen ? formatTimeAgo(new Date(h.lastSeen)) : 'None';

    // Latency chart, P95 and jitter of the selected window
    loadHostHistory(h.ip, state.chartWindow);

    // Form inputs (keep unsaved edits across periodic refreshes)
    if (!state.metaFormDirty) {
      setHostMetaForm(h.alias || '', h.notes || '', false);
    }

    // Outage of a DOWN host
    if (h.downSince) {
      el.detailDownSection.style.display = 'flex';
      el.detailDownSince.textContent = `Down since ${formatTime(h.downSince)}`;
      el.detailDownReason.textContent = h.lastError ? `Reason: ${h.lastError}` : 'The host does not reply to probes.';
    } else {
      el.detailDownSection.style.display = 'none';
    }

    // Exclusion Button
    if (h.isExcluded) {
      el.detailExcludeText.textContent = 'Remove exclusion';
    } else {
      el.detailExcludeText.textContent = 'Exclude host';
    }
  }

  async function handleDetailManualPing() {
    if (!state.selectedHostIP) return;
    const ip = state.selectedHostIP;
    try {
      el.btnDetailPingNow.disabled = true;
      el.btnDetailPingNow.textContent = 'Wait for the reply';

      const res = await apiFetch(`/api/hosts/${ip}/ping`, { method: 'POST' });
      if (res.ok) {
        const result = await res.json();
        if (result.Success) {
          showToast(`Reply in ${result.LatencyMs.toFixed(2)} ms`, 'success');
        } else {
          showToast(`No reply: ${result.Error || 'Request timeout'}`, 'error');
        }
        if (state.selectedHostIP === ip) await openHostDetailModal(ip);
      } else {
        showToast(`Probe error: ${await errorText(res)}`, 'error');
      }
    } catch (e) {
      showToast(`Probe error: ${e.message}`, 'error');
    } finally {
      el.btnDetailPingNow.disabled = false;
      el.btnDetailPingNow.textContent = 'Probe now';
      // The button was disabled during the probe, so it lost the focus
      const active = document.activeElement;
      if (state.selectedHostIP === ip && (active === document.body || active === el.btnCloseHostDetailModal)) el.btnDetailPingNow.focus();
    }
  }

  async function handleDetailToggleExclude() {
    if (!state.selectedHostIP || !state.selectedHostData) return;
    const ip = state.selectedHostIP; // the user can close the dialog before the answer
    const isExcl = state.selectedHostData.isExcluded;

    try {
      if (isExcl) {
        // The rule that excludes the host can be a subnet rule
        const rule = state.selectedHostData.exclusionRule || ip;
        if (rule !== ip &&
            !confirm(`${ip} is excluded by the rule ${rule}. Remove this rule? It applies to all hosts in ${rule}.`)) {
          return;
        }
        const res = await apiFetch(`/api/exclusions?rule=${encodeURIComponent(rule)}`, { method: 'DELETE' });
        if (!res.ok) {
          const data = await res.json().catch(() => ({}));
          showToast(data.error || `Failed to remove exclusion rule ${rule} (HTTP ${res.status})`, 'error');
          await fetchExclusions(); // if another person deleted the rule, its row must go
          return;
        }
        showToast(`Exclusion rule ${rule} removed`, 'success');
      } else {
        const res = await apiFetch('/api/exclusions', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            rule: ip,
            reason: 'Manual exclusion from host inspector',
            enabled: true
          })
        });
        if (!res.ok) {
          const data = await res.json().catch(() => ({}));
          showToast(data.error || `Failed to exclude ${ip} (HTTP ${res.status})`, 'error');
          return;
        }
        showToast(`Excluded ${ip} from active monitoring`, 'info');
      }

      await Promise.all([
        fetchExclusions(),
        fetchSubnetsMatrix(),
        fetchHosts(state.currentPage),
        fetchSummary(),
        state.selectedHostIP === ip ? openHostDetailModal(ip) : null
      ]);
    } catch (e) {
      showToast(`Failed to update exclusion: ${e.message}`, 'error');
    }
  }

  async function handleDetailUnenroll() {
    if (!state.selectedHostIP) return;
    const ip = state.selectedHostIP;
    if (!confirm(`Stop monitoring ${ip}? DINIS removes this host. A discovery sweep can add it again.`)) return;

    try {
      const res = await apiFetch(`/api/hosts/${ip}/enrollment`, { method: 'DELETE' });
      if (res.ok || res.status === 404) { // 404: the host is already gone
        if (res.ok) showToast(`DINIS does not monitor ${ip} now`, 'info');
        else showToast(await errorText(res), 'error');
        if (state.selectedHostIP === ip) closeHostDetailModal();
        await Promise.all([
          fetchSubnetsMatrix(),
          fetchHosts(state.currentPage),
          fetchSummary()
        ]);
      } else {
        const data = await res.json().catch(() => ({}));
        showToast(data.error || `DINIS cannot stop monitoring of this host (HTTP ${res.status})`, 'error');
      }
    } catch (e) {
      showToast(`DINIS cannot stop monitoring of this host: ${e.message}`, 'error');
    }
  }

  async function handleSaveHostMeta(e) {
    e.preventDefault();
    if (!state.selectedHostIP || !state.selectedHostData) return;
    const ip = state.selectedHostIP;

    try {
      const res = await apiFetch(`/api/hosts/${ip}/meta`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          alias: el.inputHostAlias.value.trim(),
          notes: el.inputHostNotes.value.trim()
        })
      });

      if (res.ok) {
        showToast('Host metadata saved', 'success');
        fetchHosts(state.currentPage);
        if (state.selectedHostIP === ip) {
          state.metaFormDirty = false;
          rememberValues(el.formHostMeta); // saved, also if the host then does not load
          await openHostDetailModal(ip);
        }
      } else {
        showToast(`Failed to save metadata: ${await errorText(res)}`, 'error');
      }
    } catch (err) {
      showToast(`Failed to save metadata: ${err.message}`, 'error');
    }
  }

  // -------------------------------------------------------------
  // CIDR MANAGEMENT MODAL
  // -------------------------------------------------------------

  function openCIDRModal() {
    renderCIDRTable();
    openModal(el.cidrModal, el.inputCIDR);
  }

  function closeCIDRModal() {
    closeModal(el.cidrModal);
    el.cidrFeedback.textContent = '';
  }

  function renderCIDRTable() {
    keepFocus(el.cidrTableBody, renderCIDRRows);
  }

  function renderCIDRRows() {
    el.cidrTableBody.innerHTML = '';
    if (state.cidrs.length === 0) {
      el.cidrTableBody.innerHTML = `
        <tr>
          <td colspan="6" class="muted">${escapeHtml(missingDataText('cidrs')) || 'No CIDRs configured. Add a subnet above.'}</td>
        </tr>
      `;
      return;
    }

    state.cidrs.forEach(c => {
      const defaultSec = state.settings.intervalSec || 60;
      const isCustom = c.intervalSec && c.intervalSec > 0;
      const intervalLabel = isCustom ? `${c.intervalSec}s` : `Default (${defaultSec}s)`;

      const tr = document.createElement('tr');
      tr.innerHTML = `
        <td><strong class="mono">${escapeHtml(c.cidr)}</strong></td>
        <td>${escapeHtml(c.description || '--')}</td>
        <td>
          <button type="button" class="matrix-interval-badge ${isCustom ? 'custom' : 'default'} nowrap btn-edit-interval-badge" data-cidr="${escapeHtml(c.cidr)}" title="Click to change the probe interval of this subnet">${intervalLabel}</button>
        </td>
        <td><span class="state ${c.enabled ? 'up' : 'excl'}">${statusMark(c.enabled ? 'up' : 'excl')}${c.enabled ? 'Active' : 'Disabled'}</span></td>
        <td class="muted">${c.includeNetAndBcast ? 'Yes' : 'No'}</td>
        <td class="nowrap">
          <button type="button" class="btn quiet btn-edit-cidr" data-cidr="${escapeHtml(c.cidr)}">Edit</button>
          <button type="button" class="btn quiet btn-scan-cidr" data-cidr="${escapeHtml(c.cidr)}" title="Do a discovery sweep of this subnet">Scan</button>
          <button type="button" class="btn quiet danger btn-del-cidr" data-cidr="${escapeHtml(c.cidr)}">Delete</button>
        </td>
      `;

      tr.querySelector('.btn-edit-interval-badge').addEventListener('click', () => {
        openEditCIDRModal(c.cidr);
      });

      tr.querySelector('.btn-edit-cidr').addEventListener('click', () => {
        openEditCIDRModal(c.cidr);
      });

      tr.querySelector('.btn-scan-cidr').addEventListener('click', () => {
        closeCIDRModal();
        triggerDiscovery(c.cidr);
      });

      tr.querySelector('.btn-del-cidr').addEventListener('click', async () => {
        if (confirm(`Remove CIDR ${c.cidr}? Hosts monitored through this entry will no longer be monitored (promoted hosts are kept).`)) {
          // Also after an error: if another person deleted the CIDR, its row must go
          const error = await deleteFromAPI(`/api/cidrs?cidr=${encodeURIComponent(c.cidr)}`);
          if (error) showToast(`Failed to remove CIDR ${c.cidr}: ${error}`, 'error');
          else showToast(`Removed CIDR ${c.cidr}`, 'info');
          await Promise.all([
            fetchCIDRs(),
            fetchSubnetsMatrix(),
            fetchHosts(state.currentPage),
            fetchSummary()
          ]);
        }
      });

      el.cidrTableBody.appendChild(tr);
    });
  }

  // -------------------------------------------------------------
  // EDIT CIDR MODAL
  // -------------------------------------------------------------

  function openEditCIDRModal(cidr) {
    const c = state.cidrs.find(x => x.cidr === cidr);
    if (!c) {
      showToast(`CIDR ${cidr} not found`, 'error');
      return;
    }

    const defaultSec = state.settings.intervalSec || 60;
    if (el.spanGlobalDefaultLabel) {
      el.spanGlobalDefaultLabel.textContent = `${defaultSec}s`;
    }

    if (el.editCIDRValue) el.editCIDRValue.value = c.cidr;
    if (el.editCIDRDesc) el.editCIDRDesc.value = c.description || '';
    if (el.editCIDREnabled) el.editCIDREnabled.checked = c.enabled !== false;
    if (el.editCIDRNetBcast) el.editCIDRNetBcast.checked = !!c.includeNetAndBcast;

    const prefixMatch = c.cidr.match(/\/(\d+)$/);
    const prefixLen = prefixMatch ? parseInt(prefixMatch[1], 10) : 32;
    const isParentNet = prefixLen < 24 && prefixLen >= 0;
    const parentNote = isParentNet ? ' The setting applies to all /24 blocks of this subnet.' : '';

    if (c.intervalSec && c.intervalSec > 0) {
      if (el.radioIntervalCustom) el.radioIntervalCustom.checked = true;
      if (el.editCustomIntervalWrapper) el.editCustomIntervalWrapper.style.display = 'block';
      if (el.editCIDRInterval) el.editCIDRInterval.value = c.intervalSec;
      if (el.editIntervalHint) el.editIntervalHint.textContent = `The probe interval of ${c.cidr} is ${c.intervalSec} seconds.${parentNote}`;
    } else {
      if (el.radioIntervalDefault) el.radioIntervalDefault.checked = true;
      if (el.editCustomIntervalWrapper) el.editCustomIntervalWrapper.style.display = 'none';
      if (el.editCIDRInterval) el.editCIDRInterval.value = '';
      if (el.editIntervalHint) el.editIntervalHint.textContent = `Uses the default interval of ${defaultSec} seconds from Settings.${parentNote}`;
    }

    rememberValues(el.formEditCIDR);
    openModal(el.editCidrModal, el.editCIDRDesc);
  }

  function closeEditCIDRModal() {
    closeModal(el.editCidrModal);
  }

  async function handleSaveEditCIDR(e) {
    e.preventDefault();
    const cidr = el.editCIDRValue.value;
    const desc = el.editCIDRDesc.value.trim();
    const enabled = el.editCIDREnabled.checked;
    const incNetBcast = el.editCIDRNetBcast.checked;
    const isCustom = el.radioIntervalCustom.checked;

    let intervalSec = 0;
    if (isCustom) {
      const parsed = parseFloat(el.editCIDRInterval.value);
      if (isNaN(parsed) || parsed < 0.5) {
        showToast('Please enter a valid interval of at least 0.5 seconds', 'error');
        if (el.editCIDRInterval) el.editCIDRInterval.focus();
        return;
      }
      intervalSec = parsed;
    }

    const payload = {
      cidr: cidr,
      description: desc,
      enabled: enabled,
      includeNetAndBcast: incNetBcast,
      intervalSec: intervalSec
    };

    try {
      const res = await apiFetch('/api/cidrs', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      });

      if (res.ok) {
        const defaultSec = state.settings.intervalSec || 60;
        const msgInterval = intervalSec > 0 ? `${intervalSec}s` : `Default (${defaultSec}s)`;
        showToast(`Updated ${cidr} (Interval: ${msgInterval})`, 'success');
        closeEditCIDRModal();
        await Promise.all([
          fetchCIDRs(),
          fetchSubnetsMatrix(),
          fetchHosts(state.currentPage),
          fetchSummary()
        ]);
        renderCIDRTable();
      } else {
        const data = await res.json();
        showToast(data.error || 'Failed to update subnet', 'error');
      }
    } catch (err) {
      showToast(err.message, 'error');
    }
  }

  function renderSettingsSubnetsList() {
    if (!el.settingsSubnetsList) return;
    keepFocus(el.settingsSubnetsList, renderSettingsSubnetsRows);
  }

  function renderSettingsSubnetsRows() {
    el.settingsSubnetsList.innerHTML = '';

    if (!state.cidrs || state.cidrs.length === 0) {
      el.settingsSubnetsList.innerHTML = `
        <div class="muted small">
          ${escapeHtml(missingDataText('cidrs')) || "No subnets. To add a subnet, click Edit subnets."}
        </div>
      `;
      return;
    }

    const defaultSec = state.settings.intervalSec || 60;
    state.cidrs.forEach(c => {
      const isCustom = c.intervalSec && c.intervalSec > 0;
      const intervalText = isCustom ? `${c.intervalSec}s (own)` : `${defaultSec}s (default)`;

      const item = document.createElement('div');
      item.className = 'settings-subnet-item';
      item.innerHTML = `
        <div class="settings-subnet-info">
          <strong class="mono">${escapeHtml(c.cidr)}</strong>
          ${c.description ? `<span class="muted">${escapeHtml(c.description)}</span>` : ''}
        </div>
        <div class="settings-subnet-actions">
          <span class="muted">${intervalText}</span>
          <button type="button" class="btn quiet btn-settings-edit-cidr" data-cidr="${escapeHtml(c.cidr)}">Edit</button>
        </div>
      `;

      item.querySelector('.btn-settings-edit-cidr').addEventListener('click', (e) => {
        e.preventDefault();
        openEditCIDRModal(c.cidr);
      });

      el.settingsSubnetsList.appendChild(item);
    });
  }

  async function handleAddCIDR(e) {
    e.preventDefault();
    const cidr = el.inputCIDR.value.trim();
    const desc = el.inputCIDRDesc.value.trim();
    const incNetBcast = el.checkIncludeNetBcast.checked;
    const intervalRaw = el.inputCIDRInterval ? el.inputCIDRInterval.value.trim() : '';

    if (!cidr) return;

    const payload = {
      cidr: cidr,
      description: desc,
      includeNetAndBcast: incNetBcast
    };
    if (intervalRaw !== '') {
      const parsedInterval = parseFloat(intervalRaw);
      if (!isNaN(parsedInterval) && parsedInterval > 0) {
        payload.intervalSec = parsedInterval;
      }
    }

    try {
      const res = await apiFetch('/api/cidrs', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      });

      const data = await res.json();
      if (res.ok) {
        showToast(`Added CIDR ${cidr} (${data.totalHosts} total capacity)`, 'success');
        el.inputCIDR.value = '';
        el.inputCIDRDesc.value = '';
        if (el.inputCIDRInterval) el.inputCIDRInterval.value = '';
        el.cidrFeedback.textContent = '';
        rememberValues(el.formAddCIDR);
        await Promise.all([
          fetchCIDRs(),
          fetchSubnetsMatrix(),
          fetchHosts(state.currentPage),
          fetchSummary()
        ]);
      } else {
        el.cidrFeedback.textContent = data.error || 'Invalid CIDR subnet';
      }
    } catch (err) {
      el.cidrFeedback.textContent = err.message;
    }
  }

  // -------------------------------------------------------------
  // EXCLUSIONS MODAL
  // -------------------------------------------------------------

  function openExclusionsModal() {
    renderExclusionTable();
    openModal(el.exclusionsModal, el.inputExclRule);
  }

  function closeExclusionsModal() {
    closeModal(el.exclusionsModal);
  }

  function renderExclusionTable() {
    keepFocus(el.exclusionTableBody, renderExclusionRows);
  }

  function renderExclusionRows() {
    el.exclusionTableBody.innerHTML = '';
    if (state.exclusions.length === 0) {
      el.exclusionTableBody.innerHTML = `
        <tr>
          <td colspan="4" class="muted">${escapeHtml(missingDataText('exclusions')) || 'No IP exclusion rules defined.'}</td>
        </tr>
      `;
      return;
    }

    state.exclusions.forEach(ex => {
      const tr = document.createElement('tr');
      tr.innerHTML = `
        <td><strong class="mono">${escapeHtml(ex.rule)}</strong></td>
        <td>${escapeHtml(ex.reason || 'None provided')}</td>
        <td><span class="state ${ex.enabled ? 'excl' : 'pend'}">${statusMark(ex.enabled ? 'excl' : 'pend')}${ex.enabled ? 'Active' : 'Disabled'}</span></td>
        <td>
          <button type="button" class="btn quiet danger btn-del-excl" data-rule="${escapeHtml(ex.rule)}">Delete</button>
        </td>
      `;

      tr.querySelector('.btn-del-excl').addEventListener('click', async () => {
        // Also after an error: if another person deleted the rule, its row must go
        const error = await deleteFromAPI(`/api/exclusions?rule=${encodeURIComponent(ex.rule)}`);
        if (error) showToast(`Failed to remove exclusion ${ex.rule}: ${error}`, 'error');
        else showToast(`Removed exclusion ${ex.rule}`, 'info');
        await Promise.all([
          fetchExclusions(),
          fetchSubnetsMatrix(),
          fetchHosts(state.currentPage),
          fetchSummary()
        ]);
      });

      el.exclusionTableBody.appendChild(tr);
    });
  }

  async function handleAddExclusion(e) {
    e.preventDefault();
    const rule = el.inputExclRule.value.trim();
    const reason = el.inputExclReason.value.trim();

    if (!rule) return;

    try {
      const res = await apiFetch('/api/exclusions', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          rule: rule,
          reason: reason,
          enabled: true
        })
      });

      if (res.ok) {
        showToast(`Exclusion rule added for ${rule}`, 'success');
        el.inputExclRule.value = '';
        el.inputExclReason.value = '';
        rememberValues(el.formAddExclusion);
        await Promise.all([
          fetchExclusions(),
          fetchSubnetsMatrix(),
          fetchHosts(state.currentPage),
          fetchSummary()
        ]);
      } else {
        showToast(`Failed to add exclusion: ${await errorText(res)}`, 'error');
      }
    } catch (err) {
      showToast(`Failed to add exclusion: ${err.message}`, 'error');
    }
  }

  // -------------------------------------------------------------
  // SETTINGS PAGE
  // -------------------------------------------------------------

  // The fields of the form: the name in /api/settings, and the value of the settings
  const settingsInputs = [
    { input: el.inputDiscoveryInterval, name: 'discoveryIntervalMin', value: s => s.discoveryIntervalMin ?? 240 },
    { input: el.inputInterval, name: 'intervalSec', value: s => s.intervalSec || 60 },
    { input: el.inputTimeout, name: 'timeoutMs', value: s => s.timeoutMs || 1000 },
    { input: el.inputFailThreshold, name: 'failThreshold', value: s => s.failThreshold || 2 },
    { input: el.inputConfirmProbe, name: 'confirmProbeSec', value: s => s.confirmProbeSec ?? 10 },
    { input: el.inputRecoveryThreshold, name: 'recoveryThreshold', value: s => s.recoveryThreshold || 2 },
    { input: el.inputConcurrency, name: 'concurrency', value: s => s.concurrency || 1000 },
    { input: el.inputDownProbeInterval, name: 'downProbeIntervalSec', value: s => s.downProbeIntervalSec ?? 0 }
  ];
  // The value of each field as DINIS has it, by name. Empty until the form has data.
  const serverValues = new Map();
  let savingSettings = false;
  let replacingSettings = false; // an import replaces the configuration

  const sameValue = (a, b) => a === b || (a !== '' && b !== '' && Number(a) === Number(b));

  // The fields that the user changed and did not save
  function changedSettings() {
    return settingsInputs.filter(({ input, name }) => serverValues.has(name) && !sameValue(input.value, serverValues.get(name)));
  }

  function showUnsavedSettings() {
    const changed = changedSettings().length > 0;
    el.settingsUnsaved.hidden = !changed;
    el.navUnsaved.hidden = !changed;
    // Not "disabled": a disabled button loses the focus
    el.btnSaveSettings.setAttribute('aria-disabled', String(!changed || savingSettings));
  }

  function discardSettingsChanges() {
    changedSettings().forEach(({ input, name }) => { input.value = serverValues.get(name); });
    showUnsavedSettings();
  }

  // Gets the settings for the form. A form without changes is disabled until the answer is
  // here, so the user does not start with old values (see fillSettingsForm).
  async function loadSettingsForm() {
    if (changedSettings().length === 0) el.settingsFields.disabled = true;
    if (!await fetchSettings()) {
      showToast(`Failed to load the settings: ${dataKinds.settings.error}`, 'error');
    }
  }

  // Puts the settings of DINIS into the form. A field with a value that is different from its
  // value in "before" keeps it: the user changed that field.
  function fillSettingsForm(before = serverValues) {
    const s = state.settings;
    const discMin = s.discoveryIntervalMin ?? 240;
    const discVal = String(discMin);
    if (!Array.from(el.inputDiscoveryInterval.options).some(opt => opt.value === discVal)) {
      const customOpt = document.createElement('option');
      customOpt.value = discVal;
      customOpt.textContent = `Each ${discMin} minutes (own value)`;
      el.inputDiscoveryInterval.appendChild(customOpt);
    }
    settingsInputs.forEach(({ input, name, value }) => {
      const next = String(value(s));
      const changed = before.has(name) && !sameValue(input.value, before.get(name));
      if (!changed && input.value !== next) input.value = next;
      serverValues.set(name, next);
    });
    if (!replacingSettings) el.settingsFields.disabled = false;
    showUnsavedSettings();
  }

  // The settings are new, so the answer of an older request must not show the old ones again
  function ignoreOpenSettingsRequest() {
    dataKinds.settings.request++;
    dataKinds.settings.latest = Promise.resolve(true);
  }

  async function handleSaveSettings(e) {
    e.preventDefault();
    const changed = changedSettings();
    if (savingSettings || replacingSettings || changed.length === 0) return;

    // Only the changed fields: an old value of a different field must not go to DINIS
    const payload = {};
    changed.forEach(({ input, name }) => {
      payload[name] = name === 'intervalSec' ? parseFloat(input.value) : parseInt(input.value, 10);
    });
    if ('discoveryIntervalMin' in payload) payload.autoDiscovery = payload.discoveryIntervalMin > 0;
    // A field that changes while the request runs keeps its value
    const sent = new Map(settingsInputs.map(({ input, name }) => [name, input.value]));

    savingSettings = true;
    showUnsavedSettings();
    try {
      const res = await apiFetch('/api/settings', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
        // Without a time limit, a request that hangs stops each subsequent Save
        signal: AbortSignal.timeout(60000)
      });

      if (res.ok) {
        const saved = await res.json();
        ignoreOpenSettingsRequest();
        applySettings(saved);
        fillSettingsForm(sent); // DINIS can change a value to its range
        showToast('Settings saved', 'success');
        renderSubnetMatrix();
        fetchSummary();
      } else {
        showToast(`Failed to save settings: ${await errorText(res)}`, 'error');
      }
    } catch (err) {
      showToast(`Failed to save settings: ${err.message}`, 'error');
    } finally {
      savingSettings = false;
      showUnsavedSettings();
    }
  }

  // -------------------------------------------------------------
  // FILE EXPORT AND IMPORT (host CSV, configuration file)
  // -------------------------------------------------------------

  // Downloads an API answer as a file (a plain link cannot send the API token)
  async function downloadFromAPI(url, fallbackName) {
    try {
      const res = await apiFetch(url);
      if (!res.ok) {
        showToast(`Export failed: ${await errorText(res)}`, 'error');
        return;
      }
      const match = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') || '');
      const blobUrl = URL.createObjectURL(await res.blob());
      const a = document.createElement('a');
      a.href = blobUrl;
      a.download = match ? match[1] : fallbackName;
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(blobUrl), 1000);
    } catch (e) {
      showToast(`Export failed: ${e.message}`, 'error');
    }
  }

  async function errorText(res) {
    try {
      const body = await res.json();
      if (body && body.error) return body.error;
    } catch (_) { /* no JSON body */ }
    return `HTTP ${res.status}`;
  }

  // Returns the error, or an empty text if DINIS deleted the item
  async function deleteFromAPI(url) {
    try {
      const res = await apiFetch(url, { method: 'DELETE' });
      return res.ok ? '' : await errorText(res);
    } catch (e) {
      return e.message;
    }
  }

  // Reads the selected file and clears the input, so the same file can be selected again
  async function takeSelectedFile(input) {
    const file = input.files && input.files[0];
    input.value = '';
    return file ? file.text() : null;
  }

  function plural(n, one, many) {
    return `${n} ${n === 1 ? one : many}`;
  }

  function listLines(title, items, total) {
    if (!items || items.length === 0) return '';
    const shown = items.slice(0, 10).map(i => `  • ${i}`).join('\n');
    const more = (total || items.length) > 10 ? `\n  … and ${(total || items.length) - 10} more` : '';
    return `\n${title}:\n${shown}${more}\n`;
  }

  async function handleImportHostsCSV() {
    const text = await takeSelectedFile(el.inputImportHostsCSV);
    if (text === null) return;
    try {
      const post = dryRun => apiFetch(`/api/hosts/import${dryRun ? '?dryRun=true' : ''}`, {
        method: 'POST',
        headers: { 'Content-Type': 'text/csv; charset=utf-8' },
        body: text
      });
      const res = await post(true);
      if (!res.ok) {
        showToast(`Import failed: ${await errorText(res)}`, 'error');
        return;
      }
      const plan = await res.json();
      const summary = `${plural(plan.rows, 'row', 'rows')}: ${plural(plan.updated, 'host changes', 'hosts change')}, ` +
        `${plural(plan.unchanged, 'stays', 'stay')} the same.` +
        listLines('Not monitored (ignored)', plan.unknown, plan.unknownCount) +
        listLines('Invalid rows (ignored)', plan.invalid, plan.invalidCount);
      if (plan.updated === 0) {
        alert(`Nothing to import.\n\n${summary}`);
        return;
      }
      if (!confirm(`Import the alias and notes from this file?\n\n${summary}`)) return;

      const applied = await post(false);
      if (!applied.ok) {
        showToast(`Import failed: ${await errorText(applied)}`, 'error');
        return;
      }
      const result = await applied.json();
      showToast(`Alias and notes of ${plural(result.updated, 'host', 'hosts')} imported`, 'success');
      fetchHosts(state.currentPage);
      if (state.selectedHostIP) openHostDetailModal(state.selectedHostIP);
    } catch (e) {
      showToast(`Import failed: ${e.message}`, 'error');
    }
  }

  // An import replaces the settings. A Save that runs at the same time can write its values
  // after the import, or fill the form with values from before the import. Thus only one of
  // the two runs at a time (handleSaveSettings has the check for the other order).
  function importMustWait() {
    if (!savingSettings) return false;
    showToast('The Save is not complete. Wait. Then import the file again.', 'error');
    return true;
  }

  async function handleImportConfig() {
    const text = await takeSelectedFile(el.inputImportConfig);
    if (text === null || importMustWait()) return;
    try {
      const send = (url, method) => apiFetch(url, {
        method,
        headers: { 'Content-Type': 'application/json' },
        body: text
      });
      const res = await send('/api/config/preview', 'POST');
      if (!res.ok) {
        showToast(`Import failed: ${await errorText(res)}`, 'error');
        return;
      }
      const ch = await res.json();
      if (!ch.valid) {
        alert(`DINIS cannot use this file. Nothing was changed.\n${listLines('Errors', ch.errors)}`);
        return;
      }
      if (ch.total === 0) {
        showToast('The file is the same as the current configuration', 'info');
        return;
      }
      const summary =
        listLines('Subnets added', ch.cidrs.added) +
        listLines('Subnets removed', ch.cidrs.removed) +
        listLines('Subnets changed', ch.cidrs.changed) +
        listLines('Exclusion rules added', ch.exclusions.added) +
        listLines('Exclusion rules removed', ch.exclusions.removed) +
        listLines('Exclusion rules changed', ch.exclusions.changed) +
        listLines('Settings changed', ch.settings) +
        listLines('Notes', ch.notes || []);
      const unsaved = changedSettings().length > 0
        ? '\nYou did not save the changes on the Settings page. The import discards them.\n'
        : '';
      if (!confirm(`Replace the configuration? ${plural(ch.total, 'change', 'changes')}:\n${summary}${unsaved}`)) return;
      if (importMustWait()) return; // a Save started while DINIS read the file

      // Until the new values are here, the form has old values. Thus it is disabled, also if a
      // refresh of the settings answers before the import is complete.
      replacingSettings = true;
      el.settingsFields.disabled = true;
      let applied;
      try {
        applied = await send('/api/config', 'PUT');
      } finally {
        replacingSettings = false;
        ignoreOpenSettingsRequest();
        if (!applied || !applied.ok) fetchSettings(); // it enables the form again
      }
      if (!applied.ok) {
        showToast(`Import failed: ${await errorText(applied)}`, 'error');
        return;
      }
      showToast(`Configuration replaced (${plural(ch.total, 'change', 'changes')})`, 'success');
      discardSettingsChanges();
      await Promise.all([fetchSettings(), fetchCIDRs(), fetchExclusions()]);
      fetchSubnetsMatrix();
      fetchHosts(state.currentPage);
      fetchSummary();
    } catch (e) {
      showToast(`Import failed: ${e.message}`, 'error');
    }
  }

  // The 60-day window needs InfluxDB; without it, DINIS keeps 30 days in memory
  async function updateHistoryTabs() {
    if (!el.chartTab60d) return;
    try {
      const res = await fetch('/health');
      const report = await res.json();
      el.chartTab60d.style.display = report && report.influxdb ? '' : 'none';
    } catch (_) { /* keep the tab */ }
  }

  // -------------------------------------------------------------
  // DISCOVERY HELPERS
  // -------------------------------------------------------------

  // Requests a sweep. If one is already running the server queues this one (HTTP 202).
  async function triggerDiscovery(cidr = '') {
    try {
      el.btnRunDiscovery.disabled = true;
      el.btnDiscoveryText.textContent = 'Discovery in progress';

      const res = await apiFetch('/api/discovery/run', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ cidr })
      });

      if (res.status === 202) {
        // Another sweep is running; this one starts when it finishes
        const data = await res.json();
        showToast(data.message || 'Discovery sweep queued', 'info');
      } else if (!res.ok) {
        const err = await res.json().catch(() => ({ error: `HTTP ${res.status}` }));
        showToast(`Discovery error: ${err.error}`, 'error');
        updateDiscoveryUI();
      }
    } catch (e) {
      showToast(`Failed to trigger discovery: ${e.message}`, 'error');
      updateDiscoveryUI();
    }
  }

  function updateDiscoveryUI() {
    if (state.discoveryStatus.isScanning) {
      el.btnRunDiscovery.disabled = true;
      el.btnDiscoveryText.textContent = 'Discovery in progress';
    } else {
      el.btnRunDiscovery.disabled = false;
      el.btnDiscoveryText.textContent = 'Run discovery';
    }
  }

  // -------------------------------------------------------------
  // UTILITY HELPERS
  // -------------------------------------------------------------

  function showToast(msg, type = 'info') {
    while (el.toastContainer.children.length >= 5) {
      el.toastContainer.firstElementChild.remove();
    }
    const toast = document.createElement('div');
    toast.className = `toast toast-${type}`;
    // An error and a success have a shape, not only their text
    if (type === 'error') toast.innerHTML = statusMark('down');
    else if (type === 'success') toast.innerHTML = statusMark('up');
    toast.appendChild(document.createTextNode(msg));
    el.toastContainer.appendChild(toast);
    setTimeout(() => toast.remove(), 4000);
  }

  function parseIPv4(ipStr) {
    if (!ipStr) return null;
    const parts = ipStr.split('.').map(Number);
    if (parts.length !== 4 || parts.some(p => isNaN(p) || p < 0 || p > 255)) return null;
    return ((parts[0] << 24) >>> 0) + (parts[1] << 16) + (parts[2] << 8) + parts[3];
  }

  function findParentCIDR(blockCidr) {
    if (!blockCidr || !state.cidrs) return null;
    const [ipPart] = blockCidr.split('/');
    const ipUint = parseIPv4(ipPart);
    if (ipUint === null) return null;

    let bestMatch = null;
    let maxPrefix = -1;

    for (const c of state.cidrs) {
      if (!c.cidr) continue;
      const [netStr, maskStr] = c.cidr.split('/');
      const netUint = parseIPv4(netStr);
      const prefix = parseInt(maskStr, 10);
      if (netUint === null || isNaN(prefix) || prefix < 0 || prefix > 32) continue;

      const mask = prefix === 0 ? 0 : (~((1 << (32 - prefix)) - 1)) >>> 0;
      if ((ipUint & mask) === (netUint & mask)) {
        if (prefix > maxPrefix) {
          maxPrefix = prefix;
          bestMatch = c;
        }
      }
    }
    return bestMatch;
  }

  function escapeHtml(str) {
    if (!str) return '';
    return String(str)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#039;');
  }

  function formatTimeAgo(date) {
    const sec = Math.floor((new Date() - date) / 1000);
    if (sec < 5) return 'Just now';
    if (sec < 60) return `${sec}s ago`;
    if (sec < 3600) return `${Math.floor(sec / 60)}m ago`;
    if (sec < 86400) return `${Math.floor(sec / 3600)}h ago`;
    return `${Math.floor(sec / 86400)}d ago`;
  }

  // The time, with the date if it is not today
  function formatTime(value) {
    const date = new Date(value);
    return date.toDateString() === new Date().toDateString() ? date.toLocaleTimeString() : date.toLocaleString();
  }

  // Start app on DOMContentLoaded
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
