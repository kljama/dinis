package network

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"net"
	"reflect"
	"strings"
	"testing"
)

// expandingParseCIDR is ParseCIDR as it was before DescribeCIDR: it took TotalHosts from the
// length of the address list. It is the reference for both functions.
func expandingParseCIDR(input string, includeNetAndBcast bool) (*CIDRInfo, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil, fmt.Errorf("empty CIDR or IP input")
	}
	if IsIPv6(input) {
		return nil, fmt.Errorf("DINIS monitors only IPv4 addresses, and %s is IPv6", input)
	}
	given := input
	if !strings.Contains(input, "/") {
		if net.ParseIP(input) == nil {
			return nil, fmt.Errorf("invalid IP address: %s", input)
		}
		input += "/32"
	}
	ip, ipNet, err := net.ParseCIDR(input)
	if err != nil {
		return nil, fmt.Errorf("invalid CIDR %q: %w", input, err)
	}
	ones, bits := ipNet.Mask.Size()
	info := &CIDRInfo{CIDR: ipNet.String(), Network: ipNet.IP.String(), Mask: net.IP(ipNet.Mask).String(), PrefixLen: ones}
	if bits != 32 {
		if ones != 128 {
			return nil, fmt.Errorf("%s is an IPv4 address in the IPv6 form: use the IPv4 form, for example 192.0.2.0/24", given)
		}
		info.CIDR, info.TotalHosts, info.IPs = input, 1, []string{ip.String()}
		return info, nil
	}
	start := binary.BigEndian.Uint32(ipNet.IP.To4())
	broadcast := start | ^binary.BigEndian.Uint32(net.IP(ipNet.Mask).To4())
	if total := uint64(broadcast) - uint64(start) + 1; total > 65536 {
		return nil, fmt.Errorf("CIDR range contains %d hosts; maximum allowed in a single block is 65,536 (/16)", total)
	}
	switch ones {
	case 32:
		info.IPs = []string{ip.String()}
	case 31:
		info.IPs = []string{intToIP(start).String(), intToIP(broadcast).String()}
	default:
		first, last := start, broadcast
		if !includeNetAndBcast {
			first, last = start+1, broadcast-1
		}
		for i := 0; i < int(last-first+1); i++ {
			info.IPs = append(info.IPs, intToIP(first+uint32(i)).String())
		}
	}
	info.TotalHosts = len(info.IPs)
	return info, nil
}

func TestParseAndDescribeCIDRGiveWhatTheExpansionGave(t *testing.T) {
	inputs := []string{
		"", "  ", "x", "/", "1.2.3", "1.2.3.4.5", "1.2.3.4/", "1.2.3.4/33", "1.2.3.4/-1", "1.2.3.4/a", "010.0.0.1",
		"192.0.2.1", " 192.0.2.1 ", "\t192.0.2.0/24\n", "192.0.2.1 /24", "192.0.2.1/ 24",
		"0.0.0.0/0", "10.0.0.0/8", "10.0.0.0/15", "10.0.0.0/16", "10.0.255.255/16",
		"255.255.255.255", "255.255.255.255/31", "255.255.255.240/28", "255.255.0.0/16", "0.0.0.0/30", "0.0.0.0/31",
		"::ffff:192.0.2.1", "::ffff:192.0.2.1/128", " ::ffff:192.0.2.1/128 ", "::ffff:192.0.2.0/120",
		"::ffff:192.0.2.1/32", "::ffff:192.0.2.1/96", "::ffff:c000:201/128", "2001:db8::1", "2001:db8::/64",
	}
	r := rand.New(rand.NewPCG(1, 2))
	// Each prefix length that gives a list, with host bits set and not set
	for ones := 16; ones <= 32; ones++ {
		inputs = append(inputs, fmt.Sprintf("10.0.0.0/%d", ones), fmt.Sprintf("255.255.255.255/%d", ones))
	}
	for range 200 {
		inputs = append(inputs, fmt.Sprintf("%d.%d.%d.%d/%d", r.IntN(256), r.IntN(256), r.IntN(256), r.IntN(256), 22+r.IntN(11)))
	}

	for _, input := range inputs {
		for _, include := range []bool{false, true} {
			want, wantErr := expandingParseCIDR(input, include)
			full, fullErr := ParseCIDR(input, include)
			described, describedErr := DescribeCIDR(input, include)
			if fmt.Sprint(fullErr) != fmt.Sprint(wantErr) || fmt.Sprint(describedErr) != fmt.Sprint(wantErr) {
				t.Fatalf("%q %v: errors %v and %v, expected %v", input, include, fullErr, describedErr, wantErr)
			}
			if !reflect.DeepEqual(full, want) {
				t.Fatalf("%q %v: ParseCIDR gives %+v, expected %+v", input, include, full, want)
			}
			if want != nil && want.TotalHosts > 1 {
				want.IPs = nil
			}
			if !reflect.DeepEqual(described, want) {
				t.Fatalf("%q %v: DescribeCIDR gives %+v, expected %+v", input, include, described, want)
			}
		}
	}
}
