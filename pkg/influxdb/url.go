package influxdb

import (
	"net/url"
	"strings"
)

// ValidURL tells if DINIS can use raw as the URL of InfluxDB: it has the scheme http or
// https and a host, and it has no query and no fragment (DINIS adds its path at the end).
//
// ValidURL also refuses an "@" after the host. It shows a password with a "/" that is not
// written as %2F: in http://user:12/3@influxdb3:8181, the host is "user" and the port is
// 12. The errors of net/http and the log would then have a part of the password as the
// host or the port. With a "?" or a "#" in the password, the same occurs. A path with an
// "@" must have %40.
func ValidURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" &&
		!strings.ContainsAny(raw, "?#") && !strings.Contains(u.EscapedPath(), "@")
}
