package influxdb

import (
	"strings"
	"testing"
)

// The error of CheckURL gives the cause that the operator must correct, and no part of the
// URL.
func TestCheckURLNamesTheCause(t *testing.T) {
	for raw, want := range map[string]string{
		"dbuser:dbpass@dbhost:8181":              "it does not start with http:// or https://",
		"http://dbuser:12#dbpass@dbhost:8181":    "it has a ? or a #",
		"http://dbuser:12?dbpass@dbhost:8181":    "it has a ? or a #",
		"http://dbuser:12/dbpass@dbhost:8181":    "it has an @ after a /",
		"http://dbuser:dbpass%@dbhost:8181":      "it has a character",
		"http://dbuser:dbpass x@dbhost:8181":     "it has a character",
		"http://dbuser:dbpass@dbhost:port":       "it has a character",
		"http://dbuser:dbpass@":                  "it has no host",
		"http://dbuser:dbpass@/dbhost":           "it has no host",
		"http://dbuser:dbpass@dbhost:0":          "the port is not in the range 1 to 65535",
		"http://dbuser:dbpass@dbhost:65536":      "the port is not in the range 1 to 65535",
		"http://dbuser:dbpass@dbhost:81811/path": "the port is not in the range 1 to 65535",
		"http://dbhost:99999999999999999999":     "the port is not in the range 1 to 65535",
		"http://http://dbhost:8181":              "it has http:// or https:// two times",
		"https://HTTP://dbhost:8181":             "it has http:// or https:// two times",
		"http://https://dbuser:dbpass@dbhost":    "it has http:// or https:// two times",
	} {
		err := CheckURL(raw)
		if err == nil {
			t.Errorf("%q must not be valid", raw)
			continue
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q: expected %q, got %q", raw, want, err)
		}
		for _, part := range []string{"dbuser", "dbpass", "dbhost", "81"} {
			if strings.Contains(err.Error(), part) {
				t.Errorf("%q: the error has %q of the URL: %q", raw, part, err)
			}
		}
	}
	for _, raw := range []string{"http://dbhost:1", "http://dbhost:65535", "http://dbhost:", "http://dbhost:08181", "http://[::1]",
		// A proxy can have the URL of its target in the path, and a host can have the name "http"
		"http://proxy.example/forward/http://dbhost:8181", "http://http:8181", "http://https.example"} {
		if err := CheckURL(raw); err != nil {
			t.Errorf("%q must be valid, got %q", raw, err)
		}
	}
}
