package network

import (
	"fmt"
	"math"
	"math/rand/v2"
	"net"
	"strings"
	"testing"
	"time"
)

// linearMatcher is ExclusionMatcher as it was before the index of the CIDR rules: it asks
// each rule in the order in which the rules were added. It is the reference.
type linearMatcher struct {
	exact   map[string]exactExclusion
	subnets []struct {
		net         *net.IPNet
		raw, reason string
	}
}

func (m *linearMatcher) add(rule, reason string) error {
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
		m.exact[ip.String()] = exactExclusion{reason: reason, raw: rule}
		return nil
	}
	_, ipNet, err := net.ParseCIDR(rule)
	if err != nil {
		return fmt.Errorf("invalid exclusion CIDR: %w", err)
	}
	m.subnets = append(m.subnets, struct {
		net         *net.IPNet
		raw, reason string
	}{ipNet, rule, reason})
	return nil
}

func (m *linearMatcher) matches(ipStr string) (bool, string, string) {
	if e, ok := m.exact[ipStr]; ok {
		return true, e.raw, e.reason
	}
	parsed := net.ParseIP(ipStr)
	if parsed == nil {
		return false, "", ""
	}
	normIP := parsed.String()
	if v4 := parsed.To4(); v4 != nil {
		normIP = v4.String()
	}
	if e, ok := m.exact[normIP]; ok {
		return true, e.raw, e.reason
	}
	for _, sub := range m.subnets {
		if sub.net.Contains(parsed) {
			return true, sub.raw, sub.reason
		}
	}
	return false, "", ""
}

// randomAddress gives an address in one of its text forms. The addresses are close together,
// so that rules and queries often meet.
func randomAddress(r *rand.Rand) string {
	a, b := r.IntN(3), r.IntN(8)*37%256
	switch r.IntN(10) {
	case 0:
		return fmt.Sprintf("%d.%d.%d.%d", r.IntN(256), r.IntN(256), r.IntN(256), r.IntN(256))
	case 1:
		return fmt.Sprintf("::ffff:10.0.%d.%d", a, b)
	case 2:
		return fmt.Sprintf("::FFFF:0A00:%02X%02X", a, b)
	case 3:
		return [...]string{"2001:db8::%x", "2001:0DB8:0:0:0:0:0:%x", "fe80::%x", "::%x"}[r.IntN(4)]
	case 4:
		return fmt.Sprintf([...]string{"2001:db8::%x", "2001:0DB8:0:0:0:0:0:%x", "fe80::%x", "::%x"}[r.IntN(4)], b)
	case 5:
		return [...]string{"0.0.0.0", "255.255.255.255", "::", "::1", "::ffff:0.0.0.0", "::fffe:10.0.0.1"}[r.IntN(6)]
	default:
		return fmt.Sprintf("10.0.%d.%d", a, b)
	}
}

// randomRule gives an IP rule or a CIDR rule, with each prefix length, and sometimes a text
// that is not a rule.
func randomRule(r *rand.Rand) string {
	rule := randomAddress(r)
	switch n := r.IntN(20); {
	case n == 0:
		return [...]string{"", "  ", "x", "/", "10.0.0.0/33", "2001:db8::/129", "10.0.0/24", "010.0.0.1", "fe80::1%eth0", "10.0.0.1/ 24"}[r.IntN(10)]
	case n < 7: // an IP rule
	default:
		bits := 32
		if strings.Contains(rule, ":") {
			bits = 128
		}
		ones := r.IntN(bits + 1)
		if r.IntN(2) == 0 {
			ones = bits - r.IntN(12) // a narrow rule
		}
		rule = fmt.Sprintf("%s/%d", rule, ones)
	}
	if r.IntN(10) == 0 {
		rule = " " + rule + "\t"
	}
	return rule
}

