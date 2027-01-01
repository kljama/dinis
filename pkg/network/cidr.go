package network

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"sync"
)

// CIDRInfo contains parsed details about a CIDR block.
type CIDRInfo struct {
	CIDR       string   `json:"cidr"`
	Network    string   `json:"network"`
	Mask       string   `json:"mask"`
	PrefixLen  int      `json:"prefixLen"`
	TotalHosts int      `json:"totalHosts"`
	IPs        []string `json:"ips"`
}

// ParseCIDR parses an IPv4 address or an IPv4 CIDR (e.g., "192.168.1.0/24" or "8.8.8.8")
// and returns the list of host IP strings and metadata. It returns an error for an IPv6
// address, because DINIS cannot probe it.
func ParseCIDR(input string, includeNetAndBcast bool) (*CIDRInfo, error) {
	return parseCIDR(input, includeNetAndBcast, true)
}

// DescribeCIDR is ParseCIDR without the address list of a block: IPs has the address only if
// TotalHosts is 1, and it is nil for a larger block. All other fields and all errors are the
// same. Use it if the addresses are not necessary, because a /16 has 65,534 of them.
func DescribeCIDR(input string, includeNetAndBcast bool) (*CIDRInfo, error) {
	return parseCIDR(input, includeNetAndBcast, false)
}

// parseCIDR is ParseCIDR. It makes the address list of a block with more than one host only
// if expand is true.
func parseCIDR(input string, includeNetAndBcast, expand bool) (*CIDRInfo, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil, fmt.Errorf("empty CIDR or IP input")
	}
	if IsIPv6(input) {
		return nil, fmt.Errorf("DINIS monitors only IPv4 addresses, and %s is IPv6", input)
	}

	given := input

	// If no slash, treat as /32 (single IP)
	if !strings.Contains(input, "/") {
		ip := net.ParseIP(input)
		if ip == nil {
			return nil, fmt.Errorf("invalid IP address: %s", input)
		}
		input += "/32"
	}

	ip, ipNet, err := net.ParseCIDR(input)
	if err != nil {
		return nil, fmt.Errorf("invalid CIDR %q: %w", input, err)
	}

	ones, bits := ipNet.Mask.Size()
	if bits != 32 {
		// An IPv4 address in the IPv6 form (::ffff:192.0.2.1/128): one IPv4 host
		if ones == 128 {
			return &CIDRInfo{
				CIDR:       input,
				Network:    ipNet.IP.String(),
				Mask:       net.IP(ipNet.Mask).String(),
				PrefixLen:  ones,
				TotalHosts: 1,
				IPs:        []string{ip.String()},
			}, nil
		}
		return nil, fmt.Errorf("%s is an IPv4 address in the IPv6 form: use the IPv4 form, for example 192.0.2.0/24", given)
	}

	// IPv4 expansion
	ip4 := ipNet.IP.To4()
	if ip4 == nil {
		return nil, fmt.Errorf("invalid IPv4 address")
	}

	start := binary.BigEndian.Uint32(ip4)
	mask := binary.BigEndian.Uint32(net.IP(ipNet.Mask).To4())
	broadcast := start | ^mask
	total := uint64(broadcast) - uint64(start) + 1

	// Safety check to prevent allocating millions of IPs at once
	if total > 65536 {
		return nil, fmt.Errorf("CIDR range contains %d hosts; maximum allowed in a single block is 65,536 (/16)", total)
	}

	// The first host and the number of hosts. A /30 or larger block has a network and a
	// broadcast address, which are hosts only if includeNetAndBcast is set.
	first, count := start, int(total)
	if ones <= 30 && !includeNetAndBcast {
		first, count = start+1, count-2
	}

	var ips []string
	switch {
	case ones == 32:
		ips = []string{ip.String()}
	case expand:
		ips = make([]string, 0, count)
		for i := 0; i < count; i++ {
			ips = append(ips, intToIP(first+uint32(i)).String())
		}
	}

	return &CIDRInfo{
		CIDR:       ipNet.String(),
		Network:    ipNet.IP.String(),
		Mask:       net.IP(ipNet.Mask).String(),
		PrefixLen:  ones,
		TotalHosts: count,
		IPs:        ips,
	}, nil
}

// IsIPv6 reports whether target is an IPv6 address or an IPv6 CIDR. An IPv4 address in the
// IPv6 form (::ffff:192.0.2.1) is not IPv6: DINIS can probe it.
func IsIPv6(target string) bool {
	target = strings.TrimSpace(target) // as ParseCIDR
	ip, _, err := net.ParseCIDR(target)
	if err != nil {
		ip = net.ParseIP(target)
	}
	return ip != nil && ip.To4() == nil
}

func intToIP(n uint32) net.IP {
	ip := make(net.IP, 4)
	binary.BigEndian.PutUint32(ip, n)
	return ip
}

// ExclusionMatcher checks whether a given IP matches any exclusion rules in a thread-safe manner.
type ExclusionMatcher struct {
	mu       sync.RWMutex
	exactIPs map[string]exactExclusion // normalized ip -> rule
	subnets  []subnetExclusion
}

type exactExclusion struct {
	reason string
	raw    string // the rule text as configured
}

type subnetExclusion struct {
	net    *net.IPNet
	reason string
	raw    string
}

// NewExclusionMatcher creates a new matcher from a list of IP/CIDR exclusion rules.
func NewExclusionMatcher() *ExclusionMatcher {
	return &ExclusionMatcher{
		exactIPs: make(map[string]exactExclusion),
		subnets:  make([]subnetExclusion, 0),
	}
}

// AddExclusion adds an IP or CIDR rule with an optional note/reason.
func (m *ExclusionMatcher) AddExclusion(rule string, reason string) error {
	rule = strings.TrimSpace(rule)
	if rule == "" {
		return nil
	}

	if !strings.Contains(rule, "/") {
		ip := net.ParseIP(rule)
		if ip == nil {
			return fmt.Errorf("invalid IP address: %s", rule)
		}
		if v4 := ip.To4(); v4 != nil {
			ip = v4
		}
		m.mu.Lock()
		m.exactIPs[ip.String()] = exactExclusion{reason: reason, raw: rule}
		m.mu.Unlock()
		return nil
	}

	_, ipNet, err := net.ParseCIDR(rule)
	if err != nil {
		return fmt.Errorf("invalid exclusion CIDR: %w", err)
	}

	m.mu.Lock()
	m.subnets = append(m.subnets, subnetExclusion{
		net:    ipNet,
		reason: reason,
		raw:    rule,
	})
	m.mu.Unlock()
	return nil
}

// Matches checks if the given IP string matches any exclusion.
// Returns matched bool, matchedRule (the rule text as configured), and reason.
func (m *ExclusionMatcher) Matches(ipStr string) (bool, string, string) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// Fast path: exact raw string match
	if e, ok := m.exactIPs[ipStr]; ok {
		return true, e.raw, e.reason
	}

	parsed := net.ParseIP(ipStr)
	if parsed == nil {
		return false, "", ""
	}

	// Normalized exact match (handles non-canonical formatting & IPv4-mapped IPv6)
	normIP := parsed.String()
	if v4 := parsed.To4(); v4 != nil {
		normIP = v4.String()
	}

	if e, ok := m.exactIPs[normIP]; ok {
		return true, e.raw, e.reason
	}

	for _, sub := range m.subnets {
		if sub.net.Contains(parsed) {
			return true, sub.raw, sub.reason
		}
	}

	return false, "", ""
}
