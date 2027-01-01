package influxdb

import "testing"

func TestURLForLog(t *testing.T) {
	for raw, want := range map[string]string{
		"http://influxdb3:8181":                          "http://influxdb3:8181",
		"https://dbuser:dbpass@proxy.example/influx%2F1": "https://proxy.example/influx%2F1",
		"http://dbuser@influxdb3:8181":                   "http://influxdb3:8181",
		"dbuser:dbpass@influxdb3:8181":                   "a URL that is not valid",
		"http://dbuser:12/dbpass@influxdb3:8181":         "a URL that is not valid",
	} {
		if got := URLForLog(raw); got != want {
			t.Errorf("%q: expected %q, got %q", raw, want, got)
		}
	}
}