func TestExclusionMatcherGivesWhatTheLinearSearchGave(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	var exact, subnet, none, errors int
	// compare adds the rules to both matchers and asks both for the queries
	compare := func(rules, queries []string) {
		t.Helper()
		got, want := NewExclusionMatcher(), &linearMatcher{exact: map[string]exactExclusion{}}
		for i, rule := range rules {
			reason := fmt.Sprint("rule ", i) // tells which rule was found
			gotErr, wantErr := got.AddExclusion(rule, reason), want.add(rule, reason)
			if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) {
				t.Fatalf("rule %q: error %v, expected %v", rule, gotErr, wantErr)
			}
			if wantErr != nil {
				errors++
			}
		}
		for _, q := range queries {
			gotOK, gotRule, gotReason := got.Matches(q)
			wantOK, wantRule, wantReason := want.matches(q)
			if gotOK != wantOK || gotRule != wantRule || gotReason != wantReason {
				t.Fatalf("rules %q\nquery %q: got %v %q %q, expected %v %q %q", rules, q,
					gotOK, gotRule, gotReason, wantOK, wantRule, wantReason)
			}
			switch {
			case !wantOK:
				none++
			case strings.Contains(wantRule, "/"):
				subnet++
			default:
				exact++
			}
		}
	}

	// Edge cases: the first rule that was added wins, not the longest prefix; an IP rule wins
	// before a CIDR rule; the forms of IPv4 in IPv6; prefix length 0
	edges := []string{"10.0.0.1", "10.0.0.2", "10.0.1.1", "11.0.0.1", "::ffff:10.0.0.1", "::ffff:a00:1",
		"::1", "::", "2001:db8::1", "::fffe:10.0.0.1", "", "x", " 10.0.0.1", "10.0.0.0/8"}
	for _, rules := range [][]string{
		{"10.0.0.0/8", "10.0.0.0/24", "10.0.0.1/32"},
		{"10.0.0.1/32", "10.0.0.0/24", "10.0.0.0/8"},
		{"10.0.0.0/24", "10.0.0.77/24", "::ffff:10.0.0.0/120"},
		{"::ffff:10.0.0.0/120", "10.0.0.0/24"},
		{"::ffff:0.0.0.0/96", "10.0.0.0/8"},
		{"::ffff:10.0.0.0/95", "::ffff:10.0.0.0/80"},
		{"0.0.0.0/0", "::/0"},
		{"::/0", "0.0.0.0/0"},
		{"::/128", "::/127", "::/96"},
		{"10.0.0.0/8", "10.0.0.1"},
		{"10.0.0.1", "::ffff:10.0.0.1"},
		{"::ffff:10.0.0.1", "10.0.0.1"},
	} {
		compare(rules, append(edges, rules...))
	}

	for i := range 3000 {
		n := r.IntN(12)
		if i%100 == 0 {
			n = 500
		}
		rules := make([]string, n)
		for j := range rules {
			rules[j] = randomRule(r)
		}
		// Each rule text is also a query, as it is and without its prefix length
		var queries []string
		for _, rule := range rules {
			queries = append(queries, rule)
			if addr, _, ok := strings.Cut(rule, "/"); ok {
				queries = append(queries, addr)
			}
		}
		for range 40 {
			queries = append(queries, randomAddress(r))
		}
		compare(rules, queries)
	}
	// The test means nothing if the random data does not reach each result
	if exact < 1000 || subnet < 1000 || none < 1000 || errors < 100 {
		t.Errorf("too few cases: %d IP rules, %d CIDR rules, %d without a match, %d errors", exact, subnet, none, errors)
	}
}

// A rebuild asks the matcher for each host, so the time of one lookup must not grow with the
// number of CIDR rules. The test compares two times of the same process: it has no limit in
// seconds. With a search of each rule in turn, the factor between 10 and 50,000 rules was
// more than 1,000.
func TestExclusionMatchingDoesNotGrowWithTheRules(t *testing.T) {
	const maxFactor = 50
	fastestLookups := func(rules int) time.Duration {
		m := NewExclusionMatcher()
		for i := range rules {
			if err := m.AddExclusion(fmt.Sprintf("10.%d.%d.%d/32", i>>16, i>>8&255, i&255), ""); err != nil {
				t.Fatal(err)
			}
		}
		fastest := time.Duration(math.MaxInt64)
		for range 7 { // the fastest round has the least noise of other processes
			start := time.Now()
			for range 200 {
				if matched, rule, _ := m.Matches("192.0.2.1"); matched {
					t.Fatalf("unexpected match of %s", rule)
				}
			}
			fastest = min(fastest, time.Since(start))
		}
		return fastest
	}
	few, many := fastestLookups(10), fastestLookups(50000)
	t.Logf("200 lookups: %v with 10 rules, %v with 50,000 rules", few, many)
	if many > maxFactor*few {
		t.Errorf("200 lookups take %v with 50,000 rules and %v with 10 rules", many, few)
	}
}
