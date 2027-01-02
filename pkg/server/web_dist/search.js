// The search for subnets and hosts: one dialog, which each page can open with the button
// "Search", the key "/", or Ctrl+K. The texts of DINIS go into the page with textContent.

const PAUSE_MS = 200; // after the last key, before the requests
const SUBNETS = 5;
const HOSTS = 8;

const HINT = 'Type a name, a range or an IP address.';

// True if the key "/" is text there
const isField = element => !!element.closest && !!element.closest('input, textarea, select, [contenteditable]');

function make(tag, className, text) {
  const element = document.createElement(tag);
  if (className) element.className = className;
  if (text !== undefined) element.textContent = text;
  return element;
}

// "dash" has the functions of app.js: apiFetch, errorText, openModal, closeModal, dialogOpen,
// statusKind, statusMark, statusWord, openHost and openSubnet
export function createSearch(dash) {
  const modal = document.getElementById('searchModal');
  const input = document.getElementById('searchInput');
  const list = document.getElementById('searchList');
  const status = document.getElementById('searchStatus');

  let request = 0; // the number of the newest request: older answers are ignored
  let pause = null;
  let results = []; // { element, open }
  let selected = 0;

  const isOpen = () => modal.style.display === 'flex';

  // Removes the results of a text that the field does not have now
  function clear(text) {
    request++;
    clearTimeout(pause);
    results = [];
    list.replaceChildren();
    input.setAttribute('aria-expanded', 'false');
    input.removeAttribute('aria-activedescendant');
    status.textContent = text;
  }

  function open() {
    if (dash.dialogOpen()) return false;
    input.value = '';
    clear(HINT);
    dash.openModal(modal, input);
    return true;
  }

  function close() {
    clear('');
    dash.closeModal(modal);
  }

  function select(index) {
    if (results.length === 0) return;
    selected = (index + results.length) % results.length;
    results.forEach((result, i) => result.element.setAttribute('aria-selected', String(i === selected)));
    const element = results[selected].element;
    input.setAttribute('aria-activedescendant', element.id);
    if (element.scrollIntoView) element.scrollIntoView({ block: 'nearest' });
  }

  function choose(index) {
    const result = results[index];
    if (!result) return;
    close();
    result.open();
  }

  function addResult(group, parts, openResult) {
    const element = make('div', 'search-option');
    element.id = `searchOption${results.length}`;
    element.setAttribute('role', 'option');
    // A space between the parts: a screen reader reads them as words
    parts.forEach((part, i) => element.append(...(i ? [' ', part] : [part])));
    const index = results.length;
    element.addEventListener('mousemove', () => { if (selected !== index) select(index); });
    element.addEventListener('mousedown', event => event.preventDefault()); // the field keeps the focus
    element.addEventListener('click', () => choose(index));
    results.push({ element, open: openResult });
    group.append(element);
  }

  function addGroup(title, shown, total) {
    const group = make('div');
    group.setAttribute('role', 'group');
    const heading = make('h3', '', total > shown ? `${title}: ${shown} of ${total.toLocaleString()}` : title);
    heading.setAttribute('role', 'presentation');
    group.setAttribute('aria-label', heading.textContent);
    group.append(heading);
    list.append(group);
    return group;
  }

  // The name of a result, and below it the address if the name is not the address
  function names(name, address) {
    const element = make('span', 'search-name', name || address);
    if (name && name !== address) element.append(' ', make('span', 'search-address mono', address));
    return element;
  }

  function showSubnets(subnets, total) {
    const group = addGroup('Subnets', subnets.length, total);
    subnets.forEach(subnet => {
      const count = subnet.down > 0 ? `${subnet.down.toLocaleString()} down` : `${subnet.up.toLocaleString()} up`;
      addResult(group, [
        names(subnet.name, subnet.range),
        make('span', subnet.down > 0 ? 'search-count bad' : 'search-count', count)
      ], () => dash.openSubnet(subnet.range));
    });
  }

  function showHosts(hosts, total) {
    const group = addGroup('Hosts', hosts.length, total);
    hosts.forEach(host => {
      const kind = dash.statusKind(host);
      const state = make('span', `search-count state ${kind}`);
      state.innerHTML = dash.statusMark(kind); // a fixed text for each kind
      state.append(dash.statusWord(kind));
      addResult(group, [names(host.alias, host.ip), state], () => dash.openHost(host.ip));
    });
  }

  async function get(url) {
    try {
      const res = await dash.apiFetch(url, { signal: AbortSignal.timeout(60000) });
      if (!res.ok) return { error: await dash.errorText(res) };
      return { data: await res.json().catch(() => null) };
    } catch (_) {
      return { error: 'no answer from DINIS' };
    }
  }

  async function run(text) {
    const number = ++request;
    const subnetQuery = new URLSearchParams({ search: text, limit: SUBNETS });
    const hostQuery = new URLSearchParams({ search: text, page: 1, limit: HOSTS, sort: 'status', lightweight: 'true' });
    const [subnets, hosts] = await Promise.all([get(`/api/subnets?${subnetQuery}`), get(`/api/hosts?${hostQuery}`)]);
    if (number !== request) return;

    const failed = [];
    const counts = [];
    [['Subnets', subnets, 'subnets', showSubnets], ['Hosts', hosts, 'hosts', showHosts]].forEach(([title, answer, field, show]) => {
      const rows = answer.data && answer.data[field];
      if (!Array.isArray(rows)) {
        failed.push(`${field} (${answer.error || 'the answer is not correct'})`);
        return;
      }
      const total = answer.data.total || rows.length;
      counts.push(`${title}: ${total.toLocaleString()}.`);
      if (rows.length > 0) show(rows, total);
    });

    input.setAttribute('aria-expanded', String(results.length > 0));
    select(0);
    // A request that failed must not look like a search with no result
    if (failed.length > 0) status.textContent = [`Not loaded: ${failed.join(', ')}.`, ...counts].join(' ');
    else status.textContent = results.length > 0 ? counts.join(' ') : 'DINIS found no subnet and no host.';
  }

  input.addEventListener('input', () => {
    const text = input.value.trim();
    clear(text ? 'Wait for the results.' : HINT);
    if (text) pause = setTimeout(() => run(text), PAUSE_MS);
  });

  input.addEventListener('keydown', event => {
    if (event.isComposing) return;
    const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
    if (step) {
      event.preventDefault(); // the cursor stays in its position
      select(selected + step);
    } else if (event.key === 'Enter') {
      event.preventDefault();
      choose(selected);
    }
  });

  document.addEventListener('keydown', event => {
    const ctrlK = (event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && event.key.toLowerCase() === 'k';
    const slash = event.key === '/' && !event.ctrlKey && !event.metaKey && !event.altKey && !isField(event.target);
    if (!ctrlK && !slash) return;
    if (isOpen()) {
      if (ctrlK) event.preventDefault(); // not the search of the browser
      return;
    }
    if (open()) event.preventDefault();
  });

  document.getElementById('btnSearch').addEventListener('click', open);
  document.getElementById('btnCloseSearch').addEventListener('click', close);

  return { modal, close };
}
