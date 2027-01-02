// The addresses of the dashboard. The part of the URL after "#" selects the view.
//
// A "page" is a section of index.html (overview, hosts, subnets, settings). A "place" is an
// entry of the main navigation (status, explore, settings). Explore has the pages hosts and
// subnets.

export const PLACES = { overview: 'status', hosts: 'explore', subnets: 'explore', settings: 'settings' };

const ADDRESSES = { overview: '#/status', hosts: '#/explore', subnets: '#/explore/subnets', settings: '#/settings' };

// The hosts page with only the hosts of one subnet. The CIDR follows.
const ONE_SUBNET = '#/explore/subnet/';

// The addresses of the pages that the dashboard had before
const PREVIOUS = new Map([
  ['#/overview', 'overview'], ['#overview', 'overview'],
  ['#/hosts', 'hosts'], ['#hosts', 'hosts'],
  ['#/subnets', 'subnets'], ['#subnets', 'subnets'],
  ['#settings', 'settings']
]);

export function addressOf(page, subnet = '') {
  return subnet ? ONE_SUBNET + encodeURIComponent(subnet) : ADDRESSES[page];
}

function decoded(text) {
  try {
    return decodeURIComponent(text);
  } catch (_) {
    return ''; // not a correct percent code
  }
}

// Gives { page, subnet, address, moved }. With "moved", the address is an address of a
// previous page, and "address" is the new one. An address that is not known shows Status.
export function readAddress(hash) {
  if (hash.startsWith(ONE_SUBNET)) {
    return { page: 'hosts', subnet: decoded(hash.slice(ONE_SUBNET.length)), address: hash, moved: false };
  }
  if (PREVIOUS.has(hash)) {
    const page = PREVIOUS.get(hash);
    return { page, subnet: '', address: ADDRESSES[page], moved: true };
  }
  const page = Object.keys(ADDRESSES).find(name => ADDRESSES[name] === hash) || 'overview';
  return { page, subnet: '', address: hash, moved: false };
}
