package server

import (
	"io/fs"
	"net/http"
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

// The dashboard loads all its files from DINIS. Before, it loaded its fonts from Google: each
// browser that opened it sent its IP address to Google, and a system with no connection to the
// internet had other fonts.
//
// The Content-Security-Policy stops scripts in the HTML code. The dashboard must have none, or
// they stop with no error in the tests: a script element without src, an attribute such as
// onclick, and a javascript: URL. The test reads the text of the files, so it finds only what
// is written there in the usual form.
func TestDashboardLoadsOnlyItsOwnFiles(t *testing.T) {
	forbidden := map[string]*regexp.Regexp{
		"a URL of another site":            regexp.MustCompile(`(?i)https?://|(?:src|href|url)\s*[=(]\s*["']?//`),
		"a script element without src":     regexp.MustCompile(`(?i)<script(?:>|\s+(?:[^s>]|s[^r])[^>]*>)`),
		"an attribute with a script":       regexp.MustCompile(`(?i)<[a-z][^<>]*\son[a-z]+\s*=\s*["']`),
		"a javascript: URL":                regexp.MustCompile(`(?i)javascript:`),
		"code that makes a script of text": regexp.MustCompile(`\beval\(|new Function\(`),
	}
	checked := 0
	for name, content := range dashboardFiles(t) {
		switch filepath.Ext(name) {
		case ".html", ".css", ".js":
		default:
			continue
		}
		checked++
		for what, pattern := range forbidden {
			if found := pattern.FindString(content); found != "" {
				t.Errorf("%s has %s: %.120q", name, what, found)
			}
		}
	}
	if checked < 4 {
		t.Errorf("expected to check index.html, app.js, style.css and fonts/fonts.css, checked %d files", checked)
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
	for _, path := range []string{"/", "/app.js", "/style.css", "/not-there"} {
		policy := serve(srv, http.MethodGet, path, "").Header().Get("Content-Security-Policy")
		for _, part := range []string{"default-src 'none'", "script-src 'self'", "connect-src 'self'", "base-uri 'none'", "form-action 'none'", "frame-ancestors 'self'"} {
			if !strings.Contains("; "+policy+";", "; "+part+";") {
				t.Errorf("GET %s: expected a Content-Security-Policy with %q, got %q", path, part, policy)
			}
		}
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
