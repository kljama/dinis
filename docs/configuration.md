# Configuration

This manual gives the flags, the environment variables, the settings, and the files that configure DINIS. Back to the [README](../README.md).

## Command-line flags

| Flag | Environment variable | Default | Description |
|---|---|---|---|
| `-port` | `DINIS_PORT` | `8080` | The HTTP port for the API and the dashboard, 0 to 65535. With `0`, the system gives DINIS a free port, and the log shows it. For a different number, DINIS does not start. |
| `-host` | `DINIS_HOST` | `0.0.0.0` | The HTTP listen address. The default is all interfaces. With `0.0.0.0`, DINIS also accepts IPv6 connections if the system has IPv6. An IPv6 address can have brackets or not: `::1` and `[::1]` are the same. If DINIS cannot listen on this address and the port, it does not start. |
| `-data` | `DINIS_DATA` | `data/dinis.json` | The path of the JSON data file. If there is no file, DINIS makes the file and adds the default targets. |
| `-static` | `DINIS_STATIC` | `""` | A directory with dashboard files. DINIS uses these files and not the built-in files. It sends no `Content-Security-Policy` for them. |
| `-api-token` | `DINIS_API_TOKEN` | `""` | The API token. If it is empty, the API does not use authentication. |
| `-allowed-hosts` | `DINIS_ALLOWED_HOSTS` | `""` | A list of accepted `Host` header values, with commas between the items. This gives protection against DNS rebinding. DINIS always accepts `localhost`, `127.0.0.1`, and `::1`. The value `*` accepts all hosts. If the value has no item (for example, `,`), DINIS does not start. |
| `-allowed-client-ips` | `DINIS_ALLOWED_CLIENT_IPS` | `""` | A list of client IPs and CIDRs that can use the dashboard and the API, with commas between the items. DINIS always accepts loopback addresses. If an item is not an IP address or a CIDR, DINIS does not start. If the value has no item (for example, `,`), DINIS does not start. |
| `-trusted-proxies` | `DINIS_TRUSTED_PROXIES` | `""` | A list of proxy IPs and CIDRs, with commas between the items. DINIS trusts the `X-Forwarded-For`, `X-Real-IP`, and `X-Forwarded-Host` headers from these proxies. The presets `docker` and `private` are the same. They trust all private ranges and loopback ranges. If an item is not correct, DINIS does not start. If the value has no item (for example, `,`), DINIS trusts no proxy. Refer to [Reverse proxy](installation.md#reverse-proxy). |
| `-allowed-origins` | `DINIS_ALLOWED_ORIGINS` | `""` | A list of accepted origins of other web pages, with commas between the items, for example `https://dashboard.example.net`. A page of an accepted origin can read the API in the browser (CORS) and can change data. DINIS always accepts origins with the same host and port. DINIS also accepts `localhost`, `127.0.0.1`, and `[::1]` origins on all ports. The value `*` accepts all origins. If the value has no item (for example, `,`), the list accepts no origin. Refer to [Requests from other web pages](security.md#requests-from-other-web-pages). |
| `-max-metric-hosts` | `DINIS_MAX_METRIC_HOSTS` | `0` | The maximum number of hosts with a latency history (500–500000). `0` keeps the saved setting. The default of the saved setting is 10,000. A different value replaces the saved setting at each start. If the value is out of range, DINIS uses the nearest value in the range and writes a line to the log. DINIS ignores a negative value and writes a line to the log. |
| `-influxdb-url` | `INFLUXDB3_URL` | `""` | The URL of InfluxDB 3 Core, for example `http://localhost:8181`. If it is empty, the export is off. The rules for special characters follow this table. If the format of the URL is not correct, DINIS does not start, and the log gives the cause. The log does not show the user name and the password. |
| `-influxdb-bucket` | `INFLUXDB3_BUCKET` | `dinis` | The name of the InfluxDB database. |
| `-influxdb-token` | `INFLUXDB3_TOKEN` | `""` | The InfluxDB token. DINIS sends it as `Authorization: Bearer`. |
| `-influxdb-retention-days` | `INFLUXDB3_RETENTION_DAYS` | `7`, only for a new database | The retention period in days that DINIS sets on the InfluxDB database. Without a value, a database that is there keeps its period. `0` does not change the database. Refer to [Retention and query range](influxdb-grafana.md#retention-and-query-range). |
| `-version` | — | `false` | Shows the version, then DINIS stops. |

In the InfluxDB URL, write each special character of a user name or a password as a percent code. For example, use `%25` for `%`, `%23` for `#`, `%2F` for `/`, `%3F` for `?`, and `%3A` for `:`. In a path, write `@` as `%40`.

The value of a flag on the command line is first. DINIS then does not use the environment variable of that flag. An empty environment variable is the same as no variable.

In a container, set the port and the listen address with `DINIS_PORT` and `DINIS_HOST`, not with the flags. The health check of the Docker image reads these variables, and it cannot read the flags. If the port of `-port` is not the port of `DINIS_PORT`, Docker shows the container as `unhealthy`. The same is applicable to the port `0`.

For `DINIS_HOST`, use an address. Do not use a name that has an IPv4 and an IPv6 address. DINIS listens on only one of them, and the health check can connect to the other one. (The name `localhost` is permitted.)

`DINIS_PORT`, `DINIS_MAX_METRIC_HOSTS`, and `INFLUXDB3_RETENTION_DAYS` must be whole numbers. DINIS reads digits, with a sign before them or not. For DINIS, `60` is a whole number, and `60d`, `60.0`, and `0x3C` are not.

At the start, DINIS does a check of each of these three variables, unless the flag of the variable is on the command line. It does a check of `INFLUXDB3_RETENTION_DAYS` also if the InfluxDB export is off. It is possible that DINIS cannot read a value. A value can also be a whole number that is too large or too small for the computer (for example, `99999999999999999999`). In these two conditions, DINIS does not start, and the log gives the variable and the value.

DINIS also does not start if it cannot read the value of `-port`, `-max-metric-hosts`, or `-influxdb-retention-days` as a whole number. Examples are `-port 80a` and `-port 80.0`. DINIS does not start if such a number is too large or too small for the computer.

These three flags also read the whole number formats of the Go language. `0x1F90` is 8080, and `010` is the octal number 8. Thus, `08` is not a number for these flags. In a variable, `010` is 10.

## Environment variables for Docker Compose

In the Compose stack, DINIS always uses port 8080 in its container, and Nginx sends the requests to this port. The stack does not read `DINIS_PORT` from `.env`. Do not change the port in an override file, because Nginx does not use the new port. To change the port for the browser, set `NGINX_HTTPS_PORT`.

| Variable | Default | Description |
|---|---|---|
| `NGINX_HTTP_PORT` | `80` | The plain HTTP host port. It only sends a redirect to HTTPS on port 443. |
| `NGINX_HTTPS_PORT` | `443` | The HTTPS host port for the dashboard and the REST API, through Nginx. If you change it, the redirect from port 80 does not go to the correct port. |
| `NGINX_EXPLORER_PORT` | `8888` (`.env.example`: `127.0.0.1:8888`) | The HTTPS host port for InfluxDB 3 Explorer, through Nginx. It can have an address before the port. Refer to [Access from other systems](installation.md#access-from-other-systems). |
| `NGINX_CERT_DIR` | `./docker/nginx/certs` | The directory with `tls.crt` and `tls.key`. Refer to [HTTPS certificate](installation.md#https-certificate). |
| `TLS_SELF_SIGNED_CN` | `localhost` | The common name of the self-signed certificate. |
| `TLS_SELF_SIGNED_SAN` | `DNS:localhost,IP:127.0.0.1` | The names and IPs of the self-signed certificate. |
| `INFLUXDB3_PORT` | `8181` (`.env.example`: `127.0.0.1:8181`) | The host port for InfluxDB 3 Core (HTTP API and Flight SQL). Docker publishes this port directly. It can have an address before the port. Refer to [Access from other systems](installation.md#access-from-other-systems). |
| `DINIS_DATA` | `/data/dinis.json` | The path of the data file in the container, on the `dinis-data` volume. It must be in `/data`, because DINIS cannot write to other directories. If the path is not in `/data`, DINIS does not start. |
| `DINIS_API_TOKEN` | `""` | The API token. If it is empty, the API does not use authentication. |
| `DINIS_ALLOWED_HOSTS` | `""` | The accepted `Host` header values. |
| `DINIS_ALLOWED_CLIENT_IPS` | `""` | The client IPs and CIDRs that can use DINIS. |
| `DINIS_SUBNET` | `172.30.0.0/24` | The network of the containers. Refer to [Network of the containers](installation.md#network-of-the-containers). |
| `DINIS_TRUSTED_PROXIES` | `DINIS_SUBNET` | The trusted proxies. The default is the network of the Compose stack, where Nginx operates. If you set a value, it must also contain this network. |
| `DINIS_ALLOWED_ORIGINS` | `""` | The accepted origins of other web pages. |
| `DINIS_MAX_METRIC_HOSTS` | `""` | The maximum number of hosts with a latency history (500–500000). If it is empty, DINIS keeps the saved setting. If it is not a whole number, DINIS does not start. |
| `INFLUXDB3_URL` | `http://influxdb3:8181` | The InfluxDB endpoint. In Docker Compose, the export is on by default. The Explorer connection also uses this value. If the format of the URL is not correct, DINIS does not start. |
| `INFLUXDB3_BUCKET` | `dinis` | The name of the InfluxDB database. The Explorer connection also uses this value. |
| `INFLUXDB3_TOKEN` | `""` | The InfluxDB admin token. InfluxDB accepts only tokens that start with `apiv3_`. The Explorer connection also uses this value. **If the token is empty, InfluxDB operates without authentication.** For a subsequent change, more steps are necessary. Refer to [Change the InfluxDB token](security.md#change-the-influxdb-token). |
| `INFLUXDB3_NODE_ID` | `dinis-node` | The node identifier of InfluxDB 3. |
| `INFLUXDB3_RETENTION_DAYS` | `""` | The number of days that InfluxDB keeps the probe results. If it is empty, a new database gets 7 days, and a database that is there keeps its period. `.env.example` has `7`. All of these days stay available for queries. The `influxdb3` service also reads this value. Refer to the rules that follow this table. `0` does not change the database. Refer to [Retention and query range](influxdb-grafana.md#retention-and-query-range). |
| `INFLUXDB3_EXPLORER_SESSION_KEY` | `""` | The session key of InfluxDB 3 Explorer. Explorer keeps its saved settings only while this key does not change. If it is empty, Docker Compose uses a constant default key. |

With a value of `INFLUXDB3_RETENTION_DAYS` that is not a whole number, such as `60d`, InfluxDB and DINIS do not start. InfluxDB also does not start with a number of more than 15 digits. Zeros before the number do not count. The log of the `influxdb3` service gives the value.

## Settings

`GET /api/settings` returns the values that DINIS uses. `PUT` or `POST` changes the values. If a field is not in the request, DINIS keeps the value that it has.

If a value is out of range, DINIS uses the nearest value in the range. If `timeoutMs`, `failThreshold`, `concurrency`, or `maxMetricHosts` is zero or negative, DINIS uses the default value.

| Field | Default | Range | Description |
|---|---|---|---|
| `intervalSec` | `60` | 0.5–3600 | The default probe interval for each host. A CIDR can have a different interval. |
| `timeoutMs` | `1000` | 1–30000 | The probe timeout. For scheduled probes, the maximum is 90 % of the probe interval of the host. Refer to [Probe schedule](how-it-works.md#probe-schedule). |
| `failThreshold` | `2` | 1–100 | The number of probe failures in sequence before the status changes to `DOWN`. |
| `recoveryThreshold` | `2` | 1–100 | The number of replies in sequence before a `DOWN` host changes to `UP`. With `1`, the host is `UP` at the first reply. |
| `concurrency` | `1000` | 1–10000 | The number of probes at the same time. DINIS uses a new value immediately. In a data file from a previous version, the previous default `100` changes to `1000`. |
| `discoveryIntervalMin` | `240` | 0–525600 | The minutes between two automatic discovery sweeps. `0` stops the automatic sweeps. The maximum is 365 days. |
| `autoDiscovery` | `true` | — | If `true`, DINIS starts a sweep when DINIS starts and when you add a CIDR. |
| `maxMetricHosts` | `10000` | 500–500000 | The maximum number of hosts with a latency history. |
| `downProbeIntervalSec` | `0` | 0–86400 | The probe interval for hosts that are `DOWN` for longer than this time. `0` (default) sends probes to `DOWN` hosts at their usual interval. Refer to [Probe capacity during outages](how-it-works.md#probe-capacity-during-outages). |
| `confirmProbeSec` | `10` | 0–3600 | After a probe failure, the time until DINIS sends the next probe to the host. `0` sends the probe at the next time slot. Refer to [Probe schedule](how-it-works.md#probe-schedule). |

DINIS saves the settings in the data file. If you set `-max-metric-hosts` or `DINIS_MAX_METRIC_HOSTS`, this value replaces `maxMetricHosts` at each start. The range of `maxMetricHosts` is applicable to this value.

At the start, DINIS changes each saved setting that is out of range to a value in its range. A saved value can be out of range if you changed the data file. It can also be out of range if a previous version of DINIS saved such a value of `-max-metric-hosts`. DINIS writes the new values to the data file, and it writes each change to the log. Then the API and the data file show the values that DINIS uses.

## Configuration file

`GET /api/config` gives the configuration of DINIS as a JSON file. The file contains the CIDRs, the exclusion rules, and the settings. It does not contain the discovered hosts, and the aliases and notes. Use the file as a backup, or to copy the configuration to a different DINIS instance.

```json
{
  "version": 1,
  "schemaVersion": 2,
  "exportedAt": "2026-10-12T15:41:16Z",
  "settings": {"intervalSec": 60, "timeoutMs": 1000, "failThreshold": 2},
  "cidrs": [
    {"cidr": "192.168.1.0/24", "description": "LAN", "enabled": true, "includeNetAndBcast": false}
  ],
  "exclusions": [
    {"rule": "192.168.1.5", "reason": "Lab", "enabled": true}
  ]
}
```

`PUT /api/config` replaces the configuration with a file:

- The file replaces all CIDRs and all exclusion rules. DINIS deletes the CIDRs and the rules that are not in the file. The file must contain `cidrs` and `exclusions`. An empty list deletes all entries.
- A setting that is not in the file keeps its value. DINIS changes values that are out of range to the nearest permitted value. `/api/settings` does the same.
- `schemaVersion` tells the defaults that were applicable when a program wrote the file. Refer to [The field `schemaVersion`](#the-field-schemaversion).
- If a deleted CIDR is a single IP address, DINIS also deletes its static host.
- CIDRs and rules that stay keep the time when you made them.
- For each new enabled CIDR, DINIS starts a discovery sweep if `autoDiscovery` is `true`.
- A description or a reason that is too long is an error. Refer to [Text fields](api.md#text-fields).
- If the file has an error, DINIS returns `400` with the list of errors. DINIS does not change data.

### The field `schemaVersion`

A file without `schemaVersion` is from a DINIS version before 2. If such a file has `downProbeIntervalSec` set to `300` (the previous default), DINIS uses the default `0`, and the preview gives this in `notes`. Thus, you can import a file from a previous version after an upgrade without changes to it.

If you write a file manually and want to keep the back-off at 300 seconds, add `"schemaVersion": 2`.

### Preview

`POST /api/config/preview` shows the changes and the errors of a file. DINIS does not change data. The response gives these items:

- The CIDRs and rules that the file adds, deletes, and changes
- The changed settings
- The previous defaults that DINIS replaced (`notes`).

### Commands

For the Compose stack, change these commands. For the changes, refer to [Address for the examples](api.md#address-for-the-examples).

```bash
curl -o dinis-config.json http://localhost:8080/api/config
curl -X POST -H "Content-Type: application/json" --data-binary @dinis-config.json http://localhost:8080/api/config/preview
curl -X PUT -H "Content-Type: application/json" --data-binary @dinis-config.json http://localhost:8080/api/config
```

In the dashboard, open the **Settings** page. Then use **Export** or **Import** in the section **Configuration file**. The dashboard shows the changes first. Then you accept the import.

## Host aliases and notes as CSV

`GET /api/hosts/export` gives all monitored hosts as a CSV file. The columns are `ip`, `alias`, `notes`, `subnet`, `status`, `static`, and `last_reply`.

- The file starts with a UTF-8 byte order mark. Excel then shows special characters (for example, umlauts) correctly.
- To get semicolons and not commas, add `?delimiter=semicolon`. Excel with a comma as the decimal separator (for example, German) uses semicolons.
- In the dashboard, open **Explore**. Then click **Export CSV**. The dashboard selects the delimiter from the language settings of the browser.

`POST /api/hosts/import` sets the alias and the notes of monitored hosts from a CSV file. Send the file as the request body.

- The file must have an `ip` column, and an `alias` column, a `notes` column, or the two. DINIS ignores all other columns. Thus, you can edit an exported file and import it again.
- The delimiter can be a comma or a semicolon. DINIS finds the delimiter in the first line.
- If a column is not in the file, the value does not change. An empty cell deletes the value.
- If an IP address is in more than one row, the last row is applicable.
- DINIS ignores rows with an IP address that it does not monitor, and rows that it cannot read. The response shows these rows (a maximum of 100 for each type).
- The file must be a UTF-8 file. DINIS cannot read a row if its alias or its notes are not UTF-8, or if they are too long. Refer to [Text fields](api.md#text-fields).
- If the response shows `is not UTF-8` for rows with special characters (for example, umlauts), save the file as UTF-8. Then import it again.
- With `?dryRun=true`, DINIS only shows the result. It does not change data.
- The maximum file size is 16 MB.

In the dashboard, open **Explore**. Then click **Import CSV**. The dashboard shows the result of a dry run first. Then you accept the import.

For the Compose stack, change these commands. For the changes, refer to [Address for the examples](api.md#address-for-the-examples).

```bash
curl -o dinis-hosts.csv "http://localhost:8080/api/hosts/export?delimiter=semicolon"
curl -X POST -H "Content-Type: text/csv" --data-binary @dinis-hosts.csv "http://localhost:8080/api/hosts/import?dryRun=true"
curl -X POST -H "Content-Type: text/csv" --data-binary @dinis-hosts.csv "http://localhost:8080/api/hosts/import"
```

The response shows the number of rows, of changed hosts (`updated`), and of hosts without a change (`unchanged`). It also shows the ignored rows (`unknown`, `invalid`).
