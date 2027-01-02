# REST API

This manual is for programs and persons that use the HTTP interface of DINIS. Back to the [README](../README.md).

## Address for the examples

The examples are for the standalone binary without a token, at `http://localhost:8080`. The Compose stack uses HTTPS with a self-signed certificate, and it usually has a token.

For the Compose stack, change each `curl` command. Enter the commands on the server, in the directory of DINIS.

1. Replace `http://localhost:8080` with `https://localhost`.
2. Add `--cacert docker/nginx/certs/tls.crt`. curl then accepts the self-signed certificate.
3. Add `-H "Authorization: Bearer $DINIS_API_TOKEN"` to a command that does not have this header.

Do not give the header two times, because Nginx then rejects the request with `400`.

For example:

```bash
DINIS_API_TOKEN=$(docker compose exec -T dinis printenv DINIS_API_TOKEN)
curl --cacert docker/nginx/certs/tls.crt -H "Authorization: Bearer $DINIS_API_TOKEN" https://localhost/api/summary
```

If `NGINX_HTTPS_PORT` is not 443, add the port to the address. For a different certificate, `NGINX_CERT_DIR`, or a different computer, refer to [HTTPS certificate](installation.md#https-certificate).

## Authentication

If you set `DINIS_API_TOKEN`, each `/api/*` request and each `/metrics` request must send the token in a header. Use one of these headers:

- `Authorization: Bearer <token>`
- `X-API-Key: <token>`

DINIS does not accept a token in the query string (`?token=`), and the dashboard does not read a token from its URL. Do not put the token in a URL, because a proxy can write the URL to its access log.

These requests do not use authentication:

- The health checks (`/health` and `/api/health`)
- The static files of the dashboard.

To use the token in the dashboard, do these steps:

1. Open the **Settings** page.
2. Click **Set token**.
3. Enter the token.
4. Click **Save and connect**.

The browser keeps the token, also after you close it. To remove the token from the browser, click **Set token**. Then click **Clear token**.

Browsers cannot set headers for an `EventSource`. Because of this, the SSE stream uses a ticket. To open the stream, do these steps:

1. Send a request for a ticket. Send the token with this request.
2. Open the stream not more than 30 seconds after you receive the ticket.

You can use each ticket for one connection only.

```bash
TICKET=$(curl -s -X POST -H "Authorization: Bearer $DINIS_API_TOKEN" http://localhost:8080/api/stream/ticket | jq -r .ticket)
curl -N "http://localhost:8080/api/stream?ticket=$TICKET"
```

## Examples

Add a CIDR range. If `autoDiscovery` is `true`, DINIS also starts a discovery sweep of this range:
```bash
curl -X POST http://localhost:8080/api/cidrs \
  -H "Content-Type: application/json" \
  -d '{"cidr": "192.168.1.0/24", "description": "LAN"}'
```

Start a discovery sweep of all enabled CIDRs:
```bash
curl -X POST http://localhost:8080/api/discovery/run
```

- To do a sweep of only one range, send `{"cidr": "192.168.1.0/24"}` as the request body.
- If a sweep is in progress, DINIS puts your sweep in a queue and returns `202`.
- You can send a maximum of one request each 30 seconds. DINIS returns `429` for more requests.

Read the summary values:
```bash
curl http://localhost:8080/api/summary
```

Read the monitored hosts, one page at a time:
```bash
curl "http://localhost:8080/api/hosts?page=1&limit=50&status=up&sort=status"
```

Send a probe to a host one time, immediately:
```bash
curl -X POST http://localhost:8080/api/hosts/192.168.1.1/ping
```

- You can send a probe to each IPv4 address. If DINIS monitors the host, the result changes the data of the host, but not its statistics and history. Refer to [Probe schedule](how-it-works.md#probe-schedule).
- If an exclusion rule is applicable to the host, DINIS only returns the result. The status of the host does not change.
- You can send a maximum of one probe each second to each address. DINIS returns `429` for more probes.

Receive the real-time events (Server-Sent Events):
```bash
curl -N http://localhost:8080/api/stream
```

## API endpoints

| Method | Path | Description |
|---|---|---|
| `GET` | `/health`, `/api/health` | Health check. It does not use authentication. It returns `200` for the status `ok` or `degraded`, and `503` for `fail`. Refer to [Health check and metrics](#health-check-and-metrics). |
| `GET` | `/metrics` | Metrics in the Prometheus text format. If you set a token, the request must contain it. Refer to [Health check and metrics](#health-check-and-metrics). |
| `GET` | `/api/summary` | Values for all hosts: the number of hosts for each status, the average latency, the probe rate, the subnet capacity, and the longest history window. The probe rate gives the probes each second and the average time between two probes. Refer to [The longest window](#the-longest-window). |
| `GET` | `/api/fleet/history` | Returns the fleet history: the number of hosts with each status at different times (`?window=24h` or `7d`). Refer to [Fleet history](#fleet-history). |
| `GET` | `/api/stream` | Server-Sent Events stream. If you set a token, send it in a header, or add a ticket with `?ticket=`. Refer to [Event stream](#event-stream-sse). |
| `POST` | `/api/stream/ticket` | Gives a ticket for one stream connection. You can use the ticket for 30 seconds. The request must contain the API token header. |
| `GET` | `/api/cidrs` | Returns the configured CIDRs. |
| `POST` | `/api/cidrs` | Adds a CIDR, or replaces the CIDR with the same range. Fields: `cidr`, `description`, `enabled`, `includeNetAndBcast`, `intervalSec`. |
| `PUT` | `/api/cidrs` | Changes the fields of a CIDR. DINIS changes only the fields in the request. `cidr` must be the text that `GET /api/cidrs` returns, or DINIS returns `404`. |
| `DELETE` | `/api/cidrs` | Deletes a CIDR (`?cidr=...` or JSON body). DINIS stops the probes to the hosts from this CIDR. DINIS keeps the promoted hosts. If DINIS does not have the CIDR, DINIS returns `404`. |
| `GET` | `/api/discovery/status` | Returns the discovery data: if a sweep is in progress, the last sweep, the next sweep, and the counts. |
| `POST` | `/api/discovery/run` | Starts a discovery sweep. Refer to [Discovery requests](#discovery-requests). |
| `GET` | `/api/hosts` | Returns the hosts. Refer to [Query parameters for `/api/hosts`](#query-parameters-for-apihosts). |
| `GET` | `/api/hosts/{ip}` | Returns the information about one host, with the alias and the notes. |
| `GET` | `/api/hosts/{ip}/history` | Returns the latency and loss history (`?window=1h`). Refer to [History windows](#history-windows). |
| `GET` | `/api/hosts/export` | Returns all monitored hosts as a CSV file (`?delimiter=semicolon` for semicolons). Refer to [Host aliases and notes as CSV](configuration.md#host-aliases-and-notes-as-csv). |
| `POST` | `/api/hosts/import` | Sets the alias and the notes of monitored hosts from a CSV file (`?dryRun=true` only shows the result). Refer to [Host aliases and notes as CSV](configuration.md#host-aliases-and-notes-as-csv). |
| `POST` | `/api/hosts/{ip}/ping` | Sends a probe to one IPv4 address immediately. Maximum one probe each second for each address. |
| `POST` | `/api/hosts/{ip}/promote` | Makes the host a static target. DINIS monitors a static target also after you delete its range. |
| `PUT`, `POST` | `/api/hosts/{ip}/meta` | Sets the alias and the notes. The request replaces the two values. If a field is not in the request, its value becomes empty. If DINIS does not monitor the host, DINIS returns `404`. Refer to [Text fields](#text-fields). |
| `DELETE` | `/api/hosts/{ip}/enrollment` | Removes a discovered host or a promoted host from the monitored hosts. For a single-IP CIDR target, DINIS returns `409`. If DINIS does not have the host, DINIS returns `404`. Refer to [Remove a target](how-it-works.md#remove-a-target). |
| `GET` | `/api/subnets` | Returns the configured subnets with the number of their hosts. Refer to [Subnet list](#subnet-list). |
| `GET` | `/api/subnets/matrix` | Returns the subnet heatmap: the hosts in groups for each subnet, with the health of each block. DINIS divides ranges larger than /24 into /24 blocks. With `?cidr=`, it returns only the blocks of one subnet. Refer to [Subnet heatmap of one subnet](#subnet-heatmap-of-one-subnet). |
| `GET` | `/api/outliers` | Returns the hosts with packet loss, high latency, or high jitter (`?limit=50`, maximum 500). |
| `GET` | `/api/exclusions` | Returns the exclusion rules. |
| `POST` | `/api/exclusions` | Adds an exclusion rule, or replaces the rule with the same text. Fields: `rule` (IP or CIDR), `reason`, `enabled`. |
| `DELETE` | `/api/exclusions` | Deletes an exclusion rule (`?rule=...` or JSON body). If no rule has this text, DINIS returns `404`. |
| `GET`, `PUT`, `POST` | `/api/settings` | Reads or changes the runtime settings. Refer to [Settings](configuration.md#settings). |
| `GET` | `/api/config` | Returns the configuration file: the CIDRs, the exclusion rules, and the settings. Refer to [Configuration file](configuration.md#configuration-file). |
| `PUT`, `POST` | `/api/config` | Replaces the configuration with a configuration file. Refer to [Configuration file](configuration.md#configuration-file). |
| `POST` | `/api/config/preview` | Shows the changes and the errors of a configuration file. DINIS does not change data. |

### Discovery requests

For `POST /api/discovery/run`:

- You can send `{"cidr": ...}` as the body.
- If DINIS cannot read the body, DINIS returns `400` (refer to [Request bodies](#request-bodies)) and starts no sweep.
- If a sweep is in progress, DINIS puts the new sweep in a queue and returns `202`.
- The maximum is one request each 30 seconds.

### Subnet list

`GET /api/subnets` returns one entry for each configured CIDR. The response is a JSON object with `total`, `page`, `limit`, `totalPages`, and `subnets`.

```bash
curl "http://localhost:8080/api/subnets?down=true&sort=worst"
```

```json
{"limit":25,"page":1,"subnets":[{"name":"LAN","range":"192.168.1.0/24","up":40,"down":3,"pending":0,"excluded":1}],"total":1,"totalPages":1}
```

| Field of an entry | Content |
|---|---|
| `name` | The description of the CIDR. It can be empty. |
| `range` | The CIDR. |
| `up`, `down`, `pending`, `excluded` | The number of monitored hosts with this status. |

| Parameter | Values |
|---|---|
| `search` | The text to find in the name or in the range. Capital letters and small letters are equal. |
| `down` | `true` shows only the subnets with `DOWN` hosts. `false` (default) shows all subnets. |
| `minDown` | A whole number of 1 or more. DINIS returns only the subnets with this number of `DOWN` hosts or more. |
| `minDownPercent` | A whole number from 1 to 100. DINIS returns only the subnets with this percentage of `DOWN` hosts or more. |
| `sort` | `worst` (default), `down`, `name` or `range`. |
| `page` | The page number. The first page is 1. The default is 1. |
| `limit` | The number of subnets on each page. The default is 25. The maximum is 500. |

- `worst` puts the subnet with the highest percentage of `DOWN` hosts first. The percentage is `down / (up + down)`. If a subnet has no `UP` hosts and no `DOWN` hosts, its percentage is 0 %. If the percentages are equal, the subnet with more `DOWN` hosts comes first.
- `sort=down` puts the subnet with the most `DOWN` hosts first. If the numbers are equal, the subnet with the higher percentage comes first. If the percentages are also equal, DINIS sorts by the name.
- `minDownPercent` uses the same percentage as `worst`. If you send `minDown` and `minDownPercent`, DINIS returns only the subnets that have the two minimum values. `total` and `totalPages` give the result for all parameters.
- `name` sorts by the name. For a subnet without a name, DINIS uses the range.
- `range` sorts by the address. If two ranges have the same address, the larger range comes first.
- If `down`, `minDown`, `minDownPercent`, or `sort` has no value, DINIS uses the default. By default, `minDown` and `minDownPercent` remove no subnet. For each other value that is not in the table, DINIS returns `400`.
- The parameters `page` and `limit` accept the same values as in `/api/hosts`.
- DINIS counts a host in one subnet only: the subnet of the field `cidr` of the host. This is usually the smallest enabled CIDR that contains the host.
- A disabled CIDR is also in the list. A host that is not in a configured CIDR is not in a count. An example is a promoted host without its range.
- DINIS keeps the counts for a maximum of 1 second. After a status change, it counts again. A request can use the count of a different request only if that count started after the last change before the request.
- The limit for large requests is also applicable to this endpoint. Refer to [Limits for one client](#limits-for-one-client).

### Subnet heatmap of one subnet

Without the parameter `cidr`, `GET /api/subnets/matrix` returns a JSON array of the blocks of all subnets. With `cidr`, it returns one page of the blocks of one subnet.

```bash
curl "http://localhost:8080/api/subnets/matrix?cidr=10.9.0.0/16&sort=down"
```

The response is a JSON object with `total`, `page`, `limit`, `totalPages`, and `blocks`. `total` is the number of blocks. A block in `blocks` has the same fields as a block in the array.

| Parameter | Values |
|---|---|
| `cidr` | The text of `range` from `/api/subnets`. If the parameter has no value, DINIS returns the array and does not read `sort`, `page`, and `limit`. |
| `sort` | `range` (default) sorts the blocks by address. `down` puts the block with the most `DOWN` hosts first. |
| `page` | The page number. The first page is 1. The default is 1. |
| `limit` | The number of blocks on each page. The default is 16. The maximum is 64. A larger number gives 64. |

- A subnet of /24 or smaller is one block. DINIS divides a larger subnet into /24 blocks. The response has only the blocks with hosts.
- The blocks contain only the hosts that `/api/subnets` counts for this subnet. A block has a maximum of 256 hosts.
- With `sort=down`, blocks with the same number of `DOWN` hosts stay in the sequence of their addresses.
- If `cidr` is not the range of a configured subnet, DINIS returns `404`.
- DINIS returns `400` for a different value of `sort`. The incorrect values of `page` and `limit` are the same as in `/api/hosts`, and DINIS returns `400` for them.
- The limit for large requests is also applicable to a request with `cidr`. Refer to [Limits for one client](#limits-for-one-client).

### Query parameters for `/api/hosts`

- If you send no parameters, only parameters without a value, or only `lightweight`, the response is a JSON array of all hosts. The hosts are in no constant sequence.
- If you send one or more of the other parameters with a value, the response is a JSON object: `{"total", "page", "limit", "totalPages", "hosts"}`.

| Parameter | Values |
|---|---|
| `page` | The page number. The first page is 1. A page after the last page contains no hosts. If the parameter has no value, DINIS uses 1. DINIS returns `400` for a different value that is not a whole number of 1 or more. It also returns `400` for a number that is too large for the computer (for example, `99999999999999999999`). |
| `limit` | The number of hosts on each page. The default is 50, also if the parameter has no value. The maximum is 500. A larger number gives 500, if it is not too large for the computer. The values that are incorrect for `page` are also incorrect for `limit`, and DINIS returns `400`. The maximum and the incorrect values are the same for the `limit` of `/api/outliers` (default 50). |
| `status` | `all`, `up`, `down` (all `DOWN` hosts), `pending`, `excluded`. A different value gives no hosts. |
| `search` | The text to find in the IP, the alias, the CIDR, the notes, the exclusion reason, or the name of the subnet |
| `subnet` | A CIDR. DINIS returns only the hosts with this `cidr`. Use the text of `range` from `/api/subnets`. |
| `sort` | `ip-asc`, `ip-desc`, `status`, `latency-asc`, `latency-desc`, `loss`, `downsince-desc`, `downsince-asc`. The default is `ip-asc`. `downsince-desc` puts the newest outage first. Hosts without `downSince` come last. |
| `lightweight` | If `true`, DINIS prepares the response faster. DINIS adds the list of the last latency values only to the hosts on the page. |

### Fleet history

DINIS saves one fleet sample each 5 minutes. A sample has the number of hosts for each status at one time. The response has the samples of a maximum of the last 7 days. The InfluxDB export is not necessary.

The `window` parameter is `24h` or `7d`. Without the parameter, DINIS uses `24h`. For each other value, DINIS returns `400`. This is also applicable to an empty value and to two values. This parameter is not a Go duration: DINIS does not accept `168h`.

```bash
curl "http://localhost:8080/api/fleet/history?window=24h"
```

```json
{"window":"24h","intervalSec":300,"samples":[{"time":"2027-01-02T14:10:55Z","up":2,"down":1,"pending":0}]}
```

| Field | Content |
|---|---|
| `window` | The window of the request. |
| `intervalSec` | The usual time between two samples, in seconds (`300`). The time between two samples of a response can be shorter or longer. |
| `samples` | The samples, in the sequence of their time. |
| `time` | The time of the sample, in UTC. |
| `up`, `down`, `pending` | The number of hosts with the status `UP`, `DOWN`, or `PENDING`. |

- The numbers do not include excluded hosts.
- DINIS saves no sample while more than 1 % of the hosts have the status `PENDING`, for example after a start. Excluded hosts do not count for this limit.
- DINIS saves no sample if there is no host to probe.
- There are no samples for the times when DINIS did not operate.
- After a change of the server clock, refer to [Clock changes](how-it-works.md#clock-changes).
- For the file of the fleet history, refer to [Data storage](how-it-works.md#data-storage).

### Request bodies

- DINIS reads the body of a request only if the request uses it. For example, `DELETE /api/cidrs?cidr=...` does not read a body.
- A JSON body is one JSON value. Only white space can come after the value. If DINIS cannot read the body, DINIS returns `400` and does not change data.
- The maximum size of a body is 1 MB. For a CSV file and a configuration file, the maximum is 16 MB.
- If the body is longer, DINIS returns `413` and does not change data. If DINIS finds an error in the JSON before it is at the limit, DINIS returns `400`.
- For some requests, the body is optional. A request without a body, or with a body of only white space, is a request with no fields.

### Limits for one client

A client can send too many requests. These limits then keep the probes at their scheduled times, and the quantity of memory stays small.

| Requests | For one client | For all clients |
|---|---|---|
| `/api/hosts`, `/api/subnets`, `/api/subnets/matrix?cidr=`, `/api/hosts/export`, `/api/hosts/import`, `/api/config` and `/api/config/preview`, at the same time | 2 | 8 |
| Open event streams (`/api/stream`) | 64 | 256 |

#### Requests of the first row

More requests of the first row wait for a maximum of 10 seconds. After that, or if 64 requests of the client wait, DINIS returns `429`. If the limit for all clients is the cause, DINIS returns `503`. The dashboard shows a message that the page does not show new data, and it sends a request for the data again each 3 seconds.

#### History queries of InfluxDB

A [history window](#history-windows) of more than 2 hours with the InfluxDB export uses a query in InfluxDB. A query of many days uses much memory there.

- DINIS runs a maximum of 2 of these queries at the same time, for all clients.
- A subsequent query waits for a maximum of 10 seconds. After that, DINIS returns `503` with the header `Retry-After`. The chart of the dashboard shows the cause, and the dashboard tries again.
- A maximum of 32 queries run or wait. For one more, DINIS returns `503` immediately.
- For requests with the same host and window at the same time, DINIS does only one query.
- There is no limit for each client. One client can cause all 32 queries. Then DINIS returns `503` for each request that makes one more query necessary. If DINIS keeps a response for a request, the request gets that response. Refer to [Longer windows with the InfluxDB export](#longer-windows-with-the-influxdb-export).
- When the last client of a query closes its connection, DINIS stops the query. InfluxDB 3 Core then also stops its work for this query.

This limit is not sufficient in all conditions. The kernel can stop InfluxDB if one of these conditions occurs:

- Other programs, for example Grafana or InfluxDB 3 Explorer, send large queries.
- One query uses more memory than InfluxDB has.
- 2 queries at the same time use more memory than InfluxDB has.
- A second DINIS sends queries to the same InfluxDB.

Refer to [Retention and query range](influxdb-grafana.md#retention-and-query-range).

#### Other limits of a connection

- For more event streams, DINIS returns `429` (one client) or `503` (all clients) immediately.
- If a client does not read its response for 15 seconds, DINIS closes the connection. A slow client gets its full response if it reads approximately 20 KB each second or more.
- A client must send the body of a request in 15 seconds. After that, DINIS closes the connection.

#### Definition of a client

A client is an IPv4 address or an IPv6 /64 network. Behind a reverse proxy, DINIS must get the address of the user from the proxy. If it does not, all users of the proxy are one client. Refer to [Reverse proxy](installation.md#reverse-proxy).

**CAUTION:** Do not use the presets `docker` and `private` if other systems can connect to DINIS directly. Such a system can send a different address with each request. Only the limits for all clients are then applicable to it.

These limits do not replace a firewall, because many clients together can use all of the capacity.

### Text fields

The text fields have a maximum length:

| Fields | Maximum |
|---|---|
| The `alias` of a host, the `description` of a CIDR | 255 characters |
| The `notes` of a host, the `reason` of an exclusion rule | 2000 characters |

- If a text is too long, DINIS returns `400` and does not change data. For the size limit of the full request, refer to [Request bodies](#request-bodies).
- The alias and the description are one line of text. DINIS changes a tab, a line break, and each other control character to a space. DINIS removes the spaces at the start and at the end. Two or more spaces become one space.
- A text must be UTF-8. In a JSON request, DINIS replaces a byte that is not UTF-8 with the character U+FFFD.
- The CSV import and the configuration file have the same limits.
- Some previous DINIS versions had no limits. DINIS keeps a text from such a version that is longer than the maximum. To change such an entry, make the text shorter. DINIS returns `400` if a request sends the long text again.

### History windows

The `window` parameter is a Go duration, for example `30m`, `1h`, `24h`, `168h`, `720h` (30 days), or `1440h` (60 days). A Go duration has no unit for days. DINIS returns `400` for `7d`, and for each other value that is not a duration of more than 0. The default is `1h`.

For a window of 2 hours or less, DINIS returns 1-minute rollups from memory. The timestamp of each point is the start of its minute.

#### Longer windows with the InfluxDB export

For a longer window with the InfluxDB export, DINIS reads the history from InfluxDB:

- Each point contains 1 hour. For a window of more than 30 days, each point contains more hours, and thus the response has a maximum of 720 points. For example, a point of a 60-day window contains 2 hours.
- The maximum window is the retention period of the database. DINIS makes a longer window shorter.
- The response header `X-History-Window` gives the window that DINIS used, for example `168h0m0s`.
- For these windows and for [the longest window](#the-longest-window), DINIS reads the retention period from InfluxDB a maximum of one time each minute. If there is a database and you set no value, it also reads the period for a log line. It does this at the first write after a start. These rules are applicable to the maximum window:
  - If the database has no retention period, the maximum is 365 days.
  - If DINIS cannot read the period, or if there is no database, the maximum is the value of `INFLUXDB3_RETENTION_DAYS` (or `-influxdb-retention-days`). Without a value, or with a value of `0` or less, it is 365 days.
- The timestamp of each point is the start of its period. The periods start at full UTC hours.
- The first point and the last point have `"partial": true`. They contain only a part of their period.
- `p50LatencyMs`, `p95LatencyMs`, and `p99LatencyMs` are approximate percentiles of all probes with a reply in the point.
- `jitterMs` is the mean difference between two probes with a reply in sequence. The first probe with a reply in the window has no previous probe.
- DINIS keeps a response with the status `200` for a maximum of 60 seconds. While DINIS keeps it, a request with the same host and window gets the same response.
- DINIS keeps a maximum of 512 of these responses. Before it keeps one more, it removes all 512.
- A window of many days reads many files in InfluxDB. The first response can take some seconds.
- The queries in InfluxDB have a limit. If there are too many of them at the same time, DINIS returns `503`. Refer to [History queries of InfluxDB](#history-queries-of-influxdb).

#### Errors from InfluxDB

If InfluxDB does not send a response, or if it returns an error, DINIS returns `502` with a short text for the cause. For example: `No history: InfluxDB did not get a valid token from DINIS (status 401)`. The dashboard shows this text in the chart. The text does not have the address of InfluxDB or the text of its response.

For more information, refer to the log of DINIS. It gets a line for the first error, and then a maximum of one line each minute. That line has the number of the errors and the last one.

#### Longer windows without the InfluxDB export

For a longer window without the InfluxDB export, DINIS returns 1-hour rollups from memory and the hour in progress:

- The maximum window is 30 days.
- The timestamp of each point is the start of its hour.
- The point of the hour in progress has `"partial": true`. It contains the data until the last full minute.
- `p50LatencyMs`, `p95LatencyMs`, and `p99LatencyMs` are the percentiles of all samples in the point. For a 1-hour point, the error is approximately 2 % of the value.
- `jitterMs` is the mean difference between two probes with a reply in sequence. The first difference starts at the last probe before the point. If the point has no such pair, the value is `null`.
- After DINIS starts again, the history is empty. The first 1-hour point is available a short time after the end of the first full clock hour. This point contains only the data after the start of DINIS.

#### The longest window

The field `maxHistoryWindowSec` of `/api/summary` and of the event `summary_update` gives the longest history window of a host, in seconds. A client can read it before it shows a list of windows.

- Without the InfluxDB export, the value is `2592000` (30 days).
- With the InfluxDB export, the value is the maximum window of [Longer windows with the InfluxDB export](#longer-windows-with-the-influxdb-export).
- The summary does not wait for InfluxDB. It has the value from the last time that DINIS read the retention period.
- If that time is more than one minute before a request, DINIS reads the period again for the subsequent responses. Thus, the response to this request does not show a change of the retention period after that time.
- Before DINIS reads the period for the first time, the field is not in the response. A request for the summary causes DINIS to read the period.

#### Dashboard

The dashboard shows the last 25 probes of a host (**Live**) and the windows 1 hour, 24 hours, 7 days, and 30 days. With the InfluxDB export, it also shows 60 days. If the retention period is shorter than the window of the chart, the chart has data only for the retention period.

### Probe response

`/api/hosts/{ip}/ping` returns `{"IP", "Success", "Latency", "LatencyMs", "Error", "Timestamp", "Sent"}`. These keys start with a capital letter. The keys of all other endpoints start with a lowercase letter.

`Latency` is in nanoseconds. `Sent` has no value for a manual probe (`0001-01-01T00:00:00Z`). A probe without a reply also has the status `200`, with `"Success": false`.

## Health check and metrics

`/health` (also `/api/health`) shows if DINIS monitors the hosts correctly. It does not use authentication, and the client IP filter and the host filter are not applicable to it. The Docker health check of the DINIS container uses it.

| Status | HTTP status | Description |
|---|---|---|
| `ok` | `200` | DINIS sends probes to all hosts at their scheduled times. |
| `degraded` | `200` | DINIS sends probes, but there is a problem. Refer to the conditions that follow this table. |
| `fail` | `503` | DINIS does not monitor the hosts. The probe engine does not operate, or the probes of hosts that reply are more than 2 minutes after their scheduled times. Then the probe capacity is too low or the engine is blocked. |

The status is `degraded` if one of these conditions occurs:

- The probes of hosts with a failure at the last probe are more than 5 minutes after their scheduled times (for example, during a large outage).
- The probes have failures because of the DINIS system, and no scheduled probe had a result for 5 minutes.
- The InfluxDB export has data in its buffer or write failures, and no write was completed without a failure for 2 minutes.

The response shows the status of each part:

```json
{
  "status": "ok",
  "probing": {"status": "ok", "scheduledHosts": 1250, "scheduleLagSec": 0, "lastProbe": "2026-10-12T15:41:16Z"},
  "influxdb": {"status": "ok", "bufferedBytes": 0, "lastWrite": "2026-10-12T15:41:20Z"}
}
```

The `influxdb` part is only in the response if the InfluxDB export is on.

`/metrics` gives the values of DINIS in the Prometheus text format. If you set `DINIS_API_TOKEN`, the request must contain the token. This is an example of a Prometheus scrape configuration:

```yaml
scrape_configs:
  - job_name: dinis
    authorization:
      credentials: <DINIS_API_TOKEN>
    static_configs:
      - targets: ["dinis.example.com:8080"]
```

| Metric | Description |
|---|---|
| `dinis_health_status` | The result of the health check: `0` for `ok`, `1` for `degraded`, `2` for `fail`. |
| `dinis_hosts{status}` | The monitored hosts for each status (`up`, `down`, `pending`, `excluded`). |
| `dinis_probe_rate_per_second` | The planned probes each second. |
| `dinis_probes_total`, `dinis_probe_failures_total` | The scheduled probes and the probes without a reply after the start. |
| `dinis_probe_local_errors_total` | The probes that had a failure because of the DINIS system (for example, no free buffer space). DINIS does not count them as packet loss. |
| `dinis_probe_late_replies_total` | The echo replies that DINIS received after their probe was completed, and duplicate replies. |
| `dinis_icmp_socket_info{mode}` | The method that DINIS uses to send probes: `ping_socket`, `raw_socket`, or `ping_command`. |
| `dinis_icmp_rx_dropped_total` | The packets that Linux discarded because the receive buffer of the ICMP socket was full. |
| `dinis_probe_workers`, `dinis_probe_workers_busy` | The probe workers, and the probes that are in progress. |
| `dinis_probe_schedule_lag_seconds{queue}` | The longest time that a probe waits for a worker after its scheduled time. `healthy`: hosts that reply. `suspect`: hosts with a failure at the last probe. |
| `dinis_last_probe_timestamp_seconds` | The end of the last scheduled probe (Unix time). |
| `dinis_history_hosts`, `dinis_history_hosts_max` | The hosts with a latency history in memory, and the limit (`maxMetricHosts`). |
| `dinis_history_samples_dropped_total` | The probe results without a history, because DINIS was at the limit. |
| `dinis_discovery_running`, `dinis_discovery_last_run_timestamp_seconds` | `1` while a discovery sweep is in progress, and the end of the last sweep. |
| `dinis_sse_clients` | The open dashboard event streams. |
| `dinis_influxdb_buffer_bytes` | The probe data that InfluxDB does not have at this time. |
| `dinis_influxdb_write_errors_total` | The InfluxDB writes and database setups that had a failure after all retries. |
| `dinis_influxdb_lines_dropped_total` | The probe results that DINIS did not write to InfluxDB (buffer full, or rejected by InfluxDB). |
| `dinis_influxdb_database_ready` | `1` after the setup of the database, or if there is no setup (a retention value of `0` or less). It does not show the retention period of the database. |
| `dinis_influxdb_last_write_timestamp_seconds` | The last InfluxDB write without a failure (Unix time). |
| `dinis_build_info{version}`, `dinis_start_time_seconds` | The version and the start time of DINIS. |
| `go_goroutines`, `go_memstats_heap_alloc_bytes`, `go_memstats_sys_bytes` | The Go runtime values. |

The `dinis_influxdb_*` metrics are only available if the InfluxDB export is on.

## Event stream (SSE)

`/api/stream` sends these events:

| Event | Description |
|---|---|
| `summary_update` | Each second. The content is the same as `/api/summary`. |
| `host_state_change` | The status of a host changed, for example from `UP` to `DOWN`. |
| `discovery_started`, `discovery_completed` | A discovery sweep started or stopped. |
| `desync` | The client did not receive some events. The client must load all data again. |

DINIS also sends a keepalive comment each 15 seconds.
