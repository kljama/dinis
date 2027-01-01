package main

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// removals is the content of a list of benchmarks that a change removes or renames on
// purpose, scripts/bench-removed.txt: the reason for each name. The name has the form of
// the report, for example "pkg/alerts ResolveIfCleanup".
type removals map[string]string

// parseRemovals reads such a list. Each line has a package, a name and a reason. An empty
// line and a line that starts with # are comments.
func parseRemovals(r io.Reader) (removals, error) {
	list := removals{}
	scanner := bufio.NewScanner(r)
	for n := 1; scanner.Scan(); n++ {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) < 3 {
			return nil, fmt.Errorf("line %d: expected a package, a name and a reason", n)
		}
		name := fields[0] + " " + fields[1]
		if _, ok := list[name]; ok {
			return nil, fmt.Errorf("line %d: a second line for %s", n, name)
		}
		list[name] = strings.Join(fields[2:], " ")
	}
	return list, scanner.Err()
}

// permits reports whether the change says that it removes this benchmark: the list of the
// head has a line for it, and the list of the base does not have the same line. So a line
// of an older change cannot hide that a benchmark with the same name is lost later.
func permits(headList, baseList removals, name string) bool {
	reason, listed := headList[name]
	old, before := baseList[name]
	return listed && !(before && old == reason)
}

// parentRunsNothing reports whether a parent of this sub-benchmark now has a result of its
// own, which it does not have in the base. Then it returned before it ran its
// sub-benchmarks: the benchmark still exists, and no line of the list permits that.
func parentRunsNothing(base, head results, key string) bool {
	space := strings.IndexByte(key, ' ') // the package before it also has "/"
	for i := strings.LastIndexByte(key, '/'); i > space; i = strings.LastIndexByte(key, '/') {
		key = key[:i]
		h, inHead := head[key]
		b, inBase := base[key]
		if inHead && len(h.ns) > 0 && !(inBase && len(b.ns) > 0) {
			return true
		}
	}
	return false
}
