package main

import (
	"bufio"
	"fmt"
	"io"
	"slices"
	"strings"
)

// A reviewedList is the content of one of the two lists that a change adds lines to: the
// reason for each key. The names have the form of the report, for example
// "pkg/alerts ResolveIfCleanup".
//
// scripts/bench-removed.txt has the benchmarks that a change removes or renames on purpose.
// A key is a package and a name.
//
// scripts/bench-accepted.txt has the regressions that a change brings on purpose. A key is
// a package, a name and one value of the gate.
type reviewedList map[string]string

// lists are the two lists as the head and the base have them.
type lists struct {
	removed, removedBase, accepted, acceptedBase reviewedList
}

// The values that the gate compares.
var values = []string{"ns/op", "B/op", "allocs/op"}

// parseRemovals reads the list of removed benchmarks.
func parseRemovals(r io.Reader) (reviewedList, error) {
	return parseList(r, 2, "a package, a name and a reason", nil)
}

// parseAccepted reads the list of accepted regressions.
func parseAccepted(r io.Reader) (reviewedList, error) {
	return parseList(r, 3, "a package, a name, a value and a reason", func(key []string) error {
		if !slices.Contains(values, key[2]) {
			return fmt.Errorf("%q is not ns/op, B/op or allocs/op", key[2])
		}
		return nil
	})
}

// parseList reads a list. Each line has the keyFields fields of the key and then the
// reason. An empty line and a line that starts with # are comments.
func parseList(r io.Reader, keyFields int, fieldsOfALine string, check func(key []string) error) (reviewedList, error) {
	list := reviewedList{}
	scanner := bufio.NewScanner(r)
	for n := 1; scanner.Scan(); n++ {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) <= keyFields {
			return nil, fmt.Errorf("line %d: expected %s", n, fieldsOfALine)
		}
		if check != nil {
			if err := check(fields[:keyFields]); err != nil {
				return nil, fmt.Errorf("line %d: %w", n, err)
			}
		}
		key := strings.Join(fields[:keyFields], " ")
		if _, ok := list[key]; ok {
			return nil, fmt.Errorf("line %d: a second line for %s", n, key)
		}
		list[key] = strings.Join(fields[keyFields:], " ")
	}
	return list, scanner.Err()
}

// permits reports whether the change itself has this line: the list of the head has one for
// the key, and the list of the base does not have the same line. So a line of an older
// change has no effect.
func permits(headList, baseList reviewedList, key string) bool {
	reason, listed := headList[key]
	old, before := baseList[key]
	return listed && !(before && old == reason)
}

// older reports whether the list of the base has the same line as the list of the head.
func older(headList, baseList reviewedList, key string) bool {
	_, listed := headList[key]
	return listed && !permits(headList, baseList, key)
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
