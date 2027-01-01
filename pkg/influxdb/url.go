package influxdb

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// CheckURL returns an error if DINIS cannot use raw as the URL of InfluxDB. The error gives
// the cause, and it does not have a part of raw, because raw can have a password.
//
// A password with a "/", a "?" or a "#" that is not written with a percent code ends the
// host part of the URL too early: in http://user:12/3@influxdb3:8181, the host is "user"
// and the port is 12. The errors of net/http and the log would then have a part of the
// password as the host or the port. CheckURL refuses each URL with an "@" after the host
// part, and each URL with a "?" or a "#". So for a URL that it accepts, the host is the text
// after the user name and the password.
//
// The host part can be only a port: with http://:8181, DINIS connects to its own computer.
func CheckURL(raw string) error {
	scheme, rest, found := strings.Cut(raw, "://")
	if !found || (!strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https")) {
		return errors.New("it does not start with http:// or https://")
	}
	// A typing error: the host is then "http" or "https", and the real host is in the path
	if lower := strings.ToLower(rest); strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return errors.New("it has http:// or https:// two times at its start")
	}
	if strings.ContainsAny(rest, "?#") {
		return errors.New("it has a ? or a #. In a user name or a password, write %3F for ? and %23 for #")
	}
	if _, path, _ := strings.Cut(rest, "/"); strings.Contains(path, "@") {
		return errors.New("it has an @ after a /. In a user name or a password, write %2F for /. In a path, write %40 for @")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("it has a character that is not permitted at its place, or the port is not a number. In a user name or a password, write each special character as a percent code, for example %25 for %")
	}
	if u.Host == "" {
		return errors.New("it has no host")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return errors.New("the port is not in the range 1 to 65535")
		}
	}
	return nil
}

// URLForLog returns the URL of InfluxDB without its user name and its password.
func URLForLog(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || CheckURL(raw) != nil {
		return "a URL that is not valid"
	}
	u.User = nil
	return u.String()
}

// newRequest makes a request to InfluxDB: base is the URL of the configuration, and path has
// the path and the query of the API. The error is ErrInvalidURL.
func newRequest(ctx context.Context, method, base, path string, body []byte) (*http.Request, error) {
	if CheckURL(base) != nil {
		return nil, ErrInvalidURL
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(body))
	if err != nil {
		return nil, ErrInvalidURL
	}
	return req, nil
}

// withoutURL returns the cause of an error of http.Client. The text of a url.Error has the
// URL with its user name.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}
