package server

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// dashboardFiles returns the built-in files of the dashboard: the path in web_dist and the
// content.
func dashboardFiles(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := fs.WalkDir(embeddedAssets, "web_dist", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := embeddedAssets.ReadFile(path)
		files[strings.TrimPrefix(path, "web_dist/")] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// forbiddenInDashboard are the texts that a file of the dashboard must not have.
var forbiddenInDashboard = []struct {
	what    string
	pattern *regexp.Regexp
}{
	{"a URL of another site", regexp.MustCompile(`(?i)https?://|wss?://|(?:(?:src|srcset|href|url)\s*=|\b(?:url|fetch|import|EventSource|WebSocket)\s*\(|@import)\s*["'\x60]?//`)},
	// A value in quotes can have each character, for example style="display:none;". Outside of
	// the quotes, a semicolon is JavaScript and not a tag.
	{"an attribute with a script", regexp.MustCompile(`(?i)<[a-z](?:[^<>;"']|"[^"]*"|'[^']*')*(?:[\s/]|"[^"]*"|'[^']*')on[a-z]+\s*=`)},
	{"a javascript: URL", regexp.MustCompile(`(?i)javascript:`)},
	{"code that makes a script of text", regexp.MustCompile(`\beval\s*\(|\bFunction\s*\(`)},
}

var (
	scriptTag    = regexp.MustCompile(`(?i)<script\b[^>]*>`)
	srcAttribute = regexp.MustCompile(`(?i)\ssrc\s*=`)
)

// dashboardFaults returns the texts in a file of the dashboard that load a file of another site
// or that the Content-Security-Policy stops.
func dashboardFaults(content string) []string {
	var faults []string
	for _, tag := range scriptTag.FindAllString(content, -1) {
		if !srcAttribute.MatchString(tag) {
			faults = append(faults, "a script element without src: "+tag)
		}
	}
	for _, f := range forbiddenInDashboard {
		if found := f.pattern.FindString(content); found != "" {
			faults = append(faults, f.what+": "+found)
		}
	}
	return faults
}

// The dashboard loads all its files from DINIS. Before, it loaded its fonts from Google: each
// browser that opened it sent its IP address to Google, and a system with no connection to the
// internet had other fonts.
//
// The Content-Security-Policy stops scripts in the HTML code. The dashboard must have none, or
// they stop with no error in the tests: a script element without src, an attribute such as
// onclick, and a javascript: URL. The test reads the text of the files, so it finds only what
// is written there in the usual form.
func TestDashboardLoadsOnlyItsOwnFiles(t *testing.T) {
	checked := 0
	for name, content := range dashboardFiles(t) {
		switch filepath.Ext(name) {
		case ".html", ".css", ".js":
			checked++
			for _, fault := range dashboardFaults(content) {
				t.Errorf("%s has %.160q", name, fault)
			}
		}
	}
	if checked < 4 {
		t.Errorf("expected to check index.html, app.js, style.css and fonts/fonts.css, checked %d files", checked)
	}
}

func TestDashboardFaults(t *testing.T) {
	for _, bad := range []string{
		`<link href="https://fonts.example/css" rel="stylesheet">`,
		`<script src="//cdn.example/x.js"></script>`,
		`@import "//cdn.example/x.css";`,
		`background: url(//cdn.example/x.png)`,
		"fetch(`//api.example/x`)",
		`new WebSocket('wss://live.example')`,
		`new EventSource('//live.example/s')`,
		`import('//cdn.example/m.js')`,
		`<img srcset="//cdn.example/a.png">`,
		`<script>run()</script>`,
		`<script >run()</script>`,
		`<script type="module">run()</script>`,
		`<button class="a" onclick="run()">`,
		`<button onclick=run()>`,
		`<button style="display:none;" onclick="run()">`,
		`<button style='display:none;'onclick='run()'>`,
		`<div title="a > b" onclick="run()">`,
		`const url = '//api.example/x'; fetch(url)`,
		`<svg/onload=run()>`,
		`<a href="javascript:run()">`,
		`eval(text)`,
		`new Function ('run()')`,
	} {
		if len(dashboardFaults(bad)) == 0 {
			t.Errorf("found no fault in %q", bad)
		}
	}
	for _, good := range []string{
		`<script src="app.js"></script>`,
		`<script defer  src="app.js"></script>`,
		`<script type="module" src="app.js"></script>`,
		`<button class="button on" data-action="run">`,
		`const url = '/api/hosts'; // the path of the hosts`,
		`src: url("inter-latin.woff2") format("woff2");`,
		`const f = function (a) { return a; };`,
		`for (let i = 0; i <count; i++) { const online = 1; }`,
	} {
		if faults := dashboardFaults(good); len(faults) != 0 {
			t.Errorf("found %q in %q", faults, good)
		}
	}
}

// DINIS serves each font file that fonts.css names, and there is no font file that it does not
// name. The license of the fonts (SIL Open Font License) must go with the files.
func TestDashboardFonts(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	files := dashboardFiles(t)
	if !strings.Contains(files["index.html"], `<link rel="stylesheet" href="fonts/fonts.css">`) {
		t.Error("index.html does not load fonts/fonts.css")
	}

	named := map[string]bool{}
	for _, match := range regexp.MustCompile(`url\("([^"]+)"\)`).FindAllStringSubmatch(files["fonts/fonts.css"], -1) {
		named["fonts/"+match[1]] = true
	}
	if len(named) == 0 {
		t.Fatal("fonts.css names no font file")
	}
	for name := range named {
		rec := serve(srv, http.MethodGet, "/"+name, "")
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "wOF2") {
			t.Errorf("GET /%s: expected 200 and a WOFF2 file, got %d and %d bytes", name, rec.Code, rec.Body.Len())
		}
		if got := rec.Header().Get("Content-Type"); got != "font/woff2" {
			t.Errorf("GET /%s: expected the content type font/woff2, got %q", name, got)
		}
	}
	for name := range files {
		if strings.HasSuffix(name, ".woff2") && !named[name] {
			t.Errorf("fonts.css does not name the font file %s", name)
		}
	}
	for _, name := range []string{"fonts/OFL-Inter.txt", "fonts/OFL-JetBrainsMono.txt"} {
		if !strings.Contains(files[name], "SIL OPEN FONT LICENSE Version 1.1") {
			t.Errorf("%s does not have the text of the license", name)
		}
	}
}

// Each answer for a file of the built-in dashboard has the Content-Security-Policy, also a 304
// answer. A directory of the operator (-static) gets none: its page can load files of other
// sites, and the policy of the built-in dashboard would stop them.
func TestDashboardContentSecurityPolicy(t *testing.T) {
	srv, coord, cleanup := setupTestServer(t)
	defer cleanup()
	etag := serve(srv, http.MethodGet, "/app.js", "").Header().Get("ETag")
	for _, tc := range []struct {
		path, ifNoneMatch string
		want              int
	}{
		{"/", "", http.StatusOK},
		{"/app.js", "", http.StatusOK},
		{"/app.js", etag, http.StatusNotModified},
		{"/fonts/fonts.css", "", http.StatusOK},
		{"/not-there", "", http.StatusNotFound},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		if tc.ifNoneMatch != "" {
			req.Header.Set("If-None-Match", tc.ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("GET %s: expected %d, got %d", tc.path, tc.want, rec.Code)
		}
		policy := rec.Header().Get("Content-Security-Policy")
		for _, part := range []string{"default-src 'none'", "script-src 'self'", "style-src 'self' 'unsafe-inline'", "font-src 'self'", "img-src 'self'", "connect-src 'self'", "base-uri 'none'", "form-action 'none'", "frame-ancestors 'self'"} {
			if !strings.Contains("; "+policy+";", "; "+part+";") {
				t.Errorf("GET %s (%d): expected a Content-Security-Policy with %q, got %q", tc.path, tc.want, part, policy)
			}
		}
	}
	summary := serve(srv, http.MethodGet, "/api/summary", "")
	if policy, ok := summary.Header()["Content-Security-Policy"]; ok || summary.Code != http.StatusOK {
		t.Errorf("GET /api/summary: expected 200 and no Content-Security-Policy, got %d and %q", summary.Code, policy)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<p>the page of the operator</p>"), 0644); err != nil {
		t.Fatal(err)
	}
	rec := serve(NewServer(coord, dir), http.MethodGet, "/", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "the page of the operator") {
		t.Fatalf("GET / with a directory of the operator: expected its page, got %d: %.200s", rec.Code, rec.Body.String())
	}
	if policy, ok := rec.Header()["Content-Security-Policy"]; ok {
		t.Errorf("expected no Content-Security-Policy for a directory of the operator, got %q", policy)
	}
}

// A browser can move an element or change its opacity without a new paint of the page. Most other
// properties in an animation, for example box-shadow, make it paint the page for each frame.
func TestDashboardAnimationsNeedNoPaint(t *testing.T) {
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(dashboardFiles(t)["style.css"], "")
	keyframes := regexp.MustCompile(`(?s)@keyframes\s+([\w-]+)\s*\{((?:[^{}]*\{[^{}]*\})*)\s*\}`).FindAllStringSubmatch(css, -1)
	if len(keyframes) == 0 || len(keyframes) != strings.Count(css, "@keyframes") {
		t.Fatalf("expected to read all %d animations, got %d", strings.Count(css, "@keyframes"), len(keyframes))
	}
	property := regexp.MustCompile(`([\w-]+)\s*:`)
	for _, k := range keyframes {
		for _, p := range property.FindAllStringSubmatch(k[2], -1) {
			if p[1] != "transform" && p[1] != "opacity" {
				t.Errorf("animation %s: expected only transform and opacity, got %s", k[1], p[1])
			}
		}
	}
}

// A request of the dashboard can fail. The page must then not show an empty list as "all hosts
// are online", and it must not say that it deleted an item. This test reads only the text of
// app.js. It checks the six texts below, and it finds a line that starts with a request and drops
// the answer. It does not find a new list with a different text, or a request whose answer is
// kept and not checked.
func TestDashboardChecksFailedRequests(t *testing.T) {
	app := dashboardFiles(t)["app.js"]
	lines := strings.Split(app, "\n")

	ignored := regexp.MustCompile(`^\s*(await )?apiFetch\(`)
	for i, line := range lines {
		if ignored.MatchString(line) && !strings.Contains(line, ".then(") {
			t.Errorf("app.js:%d: the request does not use its answer: %s", i+1, strings.TrimSpace(line))
		}
	}
	for _, text := range []string{
		"All monitored hosts are online and reachable.",
		"Zero outliers or degraded hosts detected!",
		"No past incident history recorded yet.",
		"No CIDRs configured. Add a subnet above.",
		"No subnets configured yet. Click",
		"No IP exclusion rules defined.",
	} {
		found := false
		for i, line := range lines {
			if strings.Contains(line, text) {
				found = true
				if !strings.Contains(line, "missingDataText(") && !strings.Contains(line, "escapeHtml(missing)") {
					t.Errorf("app.js:%d: %q also shows if the request failed", i+1, text)
				}
			}
		}
		if !found {
			t.Errorf("app.js does not have the text %q", text)
		}
	}
}
