package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dinis/pkg/store"
)

// A request body is one JSON value. Before, DINIS read the first JSON value of the body and
// ignored the rest: it used a body that it did not read in full. A body with more data is
// now an error, and DINIS changes nothing.
func TestBodyWithDataAfterTheJSONValueIsRefused(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	// A sweep or a rebuild in this test must not use the public default targets
	_ = coord.store.DeleteCIDR("1.1.1.1/32")
	_ = coord.store.DeleteCIDR("8.8.8.8/32")
	settings := coord.store.GetSettings()
	cidrs := len(coord.store.GetCIDRs())

	cases := []struct {
		name, method, target, body string
	}{
		{"text after the value", http.MethodPost, "/api/exclusions", `{"rule":"192.0.2.9"} garbage`},
		{"a second value", http.MethodPost, "/api/exclusions", `{"rule":"192.0.2.9"}{"rule":"192.0.2.10"}`},
		{"a second value on the next line", http.MethodPost, "/api/exclusions", "{\"rule\":\"192.0.2.9\"}\n{\"rule\":\"192.0.2.10\"}"},
		{"settings with text after the value", http.MethodPut, "/api/settings", `{"intervalSec":30}x`},
		{"optional body with text after the value", http.MethodPost, "/api/discovery/run", `{} garbage`},
		{"optional body with a second value", http.MethodPost, "/api/discovery/run", `{}{"cidr":"127.0.0.1/32"}`},
		{"optional body of a DELETE with text after the value", http.MethodDelete, "/api/cidrs", `{"cidr":"127.0.0.1/32"} x`},
	}
	for _, tc := range cases {
		rec := serve(srv, tc.method, tc.target, tc.body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Invalid JSON payload") {
			t.Errorf("%s: expected 400 \"Invalid JSON payload\", got %d: %s", tc.name, rec.Code, rec.Body.String())
		}
	}

	if n := len(coord.store.GetExclusions()); n != 0 {
		t.Errorf("a refused request saved %d exclusion rule(s)", n)
	}
	if got := coord.store.GetSettings(); got != settings {
		t.Errorf("a refused request changed the settings: %+v", got)
	}
	if n := len(coord.store.GetCIDRs()); n != cidrs {
		t.Errorf("a refused request changed the CIDRs: %d, before %d", n, cidrs)
	}
	coord.discMu.RLock()
	used := !coord.discoveryLastTriggered.IsZero()
	pending := coord.discPendingAll || len(coord.discPending) > 0
	coord.discMu.RUnlock()
	if used || pending || coord.GetDiscoveryStatus().IsScanning {
		t.Error("a refused request started a discovery sweep or used its rate limit")
	}
}

// White space after the value is not data. A file from an editor ends with a line break.
func TestBodyWithWhiteSpaceAfterTheJSONValueIsAccepted(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	rec := serve(srv, http.MethodPost, "/api/exclusions", "{\"rule\":\"192.0.2.9\"}\r\n \t\n")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if n := len(coord.store.GetExclusions()); n != 1 {
		t.Errorf("expected 1 exclusion rule, got %d", n)
	}
}

// The limit of the request applies to the full body. Before, a small JSON value at the start
// of a body that is longer than the limit was accepted.
func TestBodyLongerThanTheLimitAfterTheJSONValueIsRefused(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	body := `{"rule":"192.0.2.9"}` + strings.Repeat(" ", maxRequestBodyBytes+1)
	rec := serve(srv, http.MethodPost, "/api/exclusions", body)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("expected 413, got %d: %.120s", rec.Code, rec.Body.String())
	}
	if n := len(coord.store.GetExclusions()); n != 0 {
		t.Errorf("the refused request saved %d exclusion rule(s)", n)
	}
}

// decodeOptionalJSON accepts a request without a body, an empty body and a body of white
// space as "no body". JSON null is a value that sets no field.
func TestOptionalBodyForms(t *testing.T) {
	type target struct {
		CIDR string `json:"cidr"`
	}
	decode := func(body string) (target, error) {
		v := target{CIDR: "unchanged"}
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		return v, decodeOptionalJSON(req, &v)
	}

	for _, body := range []string{"", " \r\n\t ", "null", "{}", " {} \n"} {
		if v, err := decode(body); err != nil || v.CIDR != "unchanged" {
			t.Errorf("body %q: expected no error and no change, got %v and %q", body, err, v.CIDR)
		}
	}
	if v, err := decode(`{"cidr":"10.0.0.0/24"}` + "\n"); err != nil || v.CIDR != "10.0.0.0/24" {
		t.Errorf("valid body: expected the CIDR, got %v and %q", err, v.CIDR)
	}
	for _, body := range []string{`{"cidr":`, `x`, `{} x`, `{}{}`, `null null`, `{"cidr":5}`} {
		if _, err := decode(body); err == nil {
			t.Errorf("body %q: expected an error", body)
		}
	}

	// A request without a body (a nil Body) is not an error
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Body = nil
	var v target
	if err := decodeOptionalJSON(req, &v); err != nil {
		t.Errorf("nil body: expected no error, got %v", err)
	}
}

