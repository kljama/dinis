package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"dinis/pkg/alerts"
	"dinis/pkg/store"
)

// jsonBody builds a JSON object from key and value pairs.
func jsonBody(t *testing.T, kv ...string) string {
	t.Helper()
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The alias and the notes of a host have a maximum length. Before, DINIS accepted a text of
// each size up to the limit of the request (1 MB), wrote it to the data file at each change,
// and sent the alias to InfluxDB with each probe result.
func TestHostMetaHasLengthLimits(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	addStaticHosts(coord, "10.0.0.1")

	put := func(alias, notes string) int {
		return serve(srv, http.MethodPut, "/api/hosts/10.0.0.1/meta", jsonBody(t, "alias", alias, "notes", notes)).Code
	}
	if code := put(strings.Repeat("a", maxNameLen+1), ""); code != http.StatusBadRequest {
		t.Errorf("alias of %d characters: expected 400, got %d", maxNameLen+1, code)
	}
	if code := put("", strings.Repeat("n", maxTextLen+1)); code != http.StatusBadRequest {
		t.Errorf("notes of %d characters: expected 400, got %d", maxTextLen+1, code)
	}
	if m := coord.store.GetAllHostMeta()["10.0.0.1"]; m.Alias != "" || m.Notes != "" {
		t.Errorf("a refused request changed the host: %+v", m)
	}

	// The limit counts characters, not bytes: "ü" has 2 bytes
	if code := put(strings.Repeat("ü", maxNameLen), strings.Repeat("ü", maxTextLen)); code != http.StatusOK {
		t.Errorf("alias and notes at the limit: expected 200, got %d", code)
	}
	if m := coord.store.GetAllHostMeta()["10.0.0.1"]; m.Alias != strings.Repeat("ü", maxNameLen) {
		t.Errorf("the alias at the limit was not saved: %d bytes", len(m.Alias))
	}
}

// An alias is one line of text. A tab or a line break (from a copy of a table cell, for
// example) becomes a space, and spaces at the two ends are removed.
func TestHostAliasIsOneLine(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	addStaticHosts(coord, "10.0.0.1")

	rec := serve(srv, http.MethodPut, "/api/hosts/10.0.0.1/meta", jsonBody(t, "alias", "  core\tswitch\r\n", "notes", "Rack 4"))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if m := coord.store.GetAllHostMeta()["10.0.0.1"]; m.Alias != "core switch" || m.Notes != "Rack 4" {
		t.Errorf("expected the alias %q and the notes %q, got %q and %q", "core switch", "Rack 4", m.Alias, m.Notes)
	}
	if h, _ := coord.pinger.GetHost("10.0.0.1"); h == nil || h.Alias != "core switch" {
		t.Errorf("expected the alias %q on the monitored host, got %+v", "core switch", h)
	}
}

// A JSON request with a byte that is not UTF-8 in the alias: the JSON decoder of Go replaces
// the byte with U+FFFD. The saved alias is UTF-8, which InfluxDB needs. (The CSV import
// refuses such a text: TestHostImportReportsInvalidText.)
func TestHostAliasFromJSONThatIsNotUTF8(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	addStaticHosts(coord, "10.0.0.1")

	rec := serve(srv, http.MethodPut, "/api/hosts/10.0.0.1/meta", "{\"alias\":\"B\xfcro\"}")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if m := coord.store.GetAllHostMeta()["10.0.0.1"]; m.Alias != "B\uFFFDro" {
		t.Errorf("expected the alias %q, got %q", "B\uFFFDro", m.Alias)
	}
}

// The alias of a host that DINIS does not monitor cannot be set. Before, DINIS saved it and
// answered 200 with the body "null". The CSV import already refused such hosts.
func TestHostMetaOfUnknownHostIsNotFound(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	rec := serve(srv, http.MethodPut, "/api/hosts/203.0.113.9/meta", `{"alias":"ghost"}`)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d: %s", rec.Code, rec.Body.String())
	}
	if m, ok := coord.store.GetAllHostMeta()["203.0.113.9"]; ok {
		t.Errorf("DINIS saved metadata for a host that it does not monitor: %+v", m)
	}
}

