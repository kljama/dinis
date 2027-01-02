package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// getWithETag sends a GET request with the header If-None-Match.
func getWithETag(srv *Server, path, etag string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("If-None-Match", etag)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

// DINIS kept the name of each file that a client asked for, also if there was no such file. A
// client needs no API token for this, so it could fill the memory.
func TestFilesThatDoNotExistUseNoMemory(t *testing.T) {
	builtIn, coord, cleanup := setupTestServer(t)
	defer cleanup()
	for _, tc := range []struct {
		name                 string
		srv                  *Server
		requests, nameLength int
	}{
		{"built-in", builtIn, 2000, 8000},
		{"-static", NewServer(coord, t.TempDir()), 40000, 200}, // a file system has a limit for the length of a name
	} {
		t.Run(tc.name, func(t *testing.T) {
			long := strings.Repeat("a", tc.nameLength)
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			for i := range tc.requests {
				if rec := serve(tc.srv, http.MethodGet, "/"+strconv.Itoa(i)+long+".js", ""); rec.Code != http.StatusNotFound {
					t.Fatalf("expected 404 for a file that does not exist, got %d", rec.Code)
				}
			}
			runtime.GC()
			runtime.ReadMemStats(&after)
			// The names alone are 16 MB and 8 MB
			if grown := int64(after.HeapAlloc) - int64(before.HeapAlloc); grown > 4<<20 {
				t.Errorf("the heap grew by %d bytes after %d requests for files that do not exist", grown, tc.requests)
			}
			runtime.KeepAlive(tc.srv)
		})
	}
}

// A 404 answer must not stay in a browser or in a proxy: the next version can have the file.
func TestFileThatDoesNotExistHasNoCacheHeaders(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	for _, etag := range []string{"", `W/"dinis--not-there.js"`, "*"} {
		rec := getWithETag(srv, "/not-there.js", etag)
		if rec.Code != http.StatusNotFound {
			t.Errorf("If-None-Match %q: expected 404, got %d", etag, rec.Code)
		}
		for _, header := range []string{"ETag", "Cache-Control"} {
			if got := rec.Header().Get(header); got != "" {
				t.Errorf("If-None-Match %q: expected no %s, got %q", etag, header, got)
			}
		}
	}
}

// With -static, DINIS made the ETag of a file only one time. After a change of the file, a
// browser with the old file got 304 (not modified), until the next start of DINIS.
func TestChangedStaticFileGetsNewETag(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()
	dir := t.TempDir()
	file := filepath.Join(dir, "app.js")
	modified := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	write := func(content string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(file, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, at, at); err != nil {
			t.Fatal(err)
		}
	}
	write("version 1", modified)
	srv := NewServer(coord, dir)

	etag := serve(srv, http.MethodGet, "/app.js", "").Header().Get("ETag")
	if rec := getWithETag(srv, "/app.js", etag); etag == "" || rec.Code != http.StatusNotModified {
		t.Fatalf("the file did not change: expected an ETag and 304, got %q and %d", etag, rec.Code)
	}
	for _, change := range []struct {
		what, content string
		at            time.Time
	}{
		{"a later time", "version 2", modified.Add(time.Millisecond)},
		{"an earlier time, for example a copy of an older file", "version 0", modified.Add(-time.Hour)},
		{"the same time and another size", "version 10", modified},
	} {
		write(change.content, change.at)
		rec := getWithETag(srv, "/app.js", etag)
		if rec.Code != http.StatusOK || rec.Body.String() != change.content {
			t.Errorf("%s: expected 200 and %q, got %d and %q", change.what, change.content, rec.Code, rec.Body.String())
		}
	}

	// A new file works without a new start, and a deleted one is gone
	if err := os.WriteFile(filepath.Join(dir, "new.css"), []byte("p {}"), 0644); err != nil {
		t.Fatal(err)
	}
	if rec := serve(srv, http.MethodGet, "/new.css", ""); rec.Code != http.StatusOK || rec.Header().Get("ETag") == "" {
		t.Errorf("a new file: expected 200 and an ETag, got %d and %q", rec.Code, rec.Header().Get("ETag"))
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if rec := getWithETag(srv, "/app.js", etag); rec.Code != http.StatusNotFound {
		t.Errorf("a deleted file: expected 404, got %d", rec.Code)
	}
}

// A path must not give a file outside the directory of -static, and no ETag that tells a client
// that there is one. HEAD has the same headers as GET.
func TestStaticFileOutsideTheDirectory(t *testing.T) {
	_, coord, cleanup := setupTestServer(t)
	defer cleanup()
	parent := t.TempDir()
	dir := filepath.Join(parent, "static")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for file, content := range map[string]string{
		filepath.Join(parent, "secret.js"): "outside",
		filepath.Join(dir, "app.js"):       "inside",
	} {
		if err := os.WriteFile(file, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	srv := NewServer(coord, dir)
	for _, path := range []string{"/../secret.js", "/..%2Fsecret.js", "/x%2F..%2F..%2Fsecret.js", "/%2e%2e/secret.js", "/..%5Csecret.js", "/secret.js%00.js"} {
		rec := serve(srv, http.MethodGet, path, "")
		if rec.Code == http.StatusOK || rec.Code == http.StatusNotModified || rec.Header().Get("ETag") != "" || strings.Contains(rec.Body.String(), "outside") {
			t.Errorf("GET %s: expected no file and no ETag, got %d, %q and %q", path, rec.Code, rec.Header().Get("ETag"), rec.Body.String())
		}
	}

	get := serve(srv, http.MethodGet, "/app.js", "")
	head := serve(srv, http.MethodHead, "/app.js", "")
	if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("ETag") == "" || head.Header().Get("ETag") != get.Header().Get("ETag") {
		t.Errorf("HEAD /app.js: expected 200, no body and the ETag %q, got %d, %d bytes and %q", get.Header().Get("ETag"), head.Code, head.Body.Len(), head.Header().Get("ETag"))
	}
}

// A script imports a module with a URL that has no version (./routes.js): DINIS cannot change
// it, as it changes the URLs of index.html. Thus a browser must ask for such a file each time,
// or after an update it uses a new app.js with the module from before.
func TestImportedModulesHaveNoCacheTime(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	files := dashboardFiles(t)
	imports := regexp.MustCompile(`(?m)^import [^;]*?from '\./([^']+)';`)
	modules := map[string]bool{}
	for name, content := range files {
		if strings.HasSuffix(name, ".js") {
			for _, m := range imports.FindAllStringSubmatch(content, -1) {
				modules[m[1]] = true
			}
		}
	}
	if !modules["routes.js"] || !modules["search.js"] {
		t.Fatalf("expected the imports of routes.js and search.js, found %v", modules)
	}
	for name := range modules {
		rec := serve(srv, http.MethodGet, "/"+name, "")
		etag := rec.Header().Get("ETag")
		if rec.Code != http.StatusOK || etag == "" || rec.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("GET /%s: expected 200, an ETag and no-cache, got %d, %q and %q", name, rec.Code, etag, rec.Header().Get("Cache-Control"))
		}
		if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/javascript") {
			t.Errorf("GET /%s: a browser runs a module only with the type of JavaScript, got %q", name, got)
		}
		if rec := getWithETag(srv, "/"+name, etag); rec.Code != http.StatusNotModified {
			t.Errorf("GET /%s with its ETag: expected 304, got %d", name, rec.Code)
		}
	}
}

// Each built-in file with one of the endings has its own ETag, and a request with it gets 304.
// A browser can keep it for one day: a module that app.js imports only with a version in its URL.
func TestBuiltInFilesHaveETags(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	seen := map[string]string{}
	for name := range dashboardFiles(t) {
		if !hasCacheTime("/" + name) {
			continue
		}
		rec := serve(srv, http.MethodGet, "/"+name, "")
		etag := rec.Header().Get("ETag")
		if rec.Code == http.StatusOK && etag != "" && strings.HasSuffix(name, ".js") && "/"+name != entryScript {
			rec = serve(srv, http.MethodGet, "/"+name+"?v="+urlVersion(etag), "")
		}
		if rec.Code != http.StatusOK || etag == "" || !strings.Contains(rec.Header().Get("Cache-Control"), "max-age=86400") {
			t.Errorf("GET /%s: expected 200, an ETag and a cache time, got %d, %q and %q", name, rec.Code, etag, rec.Header().Get("Cache-Control"))
		}
		if other, ok := seen[etag]; ok {
			t.Errorf("%s and %s have the same ETag %q", name, other, etag)
		}
		seen[etag] = name
		rec = getWithETag(srv, "/"+name, etag)
		if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 || rec.Header().Get("ETag") != etag || rec.Header().Get("Cache-Control") == "" {
			t.Errorf("GET /%s with its ETag: expected 304 with the same headers and no body, got %d, %v and %d bytes", name, rec.Code, rec.Header(), rec.Body.Len())
		}
	}
	if len(seen) < 10 {
		t.Errorf("expected to check the scripts, the styles and the fonts, checked %d files", len(seen))
	}
}
