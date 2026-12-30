package server

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// newLines returns the lines that the log got since the last call, without their times.
func newLines(logged *logText, seen *int) []string {
	text := logged.String()
	part := text[*seen:]
	*seen = len(text)
	var lines []string
	for _, line := range strings.Split(strings.TrimSuffix(part, "\n"), "\n") {
		if _, after, ok := strings.Cut(line, "[DINIS] "); ok {
			lines = append(lines, after)
		}
	}
	return lines
}

// The first error gets its line at once. After that, the log gets one line each minute with
// the number of the errors and the last one, while errors come. The test uses the clock of
// synctest, so it does not wait.
func TestRepeatedErrorWritesOneLineEachMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logged := captureLog(t)
		seen := 0
		expect := func(when string, want ...string) {
			t.Helper()
			synctest.Wait()
			if got := newLines(logged, &seen); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("%s: expected the lines %q, got %q", when, want, got)
			}
		}
		var e repeatedError

		e.log("error 1")
		expect("the first error", "error 1")
		for i := 2; i <= 100; i++ {
			e.log(fmt.Sprintf("error %d", i))
		}
		time.Sleep(59 * time.Second)
		expect("99 more errors, before the end of the minute")
		time.Sleep(2 * time.Second)
		expect("the end of the minute", "99 more error(s) of this kind in the last minute. The last one: error 100")

		// The next minute also has an error: no line at once
		e.log("error 101")
		expect("an error in the second minute")
		time.Sleep(time.Minute)
		expect("the end of the second minute", "1 more error(s) of this kind in the last minute. The last one: error 101")

		// A minute with no error, and then a first error again
		time.Sleep(2 * time.Minute)
		expect("two minutes with no error")
		e.log("error 102")
		expect("an error after a minute with no error", "error 102")

		// flush does not wait for the end of the minute, and the timer writes nothing later
		e.log("error 103")
		e.flush()
		expect("flush", "1 more error(s) of this kind in the last minute. The last one: error 103")
		e.flush()
		time.Sleep(5 * time.Minute)
		expect("after flush")

		// DINIS stops, and the process can end before the end of a minute: each error that
		// comes after flush gets its line at once
		e.log("error 104")
		e.log("error 105")
		e.log("error 106")
		expect("three errors after flush", "error 104", "error 105", "error 106")
	})
}

// Handlers of requests run at the same time. The race detector of CI looks at this test.
func TestRepeatedErrorFromManyGoroutines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logged := captureLog(t)
		seen := 0
		var e repeatedError
		for range 50 {
			go func() {
				for range 10 {
					e.log("the error")
					time.Sleep(20 * time.Second)
				}
			}()
		}
		time.Sleep(90 * time.Second)
		e.flush()
		time.Sleep(10 * time.Minute)
		synctest.Wait()

		total := 0
		for _, line := range newLines(logged, &seen) {
			n := 1
			if line != "the error" {
				if _, err := fmt.Sscanf(line, "%d more error(s)", &n); err != nil {
					t.Fatalf("the line %q has no number: %v", line, err)
				}
			}
			total += n
		}
		if total != 500 {
			t.Errorf("the lines give %d errors, expected 500", total)
		}
	})
}

// An error each 5 seconds for one hour, as for the alert state while the disk is full: 720
// errors give one line and then a maximum of one line each minute. The numbers of the lines
// give all errors.
func TestRepeatedErrorCountsEachError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logged := captureLog(t)
		seen := 0
		var e repeatedError
		for range 720 {
			e.log("the error")
			time.Sleep(5 * time.Second)
		}
		e.flush()
		synctest.Wait()

		lines := newLines(logged, &seen)
		if len(lines) < 2 || len(lines) > 62 || lines[0] != "the error" {
			t.Fatalf("expected the first error and a maximum of 61 more lines, got %d lines: %.500q", len(lines), lines)
		}
		total := 1
		for _, line := range lines[1:] {
			n := 0
			if _, err := fmt.Sscanf(line, "%d more error(s)", &n); err != nil {
				t.Fatalf("the line %q has no number: %v", line, err)
			}
			total += n
		}
		if total != 720 {
			t.Errorf("the lines give %d errors, expected 720", total)
		}
	})
}
