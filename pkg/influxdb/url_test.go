package influxdb

import (
	"net/url"
	"testing"
)

func TestValidURL(t *testing.T) {
	for _, raw := range []string{
		"http://influxdb3:8181", "https://influxdb3", "HTTP://influxdb3:8181/", "http://[::1]:8181",
		"http://user:password@influxdb3:8181", "http://user:p%23%2F%3F%40@influxdb3:8181",
		"http://user:p@ss@influxdb3:8181", // Go takes the last "@" before the path
		"http://proxy.example/influx", "http://proxy.example/a%40b",
	} {
		if !ValidURL(raw) {
			t.Errorf("%q must be valid", raw)
		}
	}
	for _, raw := range []string{
		"", "influxdb3", "influxdb3:8181", "//influxdb3:8181", "user:password@influxdb3:8181",
		"htp://influxdb3:8181", "http:influxdb3:8181", "http:/influxdb3:8181", "http://", "http:///path",
		"http://influxdb3:81 81", "http://influxdb3:8181?", "http://influxdb3:8181?a=b", "http://influxdb3:8181#",
		"http://user:12#3@influxdb3:8181", "http://user:12/3@influxdb3:8181", "http://user:12?3@influxdb3:8181",
		"http://user:a@b/c@influxdb3:8181", "http://proxy.example/a@b",
	} {
		if ValidURL(raw) {
			t.Errorf("%q must not be valid", raw)
		}
	}
}

// For each password, ValidURL refuses the URL, or Go finds the correct host. So a part of a
// password is never the host or the port of an error. The test uses all passwords with a
// maximum of 5 of the characters that have a function in a URL, and a digit and a letter.
func TestValidURLNeverTakesAPasswordAsTheHost(t *testing.T) {
	const host = "influxdb3:8181"
	valid, refused := 0, 0
	var try func(password string)
	try = func(password string) {
		for _, raw := range []string{"http://user:" + password + "@" + host, "http://" + password + "@" + host} {
			if !ValidURL(raw) {
				refused++
				continue
			}
			valid++
			if u, err := url.Parse(raw); err != nil || u.Host != host {
				t.Fatalf("ValidURL accepts %q, and its host is not %q", raw, host)
			}
		}
		if len(password) < 5 {
			for _, c := range `1a:/?#@%[]\` {
				try(password + string(c))
			}
		}
	}
	try("")
	if valid == 0 || refused == 0 {
		t.Fatalf("the test must have the two cases: %d valid, %d refused", valid, refused)
	}
}
