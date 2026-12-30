# Changelog

The changes of each version of DINIS. Read the part "Before you update" first: it has the changes that can need an action.

The version is in the log at the start, in the metric `dinis_build_info`, and in the output of `dinis -version`. A version with `-dev` at the end is a state of the branch `main` between two versions.

## 1.1.0

The first published version. Earlier states of DINIS had no release, and all of them show the version 1.0.0. This list has the changes after commit `7620c74` (2026-12-26).

### Before you update

Do the steps of [Update](README.md#update) in the README. Then your hosts, settings and probe results stay. These changes can need an action:

**Docker Compose**

- **Look for unknown InfluxDB tokens.** Before, each system that could connect to port 8181 could get an admin token of InfluxDB without authentication. The update closes this, but a token that another person already has still works. Refer to [Unknown admin tokens in InfluxDB](README.md#unknown-admin-tokens-in-influxdb).
- **Change your `.env`.** An update does not change this file, and the old values are less safe. Compare it with the new `.env.example`:
  - `INFLUXDB3_PORT=127.0.0.1:8181` and `NGINX_EXPLORER_PORT=127.0.0.1:8888`: only programs on the server can connect. For a Grafana on another system, refer to [Access from other systems](README.md#access-from-other-systems).
  - `DINIS_TRUSTED_PROXIES=172.30.0.0/24`: the old value `docker` trusts all private addresses.
- **`DINIS_DATA` must be in `/data`.** If it is not, DINIS does not start. DINIS now runs without root, and the new job `dinis-data` changes the owner of the data at the update.
- `DINIS_PORT` in `.env` has no effect now. The ports for the browser are `NGINX_HTTPS_PORT` and `NGINX_HTTP_PORT`.

**All installations**

- **DINIS does not start with a wrong value.** Before, it ignored the value or used the default. This applies to:
  - a number that is not a whole number in `DINIS_PORT`, `DINIS_MAX_METRIC_HOSTS` or `INFLUXDB3_RETENTION_DAYS` (for example `60d`)
  - a port that is not in the range 0 to 65535
  - an invalid address in the allowed client IPs or in the trusted proxies
  - a list of allowed hosts or allowed client IPs that has a value but no item (for example `,`)
- **DINIS removes IPv6 targets at the start.** It cannot probe them, and they always had the status `DOWN`. The log has a line for each one. A configuration file with an IPv6 target is not valid.
- **The dashboard does not read the API token from its URL** (`?token=`). Enter the token in the dialog. If you used such a URL, a log can have the token: set a new one.
- **DINIS refuses changes from pages of other sites.** Add the address of such a page to `DINIS_ALLOWED_ORIGINS`. Behind your own reverse proxy, refer to [Requests from other web pages](README.md#requests-from-other-web-pages).
- A build from the source code needs Go 1.27.5 or a later version.

**Programs that use the API**

- `400` for a wrong `page`, `limit` or `window` (for example `window=7d`: use `168h`), and for data after the JSON value of a request body. Before, DINIS used the default or ignored the data.
- `400` for an alias, a description or a name with more than 255 characters, and for notes or a reason with more than 2000 characters.
- `404` for the alias or the notes of a host that DINIS does not monitor.

### Security

- A client without a token cannot get an admin token of InfluxDB. (#47, #48)
- DINIS runs without root, without capabilities, and with a read-only file system in its container. (#50)
- DINIS refuses changes that a page of another site sends through the browser of an operator. (#16, #20, #22)
- An invalid or empty access filter does not let all clients in. (#16, #23)
- Nginx replaces the `X-Forwarded-For` header of the client, so a client cannot pass the filter for client IPs with it. (#16)
- The dashboard loads no file from other sites (before: fonts from Google), and it has a Content-Security-Policy. (#42)
- The API token and the query string of a page do not get into the access log of Nginx. (#39, #40)
- The Docker build gets only the Go code, and not `.env`, the data file or the TLS key. (#34)
- With the new `.env.example`, InfluxDB and Explorer are open only on the server. (#46)
- The README has the steps to change the InfluxDB token and to remove unknown tokens. (#46, #49)

### Corrections

- InfluxDB export: a tab, a line break or a backslash at the end of an alias stopped the export of the host, and an alias that is not UTF-8 stopped the export of all hosts. (#17)
- A change that DINIS cannot save has no effect. Before, the request got `500`, but DINIS used the change. (#26)
- Some requests with wrong values stopped with a panic: a very large `page`, and a CSV file with an error in the first column. (#15)
- A very large discovery interval started a sweep each minute. (#15)
- Requests for files that do not exist used more and more memory. (#43)
- Settings outside their range: the API and the log show the value that DINIS uses. (#28)
- `-host ::1` works, and the log shows the address on which DINIS listens. (#27)
- InfluxDB and DINIS read the same number of days from `INFLUXDB3_RETENTION_DAYS`. (#37)
- The health check of the container uses `DINIS_PORT` and `DINIS_HOST`, and it sends no request to a proxy. (#44, #45)
- Repeated save errors do not fill the log, and the answer for such an error does not have the path of the data file. (#29, #41)
