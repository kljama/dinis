package server

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"dinis/pkg/store"
)

// defaultSubnetLimit is the number of subnets on a page without the parameter limit.
const defaultSubnetLimit = 25

// subnetRow is one configured subnet in the answer of GET /api/subnets.
type subnetRow struct {
	Name     string `json:"name"`
	Range    string `json:"range"`
	Up       int    `json:"up"`
	Down     int    `json:"down"`
	Pending  int    `json:"pending"`
	Excluded int    `json:"excluded"`

	// For the search and the sort
	lowerName string
	sortName  string // lowerName, or the range for a subnet without a name
	address   uint32
	prefix    int
}

// subnetCache holds the rows of all configured subnets, so that DINIS does not count all
// hosts for each request. The rows do not change after the count.
type subnetCache struct {
	mu      sync.Mutex
	rows    []subnetRow
	gen     uint64 // snapGen at the start of the count
	expires time.Time

	beforeLock  func() // for a test: runs before a request waits for the lock
	beforeCount func() // for a test: runs at the start of each count
}

// subnetNames returns the description of each CIDR that has one. With two entries of the
// same CIDR, it is the first description.
func subnetNames(cidrs []store.CIDRConfig) map[string]string {
	names := make(map[string]string, len(cidrs))
	for _, cfg := range cidrs {
		if _, ok := names[cfg.CIDR]; !ok && cfg.Description != "" {
			names[cfg.CIDR] = cfg.Description
		}
	}
	return names
}

// subnetsWithName returns the CIDRs whose description contains search, which is in lower
// case. The result is not nil.
func (c *Coordinator) subnetsWithName(search string) map[string]bool {
	found := map[string]bool{}
	for cidr, name := range subnetNames(c.store.GetCIDRs()) {
		if strings.Contains(strings.ToLower(name), search) {
			found[cidr] = true
		}
	}
	return found
}

// subnetRows returns one row for each configured CIDR, with the number of its hosts. A host
// is in the CIDR of its field cidr. Only one count runs at a time. A request can use the
// count of a different request only if that count started after the last change of a host or
// a target before the request, and if it is not older than snapshotCacheTTL. If not, the
// request counts again. The caller must not change the rows.
func (c *Coordinator) subnetRows() []subnetRow {
	cache := &c.subnetCache
	// The generation of the request, not of the end of its wait
	gen := c.snapGen.Load()
	if cache.beforeLock != nil {
		cache.beforeLock()
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.rows != nil && cache.gen >= gen && time.Now().Before(cache.expires) {
		return cache.rows
	}
	// A change during the count can be in the rows or not: the generation of its start
	start := c.snapGen.Load()
	if cache.beforeCount != nil {
		cache.beforeCount()
	}

	cidrs := c.store.GetCIDRs()
	names := subnetNames(cidrs)
	counts := c.pinger.CountByCIDR()
	rows := make([]subnetRow, 0, len(cidrs))
	seen := make(map[string]bool, len(cidrs))
	for _, cfg := range cidrs {
		if seen[cfg.CIDR] {
			continue
		}
		seen[cfg.CIDR] = true
		n := counts[cfg.CIDR]
		row := subnetRow{
			Name: names[cfg.CIDR], Range: cfg.CIDR,
			Up: n.Up, Down: n.Down, Pending: n.Pending, Excluded: n.Excluded,
		}
		row.lowerName = strings.ToLower(row.Name)
		row.sortName = cmp.Or(row.lowerName, row.Range)
		row.address, row.prefix, _ = ipv4Network(cfg.CIDR)
		rows = append(rows, row)
	}
	cache.rows, cache.gen, cache.expires = rows, start, time.Now().Add(snapshotCacheTTL)
	return rows
}

// compareSubnetRanges sorts by address, and a larger block comes first.
func compareSubnetRanges(a, b *subnetRow) int {
	return cmp.Or(cmp.Compare(a.address, b.address), cmp.Compare(a.prefix, b.prefix), strings.Compare(a.Range, b.Range))
}

func compareSubnetNames(a, b *subnetRow) int {
	return cmp.Or(strings.Compare(a.sortName, b.sortName), compareSubnetRanges(a, b))
}

// compareWorstSubnets sorts by the share of hosts down, which is down / (up + down), then
// by the number of hosts down. The largest values come first. Pending and excluded hosts are
// not a part of the share.
func compareWorstSubnets(a, b *subnetRow) int {
	// a.Down/probedA against b.Down/probedB, without a division
	probedA, probedB := int64(max(1, a.Up+a.Down)), int64(max(1, b.Up+b.Down))
	return cmp.Or(
		cmp.Compare(int64(b.Down)*probedA, int64(a.Down)*probedB),
		cmp.Compare(b.Down, a.Down),
		compareSubnetNames(a, b))
}

// compareMostDownSubnets sorts by the number of hosts down, then like compareWorstSubnets.
func compareMostDownSubnets(a, b *subnetRow) int {
	return cmp.Or(cmp.Compare(b.Down, a.Down), compareWorstSubnets(a, b))
}

// handleSubnets answers
// GET /api/subnets?search=&down=true&minDown=&minDownPercent=&sort=worst|down|name|range&page=&limit=.
func (s *Server) handleSubnets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	query := r.URL.Query()
	page, ok := queryNumber(w, query, "page", 1)
	if !ok {
		return
	}
	limit, ok := queryLimit(w, query, defaultSubnetLimit)
	if !ok {
		return
	}
	search := strings.ToLower(strings.TrimSpace(query.Get("search")))
	down := query.Get("down")
	if down != "" && down != "true" && down != "false" {
		writeError(w, http.StatusBadRequest, "The query parameter down must be true or false")
		return
	}
	// 0: no filter
	minDown, ok := queryNumber(w, query, "minDown", 0)
	if !ok {
		return
	}
	minPercent := 0
	if value := query.Get("minDownPercent"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 100 {
			writeError(w, http.StatusBadRequest, "The query parameter minDownPercent must be a whole number from 1 to 100")
			return
		}
		minPercent = n
	}
	compare, ok := map[string]func(a, b *subnetRow) int{
		"": compareWorstSubnets, "worst": compareWorstSubnets, "down": compareMostDownSubnets, "name": compareSubnetNames, "range": compareSubnetRanges,
	}[query.Get("sort")]
	if !ok {
		writeError(w, http.StatusBadRequest, "The query parameter sort must be worst, down, name or range")
		return
	}

	// Pointers: the sort does not change the rows of the cache
	all := s.coord.subnetRows()
	found := []*subnetRow{} // not nil: a page with no subnets has [] and not null
	for i := range all {
		row := &all[i]
		if down == "true" && row.Down == 0 {
			continue
		}
		if row.Down < minDown {
			continue
		}
		// down / (up + down) against minPercent / 100, without a division. Without UP and
		// DOWN hosts, the percentage is 0.
		if minPercent > 0 && int64(row.Down)*100 < int64(minPercent)*int64(max(1, row.Up+row.Down)) {
			continue
		}
		if search != "" && !strings.Contains(row.lowerName, search) && !strings.Contains(row.Range, search) {
			continue
		}
		found = append(found, row)
	}
	slices.SortFunc(found, compare)

	start, end, totalPages := pageBounds(page, limit, len(found))
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"total":      len(found),
		"page":       page,
		"limit":      limit,
		"totalPages": totalPages,
		"subnets":    found[start:end],
	})
}