// The other text fields of the API have the same limits.
func TestTextFieldsHaveLengthLimits(t *testing.T) {
	longName := strings.Repeat("d", maxNameLen+1)
	longText := strings.Repeat("r", maxTextLen+1)
	cases := []struct {
		name, method, target, body string
	}{
		{"description of a new CIDR", http.MethodPost, "/api/cidrs", `{"cidr":"192.0.2.0/30","description":"` + longName + `"}`},
		{"description of a CIDR", http.MethodPut, "/api/cidrs", `{"cidr":"127.0.0.1/32","description":"` + longName + `"}`},
		{"reason of an exclusion rule", http.MethodPost, "/api/exclusions", `{"rule":"192.0.2.9","reason":"` + longText + `"}`},
		{"name in an acknowledgement", http.MethodPost, "/api/alerts/acknowledge", `{"ip":"127.0.0.1","ackBy":"` + longName + `"}`},
		{"note of an acknowledgement", http.MethodPost, "/api/alerts/acknowledge", `{"ip":"127.0.0.1","ackBy":"NOC","note":"` + longText + `"}`},
		{"name in an acknowledgement of all alerts", http.MethodPost, "/api/alerts/acknowledge-all", `{"ackBy":"` + longName + `"}`},
		{"note of an acknowledgement of all alerts", http.MethodPost, "/api/alerts/acknowledge-all", `{"ackBy":"NOC","note":"` + longText + `"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, coord, cleanup := setupTestServer(t)
			defer cleanup()
			rec := serve(srv, tc.method, tc.target, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("expected 400, got %d: %.200s", rec.Code, rec.Body.String())
			}
			if n := len(coord.store.GetExclusions()); n != 0 {
				t.Errorf("a refused request added an exclusion rule")
			}
			for _, c := range coord.store.GetCIDRs() {
				if c.CIDR == "192.0.2.0/30" || len(c.Description) > maxNameLen {
					t.Errorf("a refused request changed the CIDRs: %+v", c)
				}
			}
		})
	}
}

// The name in an acknowledgement is one line of text, as an alias. The note is a free text:
// it keeps its line breaks.
func TestAcknowledgementNameIsOneLine(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	coord.alerts.Trigger("192.0.2.77", "", "192.0.2.77/32", "Request timeout")
	coord.alerts.Trigger("192.0.2.78", "", "192.0.2.78/32", "Request timeout")

	rec := serve(srv, http.MethodPost, "/api/alerts/acknowledge",
		jsonBody(t, "ip", "192.0.2.77", "ackBy", " NOC\tAdmin\n", "note", "line 1\nline 2"))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var one alerts.Alert
	if err := json.Unmarshal(rec.Body.Bytes(), &one); err != nil {
		t.Fatal(err)
	}
	if one.AcknowledgedBy != "NOC Admin" || one.AckNote != "line 1\nline 2" {
		t.Errorf("expected the name %q and the note with its line break, got %q and %q", "NOC Admin", one.AcknowledgedBy, one.AckNote)
	}

	rec = serve(srv, http.MethodPost, "/api/alerts/acknowledge-all", jsonBody(t, "ackBy", "Night\r\nshift", "note", "all"))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var all []alerts.Alert
	if err := json.Unmarshal(rec.Body.Bytes(), &all); err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].IP != "192.0.2.78" || all[0].AcknowledgedBy != "Night shift" {
		t.Errorf("expected the other alert with the name %q, got %+v", "Night shift", all)
	}
}

// The description of a CIDR is one line of text, as an alias: DINIS shows it in place of
// the alias and sends it to InfluxDB.
func TestCIDRDescriptionIsOneLine(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	rec := serve(srv, http.MethodPost, "/api/cidrs", jsonBody(t, "cidr", "192.0.2.0/30", "description", " Lab\tnetwork\n"))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = serve(srv, http.MethodPut, "/api/cidrs", jsonBody(t, "cidr", "127.0.0.1/32", "description", "Local\thost "))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got := map[string]string{}
	for _, c := range coord.store.GetCIDRs() {
		got[c.CIDR] = c.Description
	}
	if got["192.0.2.0/30"] != "Lab network" || got["127.0.0.1/32"] != "Local host" {
		t.Errorf("expected the descriptions %q and %q, got %q and %q", "Lab network", "Local host", got["192.0.2.0/30"], got["127.0.0.1/32"])
	}
}

// The CSV import reports a row with a text that is too long or not UTF-8, and it does not
// use that row. A file in Latin-1 from a spreadsheet program has such bytes for umlauts.
// Before, DINIS saved them, and InfluxDB then refused all probe results: a request with one
// byte that is not UTF-8 is refused in full.
func TestHostImportReportsInvalidText(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	addStaticHosts(coord, "10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4", "10.0.0.5")

	csvData := "ip,alias,notes\n" +
		"10.0.0.1,B\xfcro,Latin-1\n" +
		"10.0.0.2," + strings.Repeat("a", maxNameLen+1) + ",\n" +
		"10.0.0.3,ok," + strings.Repeat("n", maxTextLen+1) + "\n" +
		"10.0.0.4,\"core\tswitch\",\"Rack 4\"\n" +
		"10.0.0.5,ok,Gr\xf6\xdfe\n"
	rec := serve(srv, http.MethodPost, "/api/hosts/import", csvData)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var res HostImportResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Rows != 5 || res.Updated != 1 || res.InvalidN != 4 || len(res.Invalid) != 4 {
		t.Fatalf("expected 5 rows, 1 updated and 4 invalid, got %+v", res)
	}
	for i, want := range []string{"line 2: the alias is not UTF-8", "line 3: the alias is too long", "line 4: the notes are too long", "line 6: the notes are not UTF-8"} {
		if !strings.HasPrefix(res.Invalid[i], want) {
			t.Errorf("invalid[%d]: expected the prefix %q, got %q", i, want, res.Invalid[i])
		}
	}
	meta := coord.store.GetAllHostMeta()
	if m := meta["10.0.0.4"]; m.Alias != "core switch" || m.Notes != "Rack 4" {
		t.Errorf("expected the valid row to be saved with a one-line alias, got %+v", m)
	}
	for _, ip := range []string{"10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.5"} {
		if m, ok := meta[ip]; ok && (m.Alias != "" || m.Notes != "") {
			t.Errorf("the invalid row of %s was saved: %.40q", ip, m.Alias)
		}
	}
}

// The configuration import refuses a file with a text that is too long, and it cleans the
// descriptions as the API does.
func TestConfigImportChecksTextFields(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()

	file := func(description, reason string) string {
		return fmt.Sprintf(`{"version":1,"cidrs":[{"cidr":"192.0.2.0/30","description":%q,"enabled":true}],"exclusions":[{"rule":"192.0.2.1","reason":%q,"enabled":true}]}`, description, reason)
	}
	preview := func(body string) ConfigChanges {
		t.Helper()
		rec := serve(srv, http.MethodPost, "/api/config/preview", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var ch ConfigChanges
		if err := json.Unmarshal(rec.Body.Bytes(), &ch); err != nil {
			t.Fatal(err)
		}
		return ch
	}

	if ch := preview(file(strings.Repeat("d", maxNameLen+1), "ok")); ch.Valid || len(ch.Errors) != 1 || !strings.HasPrefix(ch.Errors[0], "cidrs[0]: the description is too long") {
		t.Errorf("long description: expected one error for cidrs[0], got valid=%v %v", ch.Valid, ch.Errors)
	}
	if ch := preview(file("ok", strings.Repeat("r", maxTextLen+1))); ch.Valid || len(ch.Errors) != 1 || !strings.HasPrefix(ch.Errors[0], "exclusions[0]: the reason is too long") {
		t.Errorf("long reason: expected one error for exclusions[0], got valid=%v %v", ch.Valid, ch.Errors)
	}

	rec := serve(srv, http.MethodPut, "/api/config", file("Lab\tnetwork ", "ok"))
	if rec.Code != http.StatusOK {
		t.Fatalf("import: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var cidrs []store.CIDRConfig = coord.store.GetCIDRs()
	if len(cidrs) != 1 || cidrs[0].Description != "Lab network" {
		t.Errorf("expected one CIDR with the description %q, got %+v", "Lab network", cidrs)
	}
}
