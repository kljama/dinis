/**
 * DINIS — Enterprise-Scale ICMP Network Monitor Web Application
 * Handles 20,000+ monitored endpoints with Subnet Heatmaps, Exception Queues,
 * Time-Series Rollups, and Virtualized Rendering.
 */

(function() {
  'use strict';

  // Application State
  const state = {
    currentView: 'matrix', // 'matrix', 'outliers', 'explorer'
    hosts: new Map(),      // IP -> Host object (current page / cache)
    subnetsMatrix: [],     // SubnetMatrixBlock[]
    outliers: [],          // OutlierHost[]
    summary: null,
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
    activeAlerts: [],
    alertHistory: [],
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
    // Header & KPIs
    liveStatusBadge: document.getElementById('liveStatusBadge'),
    liveStatusText: document.getElementById('liveStatusText'),
    loadErrorBanner: document.getElementById('loadErrorBanner'),
    loadErrorDesc: document.getElementById('loadErrorDesc'),
    btnRunDiscovery: document.getElementById('btnRunDiscovery'),
    discRadarIcon: document.getElementById('discRadarIcon'),
    btnDiscoveryText: document.getElementById('btnDiscoveryText'),
    kpiTotal: document.getElementById('kpiTotal'),
    kpiCidrCount: document.getElementById('kpiCidrCount'),
    kpiUp: document.getElementById('kpiUp'),
    kpiHealthRate: document.getElementById('kpiHealthRate'),
    kpiDown: document.getElementById('kpiDown'),
    kpiUnackCount: document.getElementById('kpiUnackCount'),
    kpiAlerts: document.getElementById('kpiAlerts'),
    kpiAvgLatency: document.getElementById('kpiAvgLatency'),
    kpiPacingContainer: document.getElementById('kpiPacingContainer'),
    kpiPacingRate: document.getElementById('kpiPacingRate'),
    kpiExcluded: document.getElementById('kpiExcluded'),
    kpiExclRuleCount: document.getElementById('kpiExclRuleCount'),
    cardKpiDown: document.getElementById('cardKpiDown'),
    cardKpiAlerts: document.getElementById('cardKpiAlerts'),
    btnQuickAckAll: document.getElementById('btnQuickAckAll'),
    navAlertBadge: document.getElementById('navAlertBadge'),
    unackAlertBanner: document.getElementById('unackAlertBanner'),
    bannerAlertTitle: document.getElementById('bannerAlertTitle'),
    bannerAlertDesc: document.getElementById('bannerAlertDesc'),
    btnBannerViewAlerts: document.getElementById('btnBannerViewAlerts'),
    btnBannerAckAll: document.getElementById('btnBannerAckAll'),

    // Master Navigation Tabs
    tabViewMatrix: document.getElementById('tabViewMatrix'),
    tabViewOutliers: document.getElementById('tabViewOutliers'),
    tabViewExplorer: document.getElementById('tabViewExplorer'),
    outliersCountBadge: document.getElementById('outliersCountBadge'),
    viewMatrixSection: document.getElementById('viewMatrixSection'),
    viewOutliersSection: document.getElementById('viewOutliersSection'),
    viewExplorerSection: document.getElementById('viewExplorerSection'),

    // View 1: Subnet Matrix
    matrixGridContainer: document.getElementById('matrixGridContainer'),
    matrixSubnetCount: document.getElementById('matrixSubnetCount'),

    // View 2: Outliers Board
    outliersTableBody: document.getElementById('outliersTableBody'),
    btnRefreshOutliers: document.getElementById('btnRefreshOutliers'),

    // View 3: Explorer Toolbar & Controls
    hostSearchInput: document.getElementById('hostSearchInput'),
    btnClearSearch: document.getElementById('btnClearSearch'),
    filterChips: document.querySelectorAll('.filter-chips .chip'),
    countAll: document.getElementById('countAll'),
    countDown: document.getElementById('countDown'),
    countAck: document.getElementById('countAck'),
    countUp: document.getElementById('countUp'),
    countExcluded: document.getElementById('countExcluded'),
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

    // Header buttons
    btnOpenAlerts: document.getElementById('btnOpenAlerts'),
    btnOpenCIDR: document.getElementById('btnOpenCIDR'),
    btnOpenExclusions: document.getElementById('btnOpenExclusions'),
    btnOpenSettings: document.getElementById('btnOpenSettings'),

    // Alerts Drawer
    alertsDrawer: document.getElementById('alertsDrawer'),
    btnCloseAlertsDrawer: document.getElementById('btnCloseAlertsDrawer'),
    drawerAlertCount: document.getElementById('drawerAlertCount'),
    alertsSummaryCount: document.getElementById('alertsSummaryCount'),
    btnDrawerAckAll: document.getElementById('btnDrawerAckAll'),
    activeAlertsList: document.getElementById('activeAlertsList'),
    alertHistoryList: document.getElementById('alertHistoryList'),
    drawerTabs: document.querySelectorAll('.drawer-tab'),
    tabActiveAlerts: document.getElementById('tabActiveAlerts'),
    tabAlertHistory: document.getElementById('tabAlertHistory'),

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

    // Acknowledge Modal
    ackModal: document.getElementById('ackModal'),
    btnCloseAckModal: document.getElementById('btnCloseAckModal'),
    btnCancelAck: document.getElementById('btnCancelAck'),
    formAcknowledgeAlert: document.getElementById('formAcknowledgeAlert'),
    ackTargetIP: document.getElementById('ackTargetIP'),
    ackTargetID: document.getElementById('ackTargetID'),
    ackModalTargetInfo: document.getElementById('ackModalTargetInfo'),
    inputAckBy: document.getElementById('inputAckBy'),
    inputAckNote: document.getElementById('inputAckNote'),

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
    detailAlertSection: document.getElementById('detailAlertSection'),
    detailAlertTitle: document.getElementById('detailAlertTitle'),
    detailAlertBadge: document.getElementById('detailAlertBadge'),
    detailAlertMsg: document.getElementById('detailAlertMsg'),
    detailAckInfo: document.getElementById('detailAckInfo'),
    btnDetailAck: document.getElementById('btnDetailAck'),
    btnDetailPingNow: document.getElementById('btnDetailPingNow'),
    btnDetailToggleExclude: document.getElementById('btnDetailToggleExclude'),
    btnDetailUnenroll: document.getElementById('btnDetailUnenroll'),
    detailExcludeText: document.getElementById('detailExcludeText'),
    formHostMeta: document.getElementById('formHostMeta'),
    inputHostAlias: document.getElementById('inputHostAlias'),
    inputHostNotes: document.getElementById('inputHostNotes'),
    btnSaveHostMeta: document.getElementById('btnSaveHostMeta'),

    // Settings Modal
    settingsModal: document.getElementById('settingsModal'),
    btnCloseSettingsModal: document.getElementById('btnCloseSettingsModal'),
    btnCancelSettings: document.getElementById('btnCancelSettings'),
    formSettings: document.getElementById('formSettings'),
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

    // Refresh the visible view as soon as a backgrounded tab becomes visible again
    document.addEventListener('visibilitychange', () => {
      if (!document.hidden) {
        scheduleRefresh('summary', currentViewKind(), 'alerts', ...failedKinds());
      }
    });

    // Periodic auto-sync (every 3 seconds) of the active view only, paused while the tab is hidden.
    // The summary and the events of alerts come over SSE. While SSE is down, the summary and the
    // alert list are polled.
    // Data that did not load is requested again until it loads.
    setInterval(() => {
      if (document.hidden) return;
      const kinds = [currentViewKind(), ...failedKinds()];
      if (!state.sseConnected) kinds.push('summary', 'alerts');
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
    setInterval(updateAlertDurations, 1000);

    // After the start of the refresh: one slow answer must not stop the refresh of the other data
    connectSSE();
    await loadAll();
  }

  // Coalesced data refresh. SSE events and polling request refreshes by kind; requests are
  // batched into at most one round per second, and a fetch never overlaps itself. Without
  // this, every host state change or alert event triggered several full-snapshot fetches,
  // flooding the server during mass outages.
  const REFRESH_INTERVAL_MS = 1000;
  const refreshFetchers = {
    summary: () => fetchSummary(),
    matrix: () => fetchSubnetsMatrix(),
    outliers: () => fetchOutliers(),
    hosts: () => fetchHosts(state.currentPage),
    alerts: () => fetchAlerts(),
    alertHistory: () => fetchAlertHistory(),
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

  function currentViewKind() {
    if (state.currentView === 'matrix') return 'matrix';
    if (state.currentView === 'outliers') return 'outliers';
    if (state.currentView === 'explorer') return 'hosts';
    return null;
  }

  // Master View Navigation
  function switchView(viewName) {
    state.currentView = viewName;

    // Update Tab Styles
    el.tabViewMatrix.classList.toggle('active', viewName === 'matrix');
    el.tabViewOutliers.classList.toggle('active', viewName === 'outliers');
    el.tabViewExplorer.classList.toggle('active', viewName === 'explorer');

    // Toggle Section Visibility
    el.viewMatrixSection.style.display = (viewName === 'matrix') ? 'block' : 'none';
    el.viewOutliersSection.style.display = (viewName === 'outliers') ? 'block' : 'none';
    el.viewExplorerSection.style.display = (viewName === 'explorer') ? 'block' : 'none';

    // Trigger on-demand data loads
    if (viewName === 'matrix') {
      fetchSubnetsMatrix();
    } else if (viewName === 'outliers') {
      fetchOutliers();
    } else if (viewName === 'explorer') {
      fetchHosts(state.currentPage);
    }
  }

  // Event Listeners
  function setupEventListeners() {
    // Master view navigation
    el.tabViewMatrix.addEventListener('click', () => switchView('matrix'));
    el.tabViewOutliers.addEventListener('click', () => switchView('outliers'));
    el.tabViewExplorer.addEventListener('click', () => switchView('explorer'));

    // Subnet matrix: delegated hover and click handling (see matrixCellsByIP)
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

    // Outliers refresh
    if (el.btnRefreshOutliers) {
      el.btnRefreshOutliers.addEventListener('click', () => fetchOutliers());
    }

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
        el.filterChips.forEach(c => c.classList.remove('active'));
        chip.classList.add('active');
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
      el.btnViewGrid.classList.add('active');
      el.btnViewTable.classList.remove('active');
      renderHosts();
    });

    el.btnViewTable.addEventListener('click', () => {
      state.viewMode = 'table';
      el.btnViewTable.classList.add('active');
      el.btnViewGrid.classList.remove('active');
      renderHosts();
    });

    // Discovery Button
    el.btnRunDiscovery.addEventListener('click', () => triggerDiscovery());

    // Alerts Drawer
    el.btnOpenAlerts.addEventListener('click', openAlertsDrawer);
    el.btnCloseAlertsDrawer.addEventListener('click', closeAlertsDrawer);
    if (el.btnBannerViewAlerts) el.btnBannerViewAlerts.addEventListener('click', openAlertsDrawer);

    el.drawerTabs.forEach(tab => {
      tab.addEventListener('click', () => {
        el.drawerTabs.forEach(t => t.classList.remove('active'));
        tab.classList.add('active');
        const tabName = tab.dataset.tab;
        if (tabName === 'activeAlerts') {
          if (el.tabActiveAlerts) el.tabActiveAlerts.style.display = 'block';
          if (el.tabAlertHistory) el.tabAlertHistory.style.display = 'none';
          fetchAlerts();
        } else {
          if (el.tabActiveAlerts) el.tabActiveAlerts.style.display = 'none';
          if (el.tabAlertHistory) el.tabAlertHistory.style.display = 'block';
          fetchAlertHistory();
        }
      });
    });

    // Quick Acknowledge All
    if (el.btnQuickAckAll) el.btnQuickAckAll.addEventListener('click', handleAcknowledgeAll);
    if (el.btnBannerAckAll) el.btnBannerAckAll.addEventListener('click', handleAcknowledgeAll);
    if (el.btnDrawerAckAll) el.btnDrawerAckAll.addEventListener('click', handleAcknowledgeAll);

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
          if (el.editIntervalHint) el.editIntervalHint.textContent = `Subnet inherits the global fallback interval of ${defaultSec} seconds from Settings.`;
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
          if (el.editIntervalHint) el.editIntervalHint.textContent = 'Custom interval: probes for this subnet will dispatch at this rate.';
          if (el.editCIDRInterval) el.editCIDRInterval.focus();
        }
      });
    }
    if (el.btnSettingsOpenSubnets) {
      el.btnSettingsOpenSubnets.addEventListener('click', () => {
        closeSettingsModal();
        openCIDRModal();
      });
    }

    // Exclusions Modal
    el.btnOpenExclusions.addEventListener('click', openExclusionsModal);
    el.btnCloseExclusionsModal.addEventListener('click', closeExclusionsModal);
    el.formAddExclusion.addEventListener('submit', handleAddExclusion);

    // Settings Modal
    el.btnOpenSettings.addEventListener('click', openSettingsModal);
    el.btnCloseSettingsModal.addEventListener('click', closeSettingsModal);
    el.btnCancelSettings.addEventListener('click', closeSettingsModal);
    el.formSettings.addEventListener('submit', handleSaveSettings);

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
    el.btnDetailAck.addEventListener('click', () => {
      if (state.selectedHostIP) {
        const alt = state.activeAlerts.find(a => a.ip === state.selectedHostIP);
        openAcknowledgeModal(state.selectedHostIP, alt ? alt.id : '');
      }
    });

    // Historical Time Window Selector Tabs
    if (el.detailWindowTabs) {
      el.detailWindowTabs.querySelectorAll('.chart-tab').forEach(tab => {
        tab.addEventListener('click', () => {
          el.detailWindowTabs.querySelectorAll('.chart-tab').forEach(t => t.classList.remove('active'));
          tab.classList.add('active');
          state.chartWindow = tab.dataset.window;
          state.historyLoad = { key: '', at: 0 };
          showWindowStats({ p95: null, jitter: null }, state.chartWindow);
          loadHostHistory(state.selectedHostIP, state.chartWindow);
        });
      });
    }

    // Acknowledge Modal
    el.btnCloseAckModal.addEventListener('click', closeAckModal);
    el.btnCancelAck.addEventListener('click', closeAckModal);
    el.formAcknowledgeAlert.addEventListener('submit', handleConfirmAcknowledge);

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

  function markSSEDisconnected() {
    state.sseConnected = false;
    el.liveStatusBadge.classList.add('disconnected');
    el.liveStatusText.textContent = 'RECONNECTING...';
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
      el.liveStatusBadge.classList.remove('disconnected');
      el.liveStatusText.textContent = 'LIVE PROBING';
      scheduleRefresh('alerts'); // an alert can have changed before the stream was open
    };

    sse.onerror = () => {
      // The browser's own auto-reconnect would reuse the spent ticket; reconnect ourselves
      if (token) sse.close();
      markSSEDisconnected();
    };

    sse.addEventListener('desync', () => {
      console.warn('SSE desync event received, performing full state refresh');
      scheduleRefresh('summary', currentViewKind(), 'alerts');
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
        const kinds = ['alerts'];
        if (state.currentView === 'matrix' || state.currentView === 'outliers') {
          kinds.push(currentViewKind());
        }
        scheduleRefresh(...kinds);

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
      showToast('Subnet discovery scan started...', 'info');
    });

    sse.addEventListener('discovery_completed', (e) => {
      try {
        const payload = JSON.parse(e.data);
        state.discoveryStatus = payload.status;
        updateDiscoveryUI();
        showToast(`Discovery finished: ${payload.discoveredOnline} active hosts found.`, 'success');
        scheduleRefresh('matrix', 'hosts');
        fetchCIDRs();
      } catch (err) {
        console.error('Failed to parse discovery_completed:', err);
      }
    });

    sse.addEventListener('alert_fired', () => {
      scheduleRefresh('alerts', 'outliers');
    });

    sse.addEventListener('alert_acknowledged', () => {
      scheduleRefresh('alerts', 'outliers', currentViewKind());
    });

    sse.addEventListener('alert_resolved', () => {
      scheduleRefresh('alerts', 'alertHistory', 'outliers');
    });
  }

  // Throttled RAF render trigger
  function scheduleRender() {
    if (state.renderPending) return;
    state.renderPending = true;
    requestAnimationFrame(() => {
      state.renderPending = false;
      renderKPIs();
      if (state.currentView === 'explorer') {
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
    }
    if (el.modalAuth) {
      el.modalAuth.style.display = 'flex';
    }
  }

  function closeAuthModal() {
    if (el.modalAuth) {
      el.modalAuth.style.display = 'none';
    }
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
  function newDataKind(label, render) {
    return { label, render, request: 0, latest: null, loadedAt: 0, error: '' };
  }

  const dataKinds = {
    summary: newDataKind('summary', () => renderKPIs()),
    matrix: newDataKind('subnet heatmap', () => renderSubnetMatrix()),
    outliers: newDataKind('outliers', () => renderOutliers()),
    hosts: newDataKind('hosts', () => renderHosts()),
    alerts: newDataKind('alerts', () => renderAlertsDrawer()),
    alertHistory: newDataKind('alert history', () => renderAlertHistory()),
    settings: newDataKind('settings', () => {}),
    discovery: newDataKind('discovery', () => {}),
    cidrs: newDataKind('subnets', () => { renderCIDRTable(); renderSettingsSubnetsList(); renderKPIs(); }),
    exclusions: newDataKind('exclusions', () => { renderExclusionTable(); renderKPIs(); })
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
    try {
      // Without a time limit, a request that hangs stops the refresh of its kind of data
      const res = await apiFetch(url, { signal: AbortSignal.timeout(60000) });
      if (!res.ok) {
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
        apply(data);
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

  // An empty list has a meaning (for example "no alerts") only if the last request worked. If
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
    const age = oldest ? `The oldest data is from ${new Date(oldest).toLocaleTimeString()}.` : 'Some data was never loaded.';
    el.loadErrorDesc.textContent = `Not loaded: ${reasons}. ${age} The page tries again automatically.`;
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
      fetchOutliers(),
      fetchHosts(1),
      fetchAlerts()
    ]);
    renderAll(); // some parts show two kinds of data
  }

  function fetchSummary() {
    return loadData('summary', '/api/summary', data => {
      state.summary = data;
      renderKPIs();
    });
  }

  function fetchSettings() {
    return loadData('settings', '/api/settings', data => {
      state.settings = data;
      renderCIDRTable(); // it shows the default interval
      renderSettingsSubnetsList();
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

  function fetchOutliers() {
    return loadData('outliers', '/api/outliers?limit=50', data => {
      state.outliers = data || [];
      renderOutliers();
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
      renderHosts();
      updatePaginationUI();
    });
  }

  function fetchAlerts() {
    return loadData('alerts', '/api/alerts', data => {
      state.activeAlerts = data || [];
      updateAlertStarts();
      renderAlertsDrawer();
      renderKPIs();
    });
  }

  function fetchAlertHistory() {
    return loadData('alertHistory', '/api/alerts/history', data => {
      state.alertHistory = data || [];
      renderAlertHistory();
    });
  }

  // -------------------------------------------------------------
  // RENDERING FUNCTIONS
  // -------------------------------------------------------------

  function renderAll() {
    try { renderKPIs(); } catch (e) { console.error('renderKPIs error:', e); }
    try { renderSubnetMatrix(); } catch (e) { console.error('renderSubnetMatrix error:', e); }
    try { renderOutliers(); } catch (e) { console.error('renderOutliers error:', e); }
    try { renderHosts(); } catch (e) { console.error('renderHosts error:', e); }
    try { renderCIDRTable(); } catch (e) { console.error('renderCIDRTable error:', e); }
    try { renderExclusionTable(); } catch (e) { console.error('renderExclusionTable error:', e); }
  }

  function renderKPIs() {
    const s = state.summary;
    if (!s) return;

    el.kpiTotal.textContent = s.totalTargets.toLocaleString();
    el.kpiCidrCount.textContent = `${dataKinds.cidrs.loadedAt ? state.cidrs.length : '--'} Subnets (${s.subnetCapacity.toLocaleString()} Capacity)`;

    el.kpiUp.textContent = s.upCount.toLocaleString();
    const activeTotal = s.upCount + s.downCount;
    const healthRate = activeTotal > 0 ? ((s.upCount / activeTotal) * 100).toFixed(1) : '100.0';
    el.kpiHealthRate.textContent = `${healthRate}% Reachability`;

    el.kpiDown.textContent = s.downCount.toLocaleString();
    el.kpiUnackCount.textContent = `${s.alertsUnack} Unacknowledged`;

    el.kpiAlerts.textContent = s.alertsActive.toLocaleString();
    el.kpiAvgLatency.textContent = s.avgLatencyMs > 0 ? `${s.avgLatencyMs.toFixed(2)} ms` : '--';

    if (s.packetsPerSec > 0) {
      el.kpiPacingRate.textContent = `${s.packetsPerSec} pkts/sec (${s.pacedDelayMs}ms pace)`;
    } else {
      el.kpiPacingRate.textContent = 'Paced across interval';
    }

    el.kpiExcluded.textContent = s.excludedCount.toLocaleString();
    el.kpiExclRuleCount.textContent = `${dataKinds.exclusions.loadedAt ? state.exclusions.length : '--'} Rules Applied`;

    // Filter Chip Badge Counts
    if (el.countAll) el.countAll.textContent = (s.totalTargets || 0).toLocaleString();
    // The "down" filter lists unacknowledged DOWN hosts; acknowledged ones have their own chip
    if (el.countDown) el.countDown.textContent = Math.max(0, (s.downCount || 0) - (s.ackCount || 0)).toLocaleString();
    if (el.countAck) el.countAck.textContent = (s.ackCount ?? (s.alertsActive - s.alertsUnack) ?? 0).toLocaleString();
    if (el.countUp) el.countUp.textContent = (s.upCount || 0).toLocaleString();
    if (el.countExcluded) el.countExcluded.textContent = (s.excludedCount || 0).toLocaleString();

    // Alert Banner & Badges
    if (s.alertsUnack > 0) {
      el.unackAlertBanner.style.display = 'flex';
      el.bannerAlertTitle.textContent = `${s.alertsUnack} Unacknowledged Host Outage${s.alertsUnack === 1 ? '' : 's'} Detected!`;
      el.btnQuickAckAll.style.display = 'inline-block';
      el.navAlertBadge.style.display = 'inline-block';
      el.navAlertBadge.textContent = s.alertsUnack;
    } else {
      el.unackAlertBanner.style.display = 'none';
      el.btnQuickAckAll.style.display = 'none';
      el.navAlertBadge.style.display = 'none';
    }

    // Outlier Tab Badge
    if (state.outliers.length > 0) {
      el.outliersCountBadge.style.display = 'inline-block';
      el.outliersCountBadge.textContent = state.outliers.length;
    } else {
      el.outliersCountBadge.style.display = 'none';
    }
  }

  // -------------------------------------------------------------
  // VIEW 1: Subnet Heatmap Matrix (/24 256-Grid)
  // -------------------------------------------------------------

  // With more red cells in the heatmap than this, they do not pulse. Acknowledged hosts do not
  // count: their cells are amber and never pulse.
  const MAX_PULSING_CELLS = 100;

  function renderSubnetMatrix() {
    const blocks = state.subnetsMatrix || [];

    let down = 0;
    matrixCellsByIP.clear();
    blocks.forEach(block => {
      (block.cells ?? block.Cells ?? []).forEach(cell => {
        const ip = cell.ip ?? cell.IP;
        if (ip) matrixCellsByIP.set(ip, cell);
        if (getCellClass(cell) === 'cell-down') down++;
      });
    });
    el.matrixGridContainer.classList.toggle('many-down', down > MAX_PULSING_CELLS);

    el.matrixSubnetCount.textContent = `${blocks.length} Subnet${blocks.length === 1 ? '' : 's'} Monitored`;

    if (blocks.length === 0) {
      const missing = missingDataText('matrix');
      if (missing) el.matrixSubnetCount.textContent = '-- Subnets Monitored';
      hoveredMatrixEl = null;
      hideMatrixTooltip();
      el.matrixGridContainer.innerHTML = `
        <div class="empty-state" style="grid-column: 1 / -1;">
          <div class="empty-icon">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
              <path stroke-linecap="round" stroke-linejoin="round" d="M12 4v16m8-8H4" />
            </svg>
          </div>
          <h3>${missing ? escapeHtml(missing) : 'No subnets configured yet'}</h3>
          <p>${missing ? '' : 'Add a CIDR block to begin high-density subnet matrix monitoring.'}</p>
        </div>
      `;
      return;
    }

    const emptyState = el.matrixGridContainer.querySelector('.empty-state');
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
    const alertAck = cellData.alertAck ?? cellData.AlertAck ?? false;

    if (status === 'DOWN') {
      return alertAck ? 'cell-ack' : 'cell-down';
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
    const badgeTitle = isSubBlock
      ? `Ping interval: ${intervalVal}s ${isCustom ? `(Custom override inherited from ${parentCidr})` : `(Global default inherited from ${parentCidr})`}. Click to edit parent subnet.`
      : `Ping interval: ${intervalVal}s ${isCustom ? '(Custom override)' : '(Global default)'}. Click to edit subnet.`;

    const intervalBadgeHtml = `<button type="button" class="matrix-interval-badge ${isCustom ? 'custom' : 'default'}" data-cidr="${escapeHtml(parentCidr)}" title="${escapeHtml(badgeTitle)}">⏱️ ${intervalVal}s</button>`;

    const healthClass = healthPct >= 99.0 ? 'good' : (healthPct >= 80.0 ? 'warn' : 'bad');

    const parentDesc = (cidrCfg && cidrCfg.description) || block.parentDescription || block.ParentDescription || '';
    const parentLabelHtml = isSubBlock
      ? `<span class="matrix-parent-label text-xs font-mono" title="Part of parent subnet ${escapeHtml(parentCidr)}${parentDesc ? ' (' + escapeHtml(parentDesc) + ')' : ''}">(part of ${escapeHtml(parentCidr)})</span>`
      : '';

    card.innerHTML = `
      <div class="matrix-card-header">
        <div class="matrix-card-title">
          <div class="d-flex align-center gap-2 flex-wrap">
            <span class="matrix-cidr-label">${escapeHtml(cidr)}</span>
            ${parentLabelHtml}
            ${intervalBadgeHtml}
          </div>
          <span class="matrix-cidr-stats">${onlineCount} UP · ${offlineCount} DOWN · ${avgLatencyMs ? avgLatencyMs.toFixed(1) + 'ms' : '--'} avg (${cells.length} discovered)</span>
        </div>
        <span class="matrix-health-pill ${healthClass}">${healthPct.toFixed(1)}% Health</span>
      </div>
      <div class="matrix-cells-grid"></div>
    `;

    renderMatrixCells(card, cells);
    return card;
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
      badge.textContent = `⏱️ ${intervalVal}s`;
      badge.dataset.cidr = parentCidr;
      badge.title = isSubBlock
        ? `Ping interval: ${intervalVal}s ${isCustom ? `(Custom override inherited from ${parentCidr})` : `(Global default inherited from ${parentCidr})`}. Click to edit parent subnet.`
        : `Ping interval: ${intervalVal}s ${isCustom ? '(Custom override)' : '(Global default)'}. Click to edit subnet.`;
    }

    const statsEl = card.querySelector('.matrix-cidr-stats');
    if (statsEl) {
      statsEl.textContent = `${onlineCount} UP · ${offlineCount} DOWN · ${avgLatencyMs ? avgLatencyMs.toFixed(1) + 'ms' : '--'} avg (${cells.length} discovered)`;
    }

    const healthPill = card.querySelector('.matrix-health-pill');
    if (healthPill) {
      const healthClass = healthPct >= 99.0 ? 'good' : (healthPct >= 80.0 ? 'warn' : 'bad');
      healthPill.className = `matrix-health-pill ${healthClass}`;
      healthPill.textContent = `${healthPct.toFixed(1)}% Health`;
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
      <div class="matrix-cell ${getCellClass(cellData)}" style="width: 20px; height: 20px; flex-shrink: 0;"></div>
      <div class="d-flex align-center justify-between flex-1 font-mono text-xs">
        <strong>${escapeHtml(ip)} <span class="text-muted font-normal">${aliasText}</span></strong>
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
      <strong class="font-mono">${escapeHtml(ip)}</strong>
      ${alias ? `<span>${escapeHtml(alias)}</span>` : ''}
      <span class="text-xs text-muted">RTT: <strong>${rtt}</strong> · ${loss}</span>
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
  // VIEW 2: Outliers & Exception Board
  // -------------------------------------------------------------

  function renderOutliers() {
    el.outliersTableBody.innerHTML = '';
    const list = state.outliers || [];

    if (list.length === 0) {
      el.outliersTableBody.innerHTML = `
        <tr>
          <td colspan="9" style="text-align: center; padding: 3rem 1rem; color: var(--text-muted);">
            ${escapeHtml(missingDataText('outliers')) || '🎉 Zero outliers or degraded hosts detected! All systems operate at peak reachability and latency.'}
          </td>
        </tr>
      `;
      return;
    }

    list.forEach(o => {
      const tr = document.createElement('tr');

      const severity = o.severity ?? o.Severity ?? 'DEGRADED';
      const ip = o.ip ?? o.IP ?? '';
      const alias = o.alias ?? o.Alias ?? '';
      const subnet = o.subnet ?? o.Subnet ?? '';
      const packetLossPct = o.packetLossPct ?? o.PacketLossPct ?? 0;
      const avgLatencyMs = o.avgLatencyMs ?? o.AvgLatencyMs ?? 0;
      const p95LatencyMs = o.p95LatencyMs ?? o.P95LatencyMs ?? 0;
      const jitterMs = o.jitterMs ?? o.JitterMs ?? 0;
      const sampleCount = o.sampleCount ?? o.SampleCount ?? 0;

      let sevClass = 'severity-degraded';
      if (severity === 'CRITICAL') sevClass = 'severity-critical';
      else if (severity === 'WARNING') sevClass = 'severity-warning';

      tr.innerHTML = `
        <td><span class="severity-pill ${sevClass}">${escapeHtml(severity)}</span></td>
        <td>
          <strong class="font-mono">${escapeHtml(ip)}</strong>
          ${alias ? `<div class="text-xs text-muted font-sans">${escapeHtml(alias)}</div>` : ''}
        </td>
        <td class="text-muted font-mono text-xs">${escapeHtml(subnet || '--')}</td>
        <td class="font-mono ${packetLossPct > 0 ? 'text-down' : ''}"><strong>${packetLossPct.toFixed(1)}%</strong></td>
        <td class="font-mono">${avgLatencyMs ? avgLatencyMs.toFixed(2) + ' ms' : '--'}</td>
        <td class="font-mono"><strong>${p95LatencyMs ? p95LatencyMs.toFixed(2) + ' ms' : '--'}</strong></td>
        <td class="font-mono">${jitterMs > 0 ? jitterMs.toFixed(2) + ' ms' : '--'}</td>
        <td class="text-xs text-muted">${sampleCount} probes</td>
        <td>
          <button class="btn btn-sm btn-outline btn-outlier-inspect" data-ip="${escapeHtml(ip)}">Inspect Host</button>
        </td>
      `;

      tr.querySelector('.btn-outlier-inspect').addEventListener('click', (e) => {
        e.stopPropagation();
        openHostDetailModal(ip);
      });
      tr.addEventListener('click', () => openHostDetailModal(ip));

      el.outliersTableBody.appendChild(tr);
    });
  }

  // -------------------------------------------------------------
  // VIEW 3: Host Explorer (List & Cards)
  // -------------------------------------------------------------

  function renderHosts() {
    let list = Array.from(state.hosts.values());
    if (dataKinds.hosts.error && requestedHostsQuery !== loadedHostsQuery) {
      list = []; // these hosts are for an older filter, search or page
      el.paginationBar.style.display = 'none';
    } else if (dataKinds.hosts.error) {
      updatePaginationUI(); // a failed request for a different page can have hidden it
    }

    if (list.length === 0) {
      const missing = missingDataText('hosts');
      el.emptyStateTitle.textContent = missing || 'No hosts match your criteria';
      el.emptyStateDesc.style.display = missing ? 'none' : '';
      el.emptyState.style.display = 'flex';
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
    let statusClass = 'status-pending';
    let dotClass = 'dot-pending';
    let pillClass = 'pill-pending';
    let statusText = 'PENDING';

    if (h.isExcluded || h.status === 'EXCLUDED') {
      statusClass = 'status-excluded';
      dotClass = 'dot-excl';
      pillClass = 'pill-excl';
      statusText = 'EXCLUDED';
    } else if (h.status === 'DOWN') {
      if (h.alertAcknowledged) {
        statusClass = 'status-ack';
        dotClass = 'dot-ack';
        pillClass = 'pill-ack';
        statusText = 'ACKNOWLEDGED';
      } else {
        statusClass = 'status-down';
        dotClass = 'dot-down';
        pillClass = 'pill-down';
        statusText = 'DOWN';
      }
    } else if (h.status === 'UP') {
      statusClass = 'status-up';
      dotClass = 'dot-up';
      pillClass = 'pill-up';
      statusText = 'UP';
    }

    card.className = `host-card ${statusClass}`;
    card.dataset.ip = h.ip;

    const latencyDisplay = (h.status === 'UP' && h.latencyMs > 0) 
      ? `<span class="latency-value">${h.latencyMs.toFixed(2)} ms</span>`
      : `<span class="latency-value down-val">${h.isExcluded ? 'Excluded' : escapeHtml(h.lastError || 'Unreachable')}</span>`;

    const ackNoteHtml = (h.alertAcknowledged && h.alertAckBy)
      ? `<div class="ack-box" style="margin-top: 4px;">Acked by ${escapeHtml(h.alertAckBy)}</div>`
      : '';

    card.innerHTML = `
      <div class="host-card-header">
        <div class="host-title-group">
          <div class="status-dot ${dotClass}"></div>
          <div class="host-ip-info">
            <span class="host-ip">${escapeHtml(h.ip)}</span>
            <span class="host-alias">${escapeHtml(h.alias || h.cidr || '')}</span>
          </div>
        </div>
        <span class="status-pill ${pillClass}">${statusText}</span>
      </div>

      <div class="host-card-body">
        <div class="latency-row">
          <span class="text-xs text-muted">Latency RTT</span>
          ${latencyDisplay}
        </div>
        <canvas class="sparkline-canvas" width="260" height="36"></canvas>
        ${ackNoteHtml}
      </div>

      <div class="host-card-stats">
        <span>Loss: <strong class="${h.packetLoss > 0 ? 'text-down' : ''}">${h.packetLoss}%</strong></span>
        <span title="Mean of the replies to the last 25 scheduled probes">Avg: <strong>${h.avgLatencyMs ? h.avgLatencyMs.toFixed(1) + 'ms' : '--'}</strong></span>
        <span>Pkts: <strong>${h.sentPackets || 0}</strong></span>
      </div>
    `;

    card.addEventListener('click', () => openHostDetailModal(h.ip));
    return card;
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

    let pillClass = 'pill-pending';
    let statusText = 'PENDING';
    if (h.isExcluded) {
      pillClass = 'pill-excl';
      statusText = 'EXCLUDED';
    } else if (h.status === 'DOWN') {
      pillClass = h.alertAcknowledged ? 'pill-ack' : 'pill-down';
      statusText = h.alertAcknowledged ? 'ACKNOWLEDGED' : 'DOWN';
    } else if (h.status === 'UP') {
      pillClass = 'pill-up';
      statusText = 'UP';
    }

    const rttText = (h.status === 'UP' && h.latencyMs > 0) ? `${h.latencyMs.toFixed(2)} ms` : '--';
    const lastCheckAt = h.lastChecked || h.lastSeen;
    const lastSeenText = lastCheckAt ? formatTimeAgo(new Date(lastCheckAt)) : 'Never';

    tr.innerHTML = `
      <td><span class="status-pill ${pillClass}">${statusText}</span></td>
      <td>
        <div class="d-flex flex-column">
          <strong class="font-mono">${escapeHtml(h.ip)}</strong>
          <small class="text-muted">${escapeHtml(h.alias || '')}</small>
        </div>
      </td>
      <td class="text-muted font-mono text-xs">${escapeHtml(h.cidr || '--')}</td>
      <td class="font-mono"><strong>${rttText}</strong></td>
      <td><canvas class="table-sparkline" width="100" height="24"></canvas></td>
      <td class="font-mono text-xs">Loss: ${h.packetLoss}% (${h.recvPackets}/${h.sentPackets})</td>
      <td class="text-xs text-muted">${lastSeenText}</td>
      <td>
        <button class="btn btn-sm btn-outline btn-tbl-inspect" data-ip="${escapeHtml(h.ip)}">Inspect</button>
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
      ctx.fillStyle = 'rgba(255,255,255,0.05)';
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

    let strokeColor = '#06b6d4';
    if (status === 'DOWN') strokeColor = '#ef4444';
    else if (status === 'EXCLUDED') strokeColor = '#64748b';

    ctx.strokeStyle = strokeColor;
    ctx.lineWidth = 1.8;
    ctx.lineJoin = 'round';
    ctx.stroke();
  }

  // Historical time series chart for the host modal. Points are placed by their timestamp in
  // the window; the line breaks at missing buckets and at buckets without a reply.
  // Shows a text in place of a chart (no data, or an error)
  function drawChartMessage(canvas, text, isError = false) {
    const ctx = canvas.getContext('2d');
    ctx.clearRect(0, 0, canvas.width, canvas.height);
    ctx.fillStyle = 'rgba(255,255,255,0.05)';
    ctx.fillRect(0, 0, canvas.width, canvas.height);
    ctx.fillStyle = isError ? 'rgba(239, 68, 68, 0.9)' : 'rgba(255,255,255,0.4)';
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
      drawChartMessage(canvas, 'Accumulating historical rollup metrics...');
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
    ctx.strokeStyle = 'rgba(255,255,255,0.06)';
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

    const gradient = ctx.createLinearGradient(0, 0, 0, height);
    gradient.addColorStop(0, 'rgba(6, 182, 212, 0.35)');
    gradient.addColorStop(1, 'rgba(6, 182, 212, 0.0)');

    segments.forEach(sg => {
      if (sg.length === 1) {
        ctx.fillStyle = '#06b6d4';
        ctx.beginPath();
        ctx.arc(sg[0].x, sg[0].y, 2.5, 0, 2 * Math.PI);
        ctx.fill();
        return;
      }
      ctx.beginPath();
      ctx.moveTo(sg[0].x, height);
      sg.forEach(pt => ctx.lineTo(pt.x, pt.y));
      ctx.lineTo(sg[sg.length - 1].x, height);
      ctx.closePath();
      ctx.fillStyle = gradient;
      ctx.fill();

      ctx.beginPath();
      sg.forEach((pt, i) => (i === 0 ? ctx.moveTo(pt.x, pt.y) : ctx.lineTo(pt.x, pt.y)));
      ctx.strokeStyle = '#06b6d4';
      ctx.lineWidth = 2;
      ctx.stroke();
    });

    // Loss bars, one bucket wide
    points.forEach(p => {
      if (p.packetLossPct > 0) {
        const bucketPx = ((p.bucketDurationSec || 60) * 1000 / (end - start)) * width;
        const barWidth = Math.max(2, Math.min(10, bucketPx));
        const barHeight = (p.packetLossPct / 100.0) * height;
        ctx.fillStyle = 'rgba(239, 68, 68, 0.7)';
        ctx.fillRect(xOf(centerOf(p)) - barWidth / 2, height - barHeight, barWidth, barHeight);
      }
    });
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
    if (el.detailP95Label) el.detailP95Label.textContent = `P95 Latency (${label})`;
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
    }
    state.selectedHostIP = ip;
    if (el.detailHostIP) el.detailHostIP.textContent = ip;
    if (el.detailHostAlias) el.detailHostAlias.textContent = 'Loading host details...';
    el.hostDetailModal.style.display = 'flex';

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
  }

  function showHostNotCurrent(error) {
    el.detailHostAlias.textContent = `Not up to date: ${error}`;
  }

  function closeHostDetailModal() {
    el.hostDetailModal.style.display = 'none';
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
    const intervalStr = ` • ⏱️ ${intervalVal}s interval`;
    el.detailHostAlias.textContent = (h.alias ? `${h.alias} (${h.cidr || 'Scope'})` : (h.cidr || 'Single Monitored Target')) + intervalStr;

    // Status dot
    el.detailStatusDot.className = 'status-indicator-lg';
    if (h.isExcluded) el.detailStatusDot.classList.add('dot-excl');
    else if (h.status === 'DOWN') el.detailStatusDot.classList.add(h.alertAcknowledged ? 'dot-ack' : 'dot-down');
    else if (h.status === 'UP') el.detailStatusDot.classList.add('dot-up');

    // Metrics
    el.detailCurrentRTT.textContent = (h.status === 'UP' && h.latencyMs > 0) ? `${h.latencyMs.toFixed(2)} ms` : '--';
    el.detailMinRTT.textContent = h.minLatencyMs > 0 ? `${h.minLatencyMs.toFixed(2)} ms` : '--';
    el.detailAvgRTT.textContent = h.avgLatencyMs > 0 ? `${h.avgLatencyMs.toFixed(2)} ms` : '--';
    el.detailMaxRTT.textContent = h.maxLatencyMs > 0 ? `${h.maxLatencyMs.toFixed(2)} ms` : '--';
    el.detailLoss.textContent = `${h.packetLoss}%`;
    el.detailPackets.textContent = `${h.sentPackets || 0} / ${h.recvPackets || 0}`;
    el.detailLastSeen.textContent = h.lastSeen ? formatTimeAgo(new Date(h.lastSeen)) : 'Never';

    // Latency chart, P95 and jitter of the selected window
    loadHostHistory(h.ip, state.chartWindow);

    // Form inputs (keep unsaved edits across periodic refreshes)
    if (!state.metaFormDirty) {
      setHostMetaForm(h.alias || '', h.notes || '', false);
    }

    // Alert Section
    if (h.alertActive && h.status === 'DOWN') {
      el.detailAlertSection.style.display = 'flex';
      el.detailAlertBadge.textContent = h.alertAcknowledged ? 'ACKNOWLEDGED' : 'FIRING';
      el.detailAlertBadge.className = `badge ${h.alertAcknowledged ? 'badge-ack' : 'badge-alert'}`;
      el.detailAlertMsg.textContent = h.lastError ? `Outage reason: ${h.lastError}` : 'Host unreachable via ICMP echo requests.';

      if (h.alertAcknowledged && h.alertAckBy) {
        el.detailAckInfo.style.display = 'block';
        el.detailAckInfo.innerHTML = `Acknowledged by <strong>${escapeHtml(h.alertAckBy)}</strong>: ${escapeHtml(h.alertAckNote || 'No notes')}`;
        el.btnDetailAck.textContent = 'Update Acknowledgement';
      } else {
        el.detailAckInfo.style.display = 'none';
        el.btnDetailAck.textContent = 'Acknowledge Alert';
      }
    } else {
      el.detailAlertSection.style.display = 'none';
    }

    // Exclusion Button
    if (h.isExcluded) {
      el.detailExcludeText.textContent = 'Remove Exclusion';
    } else {
      el.detailExcludeText.textContent = 'Exclude Host';
    }
  }

  async function handleDetailManualPing() {
    if (!state.selectedHostIP) return;
    const ip = state.selectedHostIP;
    try {
      el.btnDetailPingNow.disabled = true;
      el.btnDetailPingNow.textContent = 'Probing...';

      const res = await apiFetch(`/api/hosts/${ip}/ping`, { method: 'POST' });
      if (res.ok) {
        const result = await res.json();
        if (result.Success) {
          showToast(`Probe successful: ${result.LatencyMs.toFixed(2)} ms`, 'success');
        } else {
          showToast(`Probe failed: ${result.Error || 'Request timeout'}`, 'error');
        }
        if (state.selectedHostIP === ip) await openHostDetailModal(ip);
      } else {
        showToast(`Ping error: ${await errorText(res)}`, 'error');
      }
    } catch (e) {
      showToast(`Ping error: ${e.message}`, 'error');
    } finally {
      el.btnDetailPingNow.disabled = false;
      el.btnDetailPingNow.innerHTML = `
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" class="btn-icon">
          <path stroke-linecap="round" stroke-linejoin="round" d="M13 10V3L4 14h7v7l9-11h-7z" />
        </svg>
        <span>Probe Now (Manual Ping)</span>
      `;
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
        fetchOutliers(),
        fetchHosts(state.currentPage),
        fetchAlerts(),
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
    if (!confirm(`Un-enroll host ${ip} from active monitoring?`)) return;

    try {
      const res = await apiFetch(`/api/hosts/${ip}/enrollment`, { method: 'DELETE' });
      if (res.ok || res.status === 404) { // 404: the host is already gone
        if (res.ok) showToast(`Host ${ip} un-enrolled`, 'info');
        else showToast(await errorText(res), 'error');
        if (state.selectedHostIP === ip) closeHostDetailModal();
        await Promise.all([
          fetchSubnetsMatrix(),
          fetchOutliers(),
          fetchHosts(state.currentPage),
          fetchAlerts(),
          fetchSummary()
        ]);
      } else {
        const data = await res.json().catch(() => ({}));
        showToast(data.error || `Un-enroll failed (HTTP ${res.status})`, 'error');
      }
    } catch (e) {
      showToast(`Un-enroll error: ${e.message}`, 'error');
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
  // ALERTS & INCIDENT DRAWER
  // -------------------------------------------------------------

  // Each alert is about 13 elements of the page, and an outage can have thousands of alerts
  const ALERTS_PER_STEP = 200;
  let alertsShown = ALERTS_PER_STEP;

  function openAlertsDrawer() {
    el.alertsDrawer.style.display = 'flex';
    alertsShown = ALERTS_PER_STEP;
    const activeTab = document.querySelector('.drawer-tab.active');
    const tabName = activeTab ? activeTab.dataset.tab : 'activeAlerts';
    if (tabName === 'alertHistory') {
      if (el.tabActiveAlerts) el.tabActiveAlerts.style.display = 'none';
      if (el.tabAlertHistory) el.tabAlertHistory.style.display = 'block';
      fetchAlertHistory();
    } else {
      if (el.tabActiveAlerts) el.tabActiveAlerts.style.display = 'block';
      if (el.tabAlertHistory) el.tabAlertHistory.style.display = 'none';
    }
    renderAlertsDrawer(); // also for the history tab: the user can change the tab
  }

  // What the list shows now, without the durations. Empty: the list has no alerts.
  let alertsInList = '';
  let alertsDay = ''; // the day for the dates in the two lists (formatTime)

  function closeAlertsDrawer() {
    el.alertsDrawer.style.display = 'none';
    el.activeAlertsList.innerHTML = '';
    alertsInList = '';
  }

  function renderAlertsDrawer() {
    el.drawerAlertCount.textContent = state.activeAlerts.length;
    el.alertsSummaryCount.textContent = `${state.activeAlerts.length} active alert${state.activeAlerts.length === 1 ? '' : 's'}`;

    const missing = missingDataText('alerts');
    if (missing) el.alertsSummaryCount.textContent = missing;
    if (state.activeAlerts.length === 0) {
      alertsInList = '';
      if (missing) el.drawerAlertCount.textContent = '--';
      el.activeAlertsList.innerHTML = `
        <div class="empty-state" style="padding: 2rem 0;">
          <p>${escapeHtml(missing) || '🎉 All monitored hosts are online and reachable.'}</p>
        </div>
      `;
      return;
    }

    if (el.alertsDrawer.style.display === 'none') { // openAlertsDrawer shows the list
      el.activeAlertsList.innerHTML = '';
      alertsInList = '';
      return;
    }

    // The same alerts keep their elements: a click or the keyboard focus is not lost
    const shown = state.activeAlerts.slice(0, alertsShown);
    const list = JSON.stringify([new Date().toDateString(), state.activeAlerts.length, shown.map(alt => ({ ...alt, durationSec: 0 }))]);
    if (list === alertsInList) {
      updateAlertDurations();
      return;
    }
    el.activeAlertsList.innerHTML = '';

    shown.forEach(alt => {
      const item = document.createElement('div');
      item.className = `alert-item ${alt.acknowledged ? 'acknowledged' : 'firing'}`;

      const statusBadge = alt.acknowledged 
        ? `<span class="status-pill pill-ack">ACKNOWLEDGED</span>`
        : `<span class="status-pill pill-down">FIRING</span>`;

      const ackInfo = alt.acknowledged
        ? `<div class="ack-box">Acknowledged by <strong>${escapeHtml(alt.acknowledgedBy || 'Operator')}</strong>: ${escapeHtml(alt.ackNote || 'No notes provided')}</div>`
        : `<button class="btn btn-sm btn-warning btn-ack-single" data-ip="${escapeHtml(alt.ip)}">Acknowledge Outage</button>`;

      item.innerHTML = `
        <div class="alert-item-header">
          <div class="alert-item-ip">${escapeHtml(alt.ip)}</div>
          ${statusBadge}
        </div>
        <div class="alert-meta">
          <span>Target: <strong>${escapeHtml(alt.alias || alt.cidr || 'Single IP')}</strong></span>
          <span>Outage Started: <strong>${formatTime(alt.startedAt)}</strong> (<span class="alert-duration">${alertDuration(alt)}</span>)</span>
          <span>Reason: <span class="text-down">${escapeHtml(alt.lastError || 'ICMP Request timeout')}</span></span>
        </div>
        ${ackInfo}
      `;

      const btnAck = item.querySelector('.btn-ack-single');
      if (btnAck) {
        btnAck.addEventListener('click', () => {
          closeAlertsDrawer();
          openAcknowledgeModal(alt.ip, alt.id);
        });
      }

      el.activeAlertsList.appendChild(item);
    });

    const more = state.activeAlerts.length - alertsShown;
    if (more > 0) {
      const btnMore = document.createElement('button');
      btnMore.className = 'btn btn-secondary';
      btnMore.textContent = `Show ${Math.min(more, ALERTS_PER_STEP)} more (${more} not shown)`;
      btnMore.addEventListener('click', () => {
        const firstNew = alertsShown;
        alertsShown += ALERTS_PER_STEP;
        renderAlertsDrawer();
        // This button is gone. Continue with the keyboard at the first new alert.
        const item = el.activeAlertsList.children[firstNew];
        if (item) {
          item.tabIndex = -1;
          item.focus({ preventScroll: true });
        }
      });
      el.activeAlertsList.appendChild(btnMore);
    }
    alertsInList = list;
  }

  // The start of each alert on the clock performance.now(), from the duration in the answers of
  // DINIS. This does not use startedAt, because the clock of the browser can be different.
  let alertStarts = new Map(); // ID of the alert -> ms

  // A duration in an answer is up to about 2 seconds too short: DINIS sends full seconds, and the
  // answer can come from its cache. So the earliest start is the best one, and the duration does
  // not go back after an answer. A larger difference is a change of the clock of DINIS.
  function updateAlertStarts() {
    const now = performance.now();
    alertStarts = new Map(state.activeAlerts.map(alt => {
      const start = now - (Number(alt.durationSec) || 0) * 1000;
      const known = alertStarts.get(alt.id);
      return [alt.id, known < start && start - known < 5000 ? known : start];
    }));
  }

  function alertDuration(alt) {
    return formatDuration((performance.now() - alertStarts.get(alt.id)) / 1000);
  }

  function updateAlertDurations() {
    if (document.hidden || el.alertsDrawer.style.display === 'none') return;
    const day = new Date().toDateString();
    if (day !== alertsDay) { // after midnight, the times of the day before need their date
      alertsDay = day;
      renderAlertsDrawer();
      renderAlertHistory();
    }
    // The list shows the first alerts of state.activeAlerts, in the same order
    el.activeAlertsList.querySelectorAll('.alert-duration').forEach((span, i) => {
      const text = alertDuration(state.activeAlerts[i]);
      if (span.textContent !== text) span.textContent = text;
    });
  }

  function renderAlertHistory() {
    el.alertHistoryList.innerHTML = '';
    if (!state.alertHistory || state.alertHistory.length === 0) {
      el.alertHistoryList.innerHTML = `
        <div class="empty-state" style="padding: 2rem 0;">
          <p>${escapeHtml(missingDataText('alertHistory')) || 'No past incident history recorded yet.'}</p>
        </div>
      `;
      return;
    }

    // Why an alert was closed: the host recovered, or monitoring stopped (configuration change)
    const resolvePills = {
      recovered: '<span class="status-pill pill-up">RECOVERED</span>',
      excluded: '<span class="status-pill pill-excl" title="Closed because an exclusion rule now covers the host">CLOSED: EXCLUDED</span>',
      removed: '<span class="status-pill pill-excl" title="Closed because the host is no longer monitored">CLOSED: REMOVED</span>'
    };

    state.alertHistory.forEach(alt => {
      const item = document.createElement('div');
      item.className = 'alert-item resolved';
      const pill = resolvePills[alt.resolveReason] || '<span class="status-pill pill-up">RESOLVED</span>';

      item.innerHTML = `
        <div class="alert-item-header">
          <div class="alert-item-ip">${escapeHtml(alt.ip)}</div>
          ${pill}
        </div>
        <div class="alert-meta">
          <span>Target: <strong>${escapeHtml(alt.alias || alt.cidr || 'Single IP')}</strong></span>
          <span>Outage Duration: <strong>${formatDuration(alt.durationSec)}</strong></span>
          <span>Resolved At: <strong>${alt.resolvedAt ? formatTime(alt.resolvedAt) : 'Recently'}</strong></span>
          <span>Reason: <span class="text-down">${escapeHtml(alt.lastError || 'ICMP Request timeout')}</span></span>
        </div>
      `;
      el.alertHistoryList.appendChild(item);
    });
  }

  // -------------------------------------------------------------
  // ACKNOWLEDGEMENT MODAL
  // -------------------------------------------------------------

  function openAcknowledgeModal(ip, alertId) {
    el.ackTargetIP.value = ip;
    el.ackTargetID.value = alertId;
    el.ackModalTargetInfo.textContent = `Acknowledge outage incident for host ${ip}`;
    el.inputAckBy.value = localStorage.getItem('dinis_operator_name') || '';
    el.inputAckNote.value = '';
    el.ackModal.style.display = 'flex';
    el.inputAckNote.focus();
  }

  function closeAckModal() {
    el.ackModal.style.display = 'none';
  }

  async function handleConfirmAcknowledge(e) {
    e.preventDefault();
    const ip = el.ackTargetIP.value;
    const alertId = el.ackTargetID.value;
    const operator = el.inputAckBy.value.trim() || 'NOC Operator';
    const note = el.inputAckNote.value.trim() || 'Acknowledged via Dashboard';

    localStorage.setItem('dinis_operator_name', operator);

    try {
      const res = await apiFetch('/api/alerts/acknowledge', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          ip: ip,
          id: alertId,
          ackBy: operator,
          note: note
        })
      });

      if (res.ok) {
        showToast(`Outage acknowledged for ${ip}`, 'success');
        closeAckModal();
        await Promise.all([fetchAlerts(), fetchHosts(state.currentPage)]);
        if (state.selectedHostIP === ip) {
          await openHostDetailModal(ip);
        }
      } else {
        showToast(`Failed to acknowledge alert: ${await errorText(res)}`, 'error');
      }
    } catch (err) {
      showToast(`Failed to acknowledge alert: ${err.message}`, 'error');
    }
  }

  async function handleAcknowledgeAll() {
    if (state.activeAlerts.length === 0) {
      showToast('No active alerts to acknowledge', 'info');
      return;
    }

    const operator = prompt('Enter Operator Name to acknowledge ALL active outages:', localStorage.getItem('dinis_operator_name') || 'NOC Operator');
    if (!operator) return;

    localStorage.setItem('dinis_operator_name', operator);

    try {
      const res = await apiFetch('/api/alerts/acknowledge-all', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          ackBy: operator,
          note: 'Bulk acknowledged via dashboard'
        })
      });

      if (res.ok) {
        showToast('All active outages acknowledged', 'success');
        await Promise.all([fetchAlerts(), fetchHosts(state.currentPage)]);
      } else {
        showToast(`Failed to bulk acknowledge: ${await errorText(res)}`, 'error');
      }
    } catch (e) {
      showToast(`Failed to bulk acknowledge: ${e.message}`, 'error');
    }
  }

  // -------------------------------------------------------------
  // CIDR MANAGEMENT MODAL
  // -------------------------------------------------------------

  function openCIDRModal() {
    el.cidrModal.style.display = 'flex';
    renderCIDRTable();
  }

  function closeCIDRModal() {
    el.cidrModal.style.display = 'none';
    el.cidrFeedback.textContent = '';
  }

  function renderCIDRTable() {
    el.cidrTableBody.innerHTML = '';
    if (state.cidrs.length === 0) {
      el.cidrTableBody.innerHTML = `
        <tr>
          <td colspan="6" style="text-align: center; color: var(--text-muted);">${escapeHtml(missingDataText('cidrs')) || 'No CIDRs configured. Add a subnet above.'}</td>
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
        <td><strong class="font-mono">${escapeHtml(c.cidr)}</strong></td>
        <td>${escapeHtml(c.description || '--')}</td>
        <td>
          <button type="button" class="badge-interval-btn ${isCustom ? 'is-custom' : 'is-default'} btn-edit-interval-badge" data-cidr="${escapeHtml(c.cidr)}" title="Click to modify ping interval for this subnet">
            <span class="font-mono">${intervalLabel}</span>
            <span style="font-size: 0.8rem; margin-left: 2px;">✎</span>
          </button>
        </td>
        <td><span class="status-pill ${c.enabled ? 'pill-up' : 'pill-excl'}">${c.enabled ? 'Active' : 'Disabled'}</span></td>
        <td class="text-xs text-muted">${c.includeNetAndBcast ? 'Yes' : 'No'}</td>
        <td style="white-space: nowrap;">
          <button type="button" class="btn btn-sm btn-primary btn-edit-cidr" data-cidr="${escapeHtml(c.cidr)}">Edit</button>
          <button type="button" class="btn btn-sm btn-outline btn-scan-cidr" data-cidr="${escapeHtml(c.cidr)}" title="Trigger discovery sweep on this subnet">Scan</button>
          <button type="button" class="btn btn-sm btn-outline text-down btn-del-cidr" data-cidr="${escapeHtml(c.cidr)}">Delete</button>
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
            fetchOutliers(),
            fetchHosts(state.currentPage),
            fetchAlerts(),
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
    const parentNote = isParentNet ? ` (Subnet settings apply to all child /24 blocks in the matrix overview)` : '';

    if (c.intervalSec && c.intervalSec > 0) {
      if (el.radioIntervalCustom) el.radioIntervalCustom.checked = true;
      if (el.editCustomIntervalWrapper) el.editCustomIntervalWrapper.style.display = 'block';
      if (el.editCIDRInterval) el.editCIDRInterval.value = c.intervalSec;
      if (el.editIntervalHint) el.editIntervalHint.textContent = `Custom interval: probes for ${c.cidr} will dispatch every ${c.intervalSec} seconds${parentNote}.`;
    } else {
      if (el.radioIntervalDefault) el.radioIntervalDefault.checked = true;
      if (el.editCustomIntervalWrapper) el.editCustomIntervalWrapper.style.display = 'none';
      if (el.editCIDRInterval) el.editCIDRInterval.value = '';
      if (el.editIntervalHint) el.editIntervalHint.textContent = `Subnet inherits the global fallback interval of ${defaultSec} seconds from Settings${parentNote}.`;
    }

    if (el.editCidrModal) el.editCidrModal.style.display = 'flex';
  }

  function closeEditCIDRModal() {
    if (el.editCidrModal) el.editCidrModal.style.display = 'none';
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
          fetchOutliers(),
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
    el.settingsSubnetsList.innerHTML = '';

    if (!state.cidrs || state.cidrs.length === 0) {
      el.settingsSubnetsList.innerHTML = `
        <div style="color: var(--text-muted); font-size: 0.75rem; text-align: center; padding: 0.5rem;">
          ${escapeHtml(missingDataText('cidrs')) || "No subnets configured yet. Click 'Manage Subnets' to add."}
        </div>
      `;
      return;
    }

    const defaultSec = state.settings.intervalSec || 60;
    state.cidrs.forEach(c => {
      const isCustom = c.intervalSec && c.intervalSec > 0;
      const intervalText = isCustom ? `${c.intervalSec}s (Custom)` : `${defaultSec}s (Default)`;

      const item = document.createElement('div');
      item.className = 'settings-subnet-item';
      item.innerHTML = `
        <div class="settings-subnet-info">
          <strong class="font-mono text-xs">${escapeHtml(c.cidr)}</strong>
          ${c.description ? `<span class="text-xs text-muted">(${escapeHtml(c.description)})</span>` : ''}
        </div>
        <div class="settings-subnet-actions">
          <span class="badge-interval-btn ${isCustom ? 'is-custom' : 'is-default'}" style="font-size: 0.7rem; padding: 0.15rem 0.45rem;">
            ${intervalText}
          </span>
          <button type="button" class="btn btn-xs btn-outline btn-settings-edit-cidr" data-cidr="${escapeHtml(c.cidr)}">Edit</button>
        </div>
      `;

      item.querySelector('.btn-settings-edit-cidr').addEventListener('click', (e) => {
        e.preventDefault();
        closeSettingsModal();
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
        await Promise.all([
          fetchCIDRs(),
          fetchSubnetsMatrix(),
          fetchOutliers(),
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
    el.exclusionsModal.style.display = 'flex';
    renderExclusionTable();
  }

  function closeExclusionsModal() {
    el.exclusionsModal.style.display = 'none';
  }

  function renderExclusionTable() {
    el.exclusionTableBody.innerHTML = '';
    if (state.exclusions.length === 0) {
      el.exclusionTableBody.innerHTML = `
        <tr>
          <td colspan="4" style="text-align: center; color: var(--text-muted);">${escapeHtml(missingDataText('exclusions')) || 'No IP exclusion rules defined.'}</td>
        </tr>
      `;
      return;
    }

    state.exclusions.forEach(ex => {
      const tr = document.createElement('tr');
      tr.innerHTML = `
        <td><strong class="font-mono">${escapeHtml(ex.rule)}</strong></td>
        <td>${escapeHtml(ex.reason || 'None provided')}</td>
        <td><span class="status-pill ${ex.enabled ? 'pill-excl' : 'pill-pending'}">${ex.enabled ? 'Active' : 'Disabled'}</span></td>
        <td>
          <button class="btn btn-sm btn-outline text-down btn-del-excl" data-rule="${escapeHtml(ex.rule)}">Delete</button>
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
          fetchOutliers(),
          fetchHosts(state.currentPage),
          fetchAlerts(),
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
        await Promise.all([
          fetchExclusions(),
          fetchSubnetsMatrix(),
          fetchOutliers(),
          fetchHosts(state.currentPage),
          fetchAlerts(),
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
  // SETTINGS MODAL
  // -------------------------------------------------------------

  async function openSettingsModal() {
    // The form sends all settings, so it must start with the settings that DINIS uses now
    if (!await fetchSettings()) {
      showToast(`Failed to load the settings: ${dataKinds.settings.error}`, 'error');
      return;
    }
    const s = state.settings;
    const discMin = s.discoveryIntervalMin !== undefined ? s.discoveryIntervalMin : 240;
    const discVal = String(discMin);
    if (!Array.from(el.inputDiscoveryInterval.options).some(opt => opt.value === discVal)) {
      const customOpt = document.createElement('option');
      customOpt.value = discVal;
      customOpt.textContent = `Every ${discMin} minutes (Custom)`;
      el.inputDiscoveryInterval.appendChild(customOpt);
    }
    el.inputDiscoveryInterval.value = discVal;
    el.inputInterval.value = s.intervalSec || 60;
    el.inputTimeout.value = s.timeoutMs || 1000;
    el.inputFailThreshold.value = s.failThreshold || 2;
    el.inputConfirmProbe.value = s.confirmProbeSec ?? 10;
    el.inputRecoveryThreshold.value = s.recoveryThreshold || 2;
    el.inputConcurrency.value = s.concurrency || 1000;
    el.inputDownProbeInterval.value = s.downProbeIntervalSec ?? 0;
    renderSettingsSubnetsList();
    el.settingsModal.style.display = 'flex';
  }

  function closeSettingsModal() {
    el.settingsModal.style.display = 'none';
  }

  async function handleSaveSettings(e) {
    e.preventDefault();
    const discInterval = parseInt(el.inputDiscoveryInterval.value, 10);
    const payload = {
      discoveryIntervalMin: isNaN(discInterval) ? (state.settings.discoveryIntervalMin ?? 240) : discInterval,
      intervalSec: parseFloat(el.inputInterval.value),
      timeoutMs: parseInt(el.inputTimeout.value, 10),
      failThreshold: parseInt(el.inputFailThreshold.value, 10),
      confirmProbeSec: parseInt(el.inputConfirmProbe.value, 10),
      recoveryThreshold: parseInt(el.inputRecoveryThreshold.value, 10),
      concurrency: parseInt(el.inputConcurrency.value, 10),
      downProbeIntervalSec: parseInt(el.inputDownProbeInterval.value, 10)
    };
    payload.autoDiscovery = payload.discoveryIntervalMin > 0;

    try {
      const res = await apiFetch('/api/settings', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      });

      if (res.ok) {
        state.settings = await res.json();
        showToast('Settings saved and engine re-configured', 'success');
        closeSettingsModal();
        renderCIDRTable();
        renderSubnetMatrix();
        fetchSummary();
      } else {
        showToast(`Failed to save settings: ${await errorText(res)}`, 'error');
      }
    } catch (err) {
      showToast(`Failed to save settings: ${err.message}`, 'error');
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

  async function handleImportConfig() {
    const text = await takeSelectedFile(el.inputImportConfig);
    if (text === null) return;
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
      if (!confirm(`Replace the configuration? ${plural(ch.total, 'change', 'changes')}:\n${summary}`)) return;

      const applied = await send('/api/config', 'PUT');
      if (!applied.ok) {
        showToast(`Import failed: ${await errorText(applied)}`, 'error');
        return;
      }
      showToast(`Configuration replaced (${plural(ch.total, 'change', 'changes')})`, 'success');
      closeSettingsModal();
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
      el.discRadarIcon.classList.add('scanning');
      el.btnDiscoveryText.textContent = 'Scanning Subnets...';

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
      el.discRadarIcon.classList.add('scanning');
      el.btnDiscoveryText.textContent = 'Scanning Subnets...';
    } else {
      el.btnRunDiscovery.disabled = false;
      el.discRadarIcon.classList.remove('scanning');
      el.btnDiscoveryText.textContent = 'Run Discovery';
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
    toast.textContent = msg;
    el.toastContainer.appendChild(toast);
    setTimeout(() => {
      toast.style.opacity = '0';
      setTimeout(() => toast.remove(), 200);
    }, 4000);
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

  function formatDuration(sec) {
    if (!sec || sec < 0) return '0s';
    if (sec < 60) return `${Math.floor(sec)}s`;
    if (sec < 3600) return `${Math.floor(sec / 60)}m ${Math.floor(sec % 60)}s`;
    return `${Math.floor(sec / 3600)}h ${Math.floor((sec % 3600) / 60)}m`;
  }

  // Start app on DOMContentLoaded
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
