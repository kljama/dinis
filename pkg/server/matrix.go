package server

import (
	"cmp"
	"net/http"
	"net/netip"
	"net/url"
	"slices"

	"dinis/pkg/pinger"
	"dinis/pkg/store"
	"dinis/pkg/timeseries"
)

// The number of blocks in one answer of GET /api/subnets/matrix?cidr=. A block has a
// maximum of 256 cells, so one answer has a maximum of 16384 cells. A /16 has 256 blocks.
const (
	defaultMatrixBlocks = 16
	maxMatrixBlocks     = 64
)

// matrixBlock is the hosts of one block of a subnet.
type matrixBlock struct {
	address uint32 // the first address of a /24 block of a larger subnet
	down    int
	hosts   []*pinger.HostState
}

// matrixBlocks puts the hosts of the subnet cidr into the blocks of the matrix (see
// getSubnetGroupKeyAndParent): a subnet of /24 or smaller is one block, and a larger subnet
// has one block for each /24 with hosts. The result is in the order of the addresses.
func matrixBlocks(cidr string, hosts []*pinger.HostState) []*matrixBlock {
	_, prefix, ok := ipv4Network(cidr)
	byAddress := make(map[uint32]*matrixBlock)
	var blocks []*matrixBlock
	for _, h := range hosts {
		var address uint32
		if ok && prefix < 24 {
			if ip, err := netip.ParseAddr(h.IP); err == nil && ip.Is4() {
				b := ip.As4()
				address = uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8
			}
		}
		block := byAddress[address]
		if block == nil {
			block = &matrixBlock{address: address}
			byAddress[address] = block
			blocks = append(blocks, block)
		}
		if h.Status == pinger.StatusDown {
			block.down++
		}
		block.hosts = append(block.hosts, h)
	}
	slices.SortFunc(blocks, func(a, b *matrixBlock) int { return cmp.Compare(a.address, b.address) })
	return blocks
}

// handleMatrixOfSubnet answers GET /api/subnets/matrix?cidr=&sort=range|down&page=&limit=:
// one page of the blocks of one configured subnet. query has a value for cidr.
func (s *Server) handleMatrixOfSubnet(w http.ResponseWriter, query url.Values) {
	page, ok := queryNumber(w, query, "page", 1)
	if !ok {
		return
	}
	limit, ok := queryNumber(w, query, "limit", defaultMatrixBlocks)
	if !ok {
		return
	}
	limit = min(limit, maxMatrixBlocks)
	order := query.Get("sort")
	if order != "" && order != "range" && order != "down" {
		writeError(w, http.StatusBadRequest, "The query parameter sort must be range or down")
		return
	}
	// Only the exact text of a configured CIDR, as in the field range of GET /api/subnets
	cidr := query.Get("cidr")
	if !slices.ContainsFunc(s.coord.store.GetCIDRs(), func(c store.CIDRConfig) bool { return c.CIDR == cidr }) {
		writeError(w, http.StatusNotFound, "The query parameter cidr must be the range of a configured subnet")
		return
	}

	blocks := matrixBlocks(cidr, s.coord.pinger.HostsOfCIDR(cidr))
	if order == "down" {
		// Stable: blocks with the same number stay in the order of their addresses
		slices.SortStableFunc(blocks, func(a, b *matrixBlock) int { return cmp.Compare(b.down, a.down) })
	}
	start, end, totalPages := pageBounds(page, limit, len(blocks))

	// Only the blocks of the page get cells
	var hosts []*pinger.HostState
	for _, b := range blocks[start:end] {
		hosts = append(hosts, b.hosts...)
	}
	matrix := s.matrixOf(hosts) // in the order of the addresses
	if order == "down" {
		slices.SortStableFunc(matrix, func(a, b timeseries.SubnetMatrixBlock) int {
			return cmp.Compare(b.OfflineCount, a.OfflineCount)
		})
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"total":      len(blocks),
		"page":       page,
		"limit":      limit,
		"totalPages": totalPages,
		"blocks":     matrix,
	})
}
