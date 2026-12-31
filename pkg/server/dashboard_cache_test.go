package server

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

var fileOfThePage = regexp.MustCompile(`<(?:script|link)\b[^>]*\s(?:src|href)="([^"]+)"`)

// A browser keeps app.js for one day. After an update of DINIS, it got the new page and used the
// old app.js with it. The page now has the files with a part of their hash in the URL.
func TestPageLoadsTheFilesOfItsVersion(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	page := serve(srv, http.MethodGet, "/", "")
	if page.Code != http.StatusOK || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") || !strings.Contains(page.Header().Get("Cache-Control"), "no-cache") {
		t.Fatalf("GET /: expected the page with no cache time, got %d and %v", page.Code, page.Header())
	}
	found := fileOfThePage.FindAllStringSubmatch(page.Body.String(), -1)
	if len(found) != 3 {
		t.Fatalf("expected app.js, style.css and fonts/fonts.css, got %q", found)
	}
	files := dashboardFiles(t)
	for _, f := range found {
		name, version, ok := strings.Cut(f[1], "?v=")
		if !ok || len(version) != 16 || !strings.Contains(serve(srv, http.MethodGet, "/"+name, "").Header().Get("ETag"), version) {
			t.Errorf("%s: expected ?v= and a part of the ETag of the file", f[1])
		}
		if rec := serve(srv, http.MethodGet, "/"+f[1], ""); rec.Code != http.StatusOK || rec.Body.String() != files[name] {
			t.Errorf("GET /%s: expected 200 and the file, got %d and %d bytes", f[1], rec.Code, rec.Body.Len())
		}
	}
	// Only these URLs are different from the file
	if got := regexp.MustCompile(`\?v=[0-9a-f]{16}"`).ReplaceAllString(page.Body.String(), `"`); got != files["index.html"] {
		t.Error("the page is different from index.html, not only in the URLs of its files")
	}
	if head := serve(srv, http.MethodHead, "/", ""); head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Errorf("HEAD /: expected 200 and no body, got %d and %d bytes", head.Code, head.Body.Len())
	}
}

func TestURLChangesWithTheFile(t *testing.T) {
	page := func(script string) string {
		t.Helper()
		files := fstest.MapFS{
			"index.html": {Data: []byte(`<p>"app.js"</p><script src="app.js"></script><script src="other/app.js"></script>`)},
			"app.js":     {Data: []byte(script)},
		}
		etags, err := builtInETags(files)
		if err != nil {
			t.Fatal(err)
		}
		content, err := builtInPage(files, etags)
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
	one, two := page("version 1"), page("version 2")
	if one == two || one != page("version 1") {
		t.Errorf("expected a URL that changes only with the file, got %q and %q", one, two)
	}
	if !strings.HasPrefix(one, `<p>"app.js"</p><script src="app.js?v=`) || !strings.HasSuffix(one, `<script src="other/app.js"></script>`) {
		t.Errorf("expected a change only in the URL of app.js, got %q", one)
	}
	if _, err := builtInPage(fstest.MapFS{}, nil); err == nil {
		t.Error("no index.html: expected an error")
	}
}

// DINIS does not change the page of the operator (-static), so its files have no such URL. The
// browser must ask for them each time.
func TestStaticDirectoryHasNoCacheTime(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()
	dir := t.TempDir()
	const page = `<script src="app.js"></script>`
	for name, content := range map[string]string{"index.html": page, "app.js": "run()"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	srv := NewServer(coord, dir)
	if rec := serve(srv, http.MethodGet, "/", ""); rec.Body.String() != page {
		t.Errorf("GET /: expected the page of the operator, got %q", rec.Body.String())
	}
	rec := serve(srv, http.MethodGet, "/app.js", "")
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" || rec.Header().Get("ETag") == "" {
		t.Errorf("GET /app.js: expected no-cache and an ETag, got %q and %q", got, rec.Header().Get("ETag"))
	}
	if again := getWithETag(srv, "/app.js", rec.Header().Get("ETag")); again.Code != http.StatusNotModified {
		t.Errorf("GET /app.js with its ETag: expected 304, got %d", again.Code)
	}
}