// The answer for a body that is too long gives the limit of the endpoint. The CSV import and
// the configuration import have a higher limit than the other requests. Before, the answer
// of the CSV import gave the limit of the other requests.
func TestTooLongBodyAnswerGivesTheLimitOfTheEndpoint(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	for _, tc := range []struct {
		method, target, body string
		limit                int
	}{
		{http.MethodPost, "/api/exclusions", `{"rule":"` + strings.Repeat("x", maxRequestBodyBytes) + `"}`, maxRequestBodyBytes},
		{http.MethodPost, "/api/hosts/import", "ip,alias\n" + strings.Repeat("x", maxImportBodyBytes), maxImportBodyBytes},
	} {
		rec := serve(srv, tc.method, tc.target, tc.body)
		want := fmt.Sprintf("%d", tc.limit)
		if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s %s: expected 413 with the limit %s, got %d: %s", tc.method, tc.target, want, rec.Code, rec.Body.String())
		}
	}
}

// A configuration file is one JSON value too. DINIS does not apply a file with more data
// after the value, and the preview reports the error.
func TestConfigFileWithDataAfterTheJSONValueIsRefused(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	// A rebuild of the target list in this test must not use the public default targets
	_ = coord.store.DeleteCIDR("1.1.1.1/32")
	_ = coord.store.DeleteCIDR("8.8.8.8/32")
	if err := coord.store.AddOrUpdateExclusion(store.ExclusionConfig{Rule: "192.0.2.9", Enabled: true}); err != nil {
		t.Fatalf("the test could not add an exclusion rule: %v", err)
	}
	cidrs := len(coord.store.GetCIDRs())
	if cidrs == 0 {
		t.Fatal("the test needs a CIDR in the configuration")
	}
	settings := coord.store.GetSettings()
	if settings.IntervalSec == 45 {
		t.Fatal("the test needs a probe interval that is not 45 seconds")
	}

	// A valid file. If DINIS applies it, DINIS deletes all CIDRs and all exclusion rules,
	// and it changes the probe interval.
	file := `{"version":1,"settings":{"intervalSec":45},"cidrs":[],"exclusions":[]}`
	const syntax, moreData = "invalid character", "data after the JSON value"
	for _, tc := range []struct {
		name, method, target, body, reason string
	}{
		{"apply, text after the value", http.MethodPut, "/api/config", file + " x", syntax},
		{"apply, a second value", http.MethodPut, "/api/config", file + file, moreData},
		{"apply with POST, a second value on the next line", http.MethodPost, "/api/config", file + "\n" + file, moreData},
		{"preview, text after the value", http.MethodPost, "/api/config/preview", file + " x", syntax},
		{"preview, a second value", http.MethodPost, "/api/config/preview", file + file, moreData},
	} {
		rec := serve(srv, tc.method, tc.target, tc.body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid configuration file") {
			t.Errorf("%s: expected 400 \"invalid configuration file\", got %d: %.200s", tc.name, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), tc.reason) {
			t.Errorf("%s: expected the reason %q, got: %.200s", tc.name, tc.reason, rec.Body.String())
		}
		// A refused file must change nothing. After a change, the next cases have no use.
		changed := false
		if n := len(coord.store.GetCIDRs()); n != cidrs {
			t.Errorf("%s: the refused file changed the CIDRs: %d, before %d", tc.name, n, cidrs)
			changed = true
		}
		if n := len(coord.store.GetExclusions()); n != 1 {
			t.Errorf("%s: the refused file changed the exclusion rules: %d, before 1", tc.name, n)
			changed = true
		}
		if got := coord.store.GetSettings(); got != settings {
			t.Errorf("%s: the refused file changed the settings: %+v, before %+v", tc.name, got, settings)
			changed = true
		}
		if changed {
			t.FailNow()
		}
	}

	// The same file with a line break at the end is valid
	rec := serve(srv, http.MethodPost, "/api/config/preview", file+"\n")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"valid":true`) {
		t.Errorf("file with a line break at the end: expected 200 and a valid file, got %d: %.200s", rec.Code, rec.Body.String())
	}
}

// decodeJSON is for a body that is necessary: an empty body is an error.
func TestRequiredBodyForms(t *testing.T) {
	type target struct {
		Rule string `json:"rule"`
	}
	for _, body := range []string{"", " \n", `{"rule":`, `{"rule":"a"} x`, `{"rule":"a"}{}`} {
		var v target
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		if err := decodeJSON(req, &v); err == nil {
			t.Errorf("body %q: expected an error", body)
		}
	}
	var v target
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{\"rule\":\"a\"}\n"))
	if err := decodeJSON(req, &v); err != nil || v.Rule != "a" {
		t.Errorf("valid body: expected the rule, got %v and %q", err, v.Rule)
	}
}
