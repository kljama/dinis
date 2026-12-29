package influxdb

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// InfluxDB refuses a line if a tag value has a tab or ends with a backslash. It refuses the
// full request, with the lines of all other hosts, if a value is not UTF-8. InfluxDB 3 Core
// 3.12 refused the first group of values before DINIS cleaned them. It accepts each expected
// value of this test (checked with a real instance).
func TestTagValuesThatInfluxDBRefuses(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"tab", "core\tswitch", `core\ switch`},
		{"other control characters", "a\x00b\x1bc\x7fd", `a\ b\ c\ d`},
		{"backslash at the end", `rack\`, `rack`},
		{"backslashes at the end", `rack\\\`, `rack`},
		{"backslash in the middle", `C:\share`, `C:\\share`},
		{"backslash before a space at the end", `rack\ `, `rack\\\ `},
		{"only a backslash", `\`, ``},
		{"byte that is not UTF-8 (ü in Latin-1)", "B\xfcro", "B\uFFFDro"},
		{"text that ends in the middle of a character", "B\xc3", "B\uFFFD"},
		{"umlauts and emoji stay", "Büro 🚀", `Büro\ 🚀`},
		// More values that an older DINIS version can have in its data file
		{"only control characters", "\t\n", `\ \ `},
		{"backslash before a tab at the end", "rack\\\t", `rack\\\ `},
		{"only a space", " ", `\ `},
		{"backslash before a comma at the end", `a\,`, `a\\\,`},
		{"backslash before an equals sign at the end", `a\=`, `a\\\=`},
	}
	for _, tc := range tests {
		got := escapeTag(tc.input)
		if got != tc.want {
			t.Errorf("%s: escapeTag(%q) = %q, want %q", tc.name, tc.input, got, tc.want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("%s: escapeTag(%q) = %q is not UTF-8", tc.name, tc.input, got)
		}
		if strings.HasSuffix(got, `\`) || strings.ContainsAny(got, "\t\n\r") {
			t.Errorf("%s: escapeTag(%q) = %q ends with a backslash or has a tab or a line break", tc.name, tc.input, got)
		}
	}
}

// writeCapture is an InfluxDB stub that keeps the body of the last write and answers with
// the given status and body.
type writeCapture struct {
	mu     sync.Mutex
	last   string
	status int
	answer string
}

func (c *writeCapture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.last = string(body)
	status, answer := c.status, c.answer
	c.mu.Unlock()
	w.WriteHeader(status)
	_, _ = io.WriteString(w, answer)
}

func (c *writeCapture) lastBody() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

func newCapturedWriter(t *testing.T, status int, answer string) (*Writer, *writeCapture) {
	t.Helper()
	capture := &writeCapture{status: status, answer: answer}
	srv := httptest.NewServer(capture)
	t.Cleanup(srv.Close)
	w := NewWriter(Config{URL: srv.URL, Bucket: "dinis", FlushInterval: time.Hour})
	t.Cleanup(w.Stop)
	return w, capture
}

// The lines that DINIS sends for hosts with such aliases are lines that InfluxDB accepts.
func TestWriteProbeCleansAliasAndDescription(t *testing.T) {
	w, capture := newCapturedWriter(t, http.StatusNoContent, "")
	ts := time.Unix(0, 1000000000)
	w.WriteProbe("10.0.0.1", `rack\`, "10.0.0.0/24", 1, true, ts)
	w.WriteProbe("10.0.0.2", `\`, "10.0.0.0/24", 1, true, ts)
	w.WriteProbe("10.0.0.3", "core\tswitch", "", 1, true, ts)
	w.WriteProbe("10.0.0.4", "B\xfcro", "", 1, true, ts)
	w.flush()

	want := "icmp_probe,ip=10.0.0.1,subnet=10.0.0.0/24,alias=rack latency_ms=1.000,success=1i 1000000000\n" +
		"icmp_probe,ip=10.0.0.2,subnet=10.0.0.0/24 latency_ms=1.000,success=1i 1000000000\n" +
		"icmp_probe,ip=10.0.0.3,alias=core\\ switch latency_ms=1.000,success=1i 1000000000\n" +
		"icmp_probe,ip=10.0.0.4,alias=B\uFFFDro latency_ms=1.000,success=1i 1000000000\n"
	got := capture.lastBody()
	if got != want {
		t.Errorf("unexpected line protocol:\n got: %q\nwant: %q", got, want)
	}
	if !utf8.ValidString(got) {
		t.Error("the request body is not UTF-8: InfluxDB refuses the full request")
	}
}

// InfluxDB writes the valid lines of a request and refuses the other lines (partial write).
// Its answer lists the refused lines. Only these lines are dropped lines: before, DINIS
// counted all lines of the request.
func TestWriterCountsOnlyRefusedLinesOfPartialWrite(t *testing.T) {
	answer := `{"error":"partial write of line protocol occurred","data":[` +
		`{"error_message":"Expected at least one space character, got end of input","line_number":2,"original_line":"icmp_probe,ip=10.0.0.2,alias=x\\ latency_ms=1.000"}]}`
	w, _ := newCapturedWriter(t, http.StatusBadRequest, answer)
	for _, ip := range []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"} {
		w.WriteProbe(ip, "", "", 1, true, time.Now())
	}
	w.flush()

	s := w.Stats()
	if s.DroppedLines != 1 {
		t.Errorf("expected 1 dropped line (InfluxDB refused 1 of 3), got %d", s.DroppedLines)
	}
	if s.WriteErrors != 1 {
		t.Errorf("expected 1 write error, got %d", s.WriteErrors)
	}
	if s.BufferedBytes != 0 {
		t.Errorf("expected an empty buffer: a refused write is not sent again, got %d bytes", s.BufferedBytes)
	}
}

// If the answer of InfluxDB does not list the refused lines, all lines of the request count
// as dropped lines. An answer that is not complete JSON text is such an answer.
func TestWriterCountsAllLinesIfInfluxDBRefusesTheRequest(t *testing.T) {
	for _, answer := range []string{
		"body content is not valid utf8: invalid utf-8 sequence of 1 bytes from index 15",
		`{"error":"the database is read-only"}`,
		`{"error":"partial write of line protocol occurred","data":[]}`,
		`{"error":"more refused lines than lines in the request","data":[{"line_number":1},{"line_number":2},{"line_number":3},{"line_number":4}]}`,
		`{"error":"partial write of line protocol occurred","data":[{"error_message":"not complete","line_number":1`,
		"",
	} {
		w, _ := newCapturedWriter(t, http.StatusBadRequest, answer)
		for _, ip := range []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"} {
			w.WriteProbe(ip, "", "", 1, true, time.Now())
		}
		w.flush()
		if s := w.Stats(); s.DroppedLines != 3 || s.WriteErrors != 1 {
			t.Errorf("answer %q: expected 3 dropped lines and 1 write error, got %d and %d", answer, s.DroppedLines, s.WriteErrors)
		}
	}
}

// The log shows only the start of a long answer of InfluxDB.
func TestShortTextLimitsTheLogLine(t *testing.T) {
	if got := shortText(strings.Repeat("x", 400)); len(got) != 303 || !strings.HasSuffix(got, "...") {
		t.Errorf("expected 300 characters and \"...\", got %d characters: %q", len(got), got)
	}
	if got := shortText("  the database is read-only\n"); got != "the database is read-only" {
		t.Errorf("expected the text without the spaces at the ends, got %q", got)
	}
}

// The reason for the log has the same limit if it comes from a JSON answer of InfluxDB.
func TestRefusedLinesLimitsTheReason(t *testing.T) {
	long := strings.Repeat("x", 5000)
	for _, tc := range []struct {
		answer string
		want   int // refused lines of a request with 3 lines
	}{
		{`{"error":"partial write of line protocol occurred","data":[{"error_message":"` + long + `","line_number":1}]}`, 1},
		{`{"error":"` + long + `"}`, 3},
		{long, 3},
	} {
		refused, reason := refusedLines([]byte(tc.answer), 3)
		if len(reason) != 303 || !strings.HasSuffix(reason, "...") {
			t.Errorf("answer %.50q: expected a reason of 300 bytes and \"...\", got %d bytes", tc.answer, len(reason))
		}
		if refused != tc.want {
			t.Errorf("answer %.50q: expected %d refused lines, got %d", tc.answer, tc.want, refused)
		}
	}
}
