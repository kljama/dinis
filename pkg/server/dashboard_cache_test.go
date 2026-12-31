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
// browser must ask for them each time, for each type of file.
func TestStaticDirectoryHasNoCacheTime(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()
	dir := t.TempDir()
	const page = `<script src="app.js"></script>`
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"index.html": page, "app.js": "run()", "main.mjs": "run()", "logo.jpg": "x", "help.html": "x", "sub/index.html": "x"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	srv := NewServer(coord, dir)
	if rec := serve(srv, http.MethodGet, "/", ""); rec.Body.String() != page || !strings.Contains(rec.Header().Get("Cache-Control"), "no-cache") {
		t.Errorf("GET /: expected the page of the operator with no-cache, got %q and %v", rec.Body.String(), rec.Header())
	}
	for _, path := range []string{"/app.js", "/app.js?v=1", "/main.mjs", "/logo.jpg", "/help.html", "/sub/"} {
		rec := serve(srv, http.MethodGet, path, "")
		if got := rec.Header().Get("Cache-Control"); rec.Code != http.StatusOK || got != "no-cache" || rec.Header().Get("ETag") == "" {
			t.Errorf("GET %s: expected 200, no-cache and an ETag, got %d, %q and %q", path, rec.Code, got, rec.Header().Get("ETag"))
		}
		if again := getWithETag(srv, path, rec.Header().Get("ETag")); again.Code != http.StatusNotModified {
			t.Errorf("GET %s with its ETag: expected 304, got %d", path, again.Code)
		}
	}
	if got := serve(srv, http.MethodGet, "/not-there.mjs", ""); got.Code != http.StatusNotFound || got.Header().Get("Cache-Control") != "" {
		t.Errorf("GET /not-there.mjs: expected 404 and no Cache-Control, got %d and %q", got.Code, got.Header().Get("Cache-Control"))
	}
}

// A page of a different version can ask for its files during an update. The browser must not keep
// the file of this version under the URL of the other one.
func TestURLOfADifferentVersionHasNoCacheTime(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	version := urlVersion(serve(srv, http.MethodGet, "/app.js", "").Header().Get("ETag"))
	for _, tc := range []struct {
		path      string
		cacheTime bool
	}{
		{"/app.js", true},
		{"/app.js?v=" + version, true},
		{"/app.js?v=0123456789abcdef", false},
		{"/style.css?v=" + version, false}, // the version of app.js
	} {
		rec := serve(srv, http.MethodGet, tc.path, "")
		if got := rec.Header().Get("Cache-Control"); rec.Code != http.StatusOK || strings.Contains(got, "max-age=86400") != tc.cacheTime || (got == "no-cache") == tc.cacheTime {
			t.Errorf("GET %s: expected 200 and a cache time: %v, got %d and %q", tc.path, tc.cacheTime, rec.Code, got)
		}
	}
	if rec := serve(srv, http.MethodGet, "/index.html", ""); rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "./" {
		t.Errorf("GET /index.html: expected a redirect to the page, got %d and %q", rec.Code, rec.Header().Get("Location"))
	}
}
