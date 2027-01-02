# InfluxDB and Grafana

This manual is about the probe results in InfluxDB, and how to read them and make alerts from them. Back to the [README](../README.md).

## InfluxDB data

DINIS writes each probe result as one point:

| Element | Name | Type | Description |
|---|---|---|---|
| Measurement | `icmp_probe` | — | — |
| Tag | `ip` | string | The IPv4 address of the host. |
| Tag | `subnet` | string | The CIDR of the host. |
| Tag | `alias` | string | The alias of the host. If the host has no alias, the description of the CIDR. |
| Field | `latency_ms` | float | The round-trip time. If the probe failed, the value is `0`. |
| Field | `success` | integer | `1`: DINIS received a reply. `0`: the probe failed. |
| Time | — | ns | The time when DINIS sent the probe, also for a probe without a reply. DINIS writes a failed probe when its timeout ends, so the point arrives up to `timeoutMs` after its time. |

InfluxDB does not accept all texts as a tag. Thus the `alias` tag has no backslashes at the end, and it has a space in place of each control character.

DINIS sends the points to InfluxDB in batches. DINIS sends a batch each 5 seconds or after 100 points. If InfluxDB is not available, DINIS keeps a maximum of 10 MB of points and sends them again later. If this buffer is full, DINIS drops the new points. If a write fails and its points no longer fit in the buffer, DINIS drops the oldest of them. During a write, new points can come to the buffer, so `dinis_influxdb_buffer_bytes` can be above 10 MB for a short time. If InfluxDB refuses points (a status of 400 to 499, but not 429), DINIS drops them and writes a line to its log. The metric `dinis_influxdb_lines_dropped_total` counts all dropped points.

A failed probe has `latency_ms = 0`. Because of this, use only the points with `success = 1` for latency charts. Example SQL query:

```sql
SELECT time, ip, latency_ms
FROM icmp_probe
WHERE success = 1 AND time > now() - INTERVAL '1 hour'
ORDER BY time
```

The packet loss of a host in a time bucket is `1 - avg(success)`.

## Retention and query range

Before DINIS writes the first point, it sets a retention period on the database. The period is `INFLUXDB3_RETENTION_DAYS` days. The default is 60 days.

- If the database does not exist, DINIS creates it with this retention period.
- If the database exists, DINIS changes its retention period to this value. This also applies to a database from an earlier version of DINIS. InfluxDB then deletes the data that is older than the retention period.
- If InfluxDB is not available, DINIS keeps the points in its buffer and tries again at the next batch. DINIS sends no point before the retention period is set.
- If InfluxDB refuses the retention period, DINIS writes a warning to the log. Then DINIS writes the points, and the database keeps its current retention period. For example, an old InfluxDB version cannot change the retention period of a database.
- If `INFLUXDB3_RETENTION_DAYS` is `0`, DINIS does not change the database. If InfluxDB creates the database at the first write, the data does not expire.

InfluxDB 3 Core can query a time range only if two settings are large enough. In the Docker Compose stack, the `influxdb3` service sets them from `INFLUXDB3_RETENTION_DAYS`:

| InfluxDB setting | Value in the Compose stack | InfluxDB default |
|---|---|---|
| `--gen1-lookback-duration` | The retention period | 1 month. At the start, InfluxDB loads the index of the data files only for this time. |
| `--query-file-limit` | 288 × the number of days (two files for each 10-minute block) | 432 files, approximately 72 hours |

Thus you can query all data in the retention period, also after a restart of InfluxDB. If you use InfluxDB without the Compose stack, set these two options yourself. With the InfluxDB defaults, the history windows of more than approximately 72 hours fail (for example, the 7-day window of the dashboard chart). The chart then shows that this window has too many files for InfluxDB.

**NOTE:** A query over many days reads many files. For example, a query over 60 days reads up to 17,280 files. Such a query is slow and uses much memory in the InfluxDB container. The 30-day and 60-day windows of the dashboard chart are such queries. For how DINIS reads them, refer to [History windows](api.md#history-windows).

## InfluxDB 3 Explorer

Use InfluxDB 3 Explorer to examine the tables and to run SQL queries without Grafana. Open `https://localhost:8888` in a browser on the server, or use an SSH tunnel. Refer to [Access from other systems](installation.md#access-from-other-systems).

In the Docker Compose stack, Explorer starts with a configured connection named `dinis`. It is not necessary to configure this connection manually. The connection uses these values from `.env`:

| Explorer value | Variable in `.env` | Default |
|---|---|---|
| Server name | — | `dinis` |
| Server URL | `INFLUXDB3_URL` | `http://influxdb3:8181` |
| Token | `INFLUXDB3_TOKEN` | empty |
| Database | `INFLUXDB3_BUCKET` | `dinis` |

Docker Compose gives these values to the Explorer container as the environment variables `DEFAULT_SERVER_NAME`, `DEFAULT_INFLUX_SERVER`, `DEFAULT_API_TOKEN`, and `DEFAULT_INFLUX_DATABASE`. After you change a value in `.env`, run `docker compose up -d` again. For the token, refer to [Change the InfluxDB token](security.md#change-the-influxdb-token).

Explorer keeps its settings and saved connections on the `influxdb-explorer-data` volume. After a restart, Explorer can read these settings only with the same session key. Set `INFLUXDB3_EXPLORER_SESSION_KEY` in `.env` one time, and do not change it. To make a key, use `openssl rand -hex 32`. If the variable is empty, Docker Compose uses a fixed default key.

**CAUTION:** Limit the access to port 8888. The Explorer operates in admin mode and has no login. The configured connection uses the InfluxDB admin token. Because of this, all persons who can connect to port 8888 have admin access to InfluxDB.

## Connect an external Grafana instance

The URL of InfluxDB depends on the location of Grafana. The table is for the ports of `.env.example`:

| Location of Grafana | URL |
|---|---|
| On another system | `http://<server-ip>:8181`. Open the port for it first. Refer to [Access from other systems](installation.md#access-from-other-systems). |
| On the server, not in a container, or in a container with the host network | `http://localhost:8181` |
| In a container of its own on the server | `http://influxdb3:8181`. Connect the container to the network of the stack first: `docker network connect dinis_default <grafana-container>`. The name of the network starts with the name of the directory of `docker-compose.yml`; `docker network ls` shows it. Do this again each time you make the Grafana container again, or add the network to the Compose file of Grafana as an external network. |

**Disconnect the container before you change `DINIS_SUBNET`, and before `docker compose down`.** Docker Compose cannot remove a network that has a container of another project. With a new `DINIS_SUBNET`, `docker compose up -d --force-recreate` then stops with an error, and the containers of DINIS stay stopped. Use this order:

1. `docker network disconnect dinis_default <grafana-container>`
2. Change `.env`, and run `docker compose up -d --force-recreate`.
3. `docker network connect dinis_default <grafana-container>`

If the error already occurred, do step 1, run `docker compose down` and then `docker compose up -d`, and then do step 3. Do not add `-v` to `down`: it deletes your data.

DINIS trusts the containers in the network of the stack as proxies (`DINIS_TRUSTED_PROXIES`), and they can connect to InfluxDB Explorer, which has no login. Connect only containers that you trust.

Use option A if possible.

### Option A: Native InfluxDB 3 with Flight SQL

1. In Grafana, go to **Connections** > **Data Sources** > **Add data source**.
2. Select **InfluxDB**.
3. Set these values:
   - **Query Language:** `SQL`
   - **URL:** the URL from the table above
   - **Database:** `dinis`, or the value of `INFLUXDB3_BUCKET`
   - **Token:** the value of `INFLUXDB3_TOKEN`
   - **Insecure Connection:** **ON**. This value is necessary for HTTP/2 without TLS.
4. Click **Save & test**.

### Option B: InfluxQL compatibility mode

1. In Grafana, select **InfluxDB**.
2. Set these values:
   - **Query Language:** `InfluxQL`
   - **URL:** the URL from the table above
   - **Database:** `dinis`, or the value of `INFLUXDB3_BUCKET`
   - **HTTP Method:** `POST`
3. If you set `INFLUXDB3_TOKEN`, go to **Custom HTTP Headers** and click **Add header**.
4. Set these values for the header:
   - **Header:** `Authorization`
   - **Value:** `Bearer <your_INFLUXDB3_TOKEN>`
5. Click **Save & test**.

## Alerts with Grafana

DINIS does not send alerts. With the InfluxDB export on, make alert rules in Grafana with the SQL data source (option A above). The queries below were run on InfluxDB 3 Core 3.12.4.

**Host down.** This query gives one row for each host whose last 3 probes all failed:

```sql
SELECT ip, max(subnet) AS subnet, count(*) AS failed_probes
FROM (
  SELECT ip, subnet, time, success,
         row_number() OVER (PARTITION BY ip ORDER BY time DESC) AS n
  FROM icmp_probe
  WHERE time >= now() - INTERVAL '15 minutes'
) AS recent
WHERE n <= 3
GROUP BY ip
HAVING count(*) = 3 AND max(success) = 0 AND max(time) >= now() - INTERVAL '5 minutes'
ORDER BY ip
```

Let the rule fire for each row (`failed_probes` is above 0). No row means that no host is down, so set the rule to be normal when there is no data.

- One lost probe does not make a row. For more or fewer probes in sequence, change the two numbers `3`.
- One reply removes the host from the result. The status in DINIS needs `recoveryThreshold` replies (default 2), so the two can differ for a short time.
- The 5 minutes must be longer than two of your longest probe intervals, and the 15 minutes must have room for more than 3 probes. Change them for long intervals and for `downProbeIntervalSec`.
- The export has the scheduled probes only. It does not have manual probes, or probes that failed because of the DINIS system.

**Host down, with the name of the host.** This is the same query with the column `alias`:

```sql
SELECT ip, max(subnet) AS subnet, max(alias) AS alias, count(*) AS failed_probes
FROM (
  SELECT ip, subnet, alias, time, success,
         row_number() OVER (PARTITION BY ip ORDER BY time DESC) AS n
  FROM icmp_probe
  WHERE time >= now() - INTERVAL '15 minutes'
) AS recent
WHERE n <= 3
GROUP BY ip
HAVING count(*) = 3 AND max(success) = 0 AND max(time) >= now() - INTERVAL '5 minutes'
ORDER BY ip
```

DINIS writes the alias of a host into its points. For a host with no alias, it writes the description of the CIDR. If a host has neither, its column is empty. If the database never got a point with an alias, InfluxDB refuses this query with `No field named alias`. Use the first query then.

**Removed and excluded hosts.** DINIS sends no more probes to them, so no new points come. The host leaves the result 5 minutes after its last probe. In Grafana, this looks the same as a recovery.

**DINIS is down.** Then no new points come. The first query still lists the hosts that were down until 5 minutes after their last probe. After that it gives no row, and it looks as if all hosts are up. The query with the name has the same conditions. The same happens if DINIS cannot write to InfluxDB. Thus add a second rule that fires when this query gives `0`:

```sql
SELECT count(*) AS probes
FROM icmp_probe
WHERE time >= now() - INTERVAL '5 minutes'
```

This query gives `0` only when the newest point is older than 5 minutes. Thus the second rule cannot fire earlier than 5 minutes after the last probe. Also let this rule fire on an error of the query, for example when InfluxDB is down.
