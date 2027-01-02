# InfluxDB and Grafana

This manual tells about the probe results in InfluxDB, and how to read them and make alerts from them. Back to the [README](../README.md).

## InfluxDB data

DINIS writes each probe result as one point:

| Element | Name | Type | Description |
|---|---|---|---|
| Measurement | `icmp_probe` | — | — |
| Tag | `ip` | string | The IPv4 address of the host. |
| Tag | `subnet` | string | The CIDR of the host. |
| Tag | `alias` | string | The alias of the host. If the host has no alias, the description of the CIDR. |
| Field | `latency_ms` | float | The round-trip time. If the probe had a failure, the value is `0`. |
| Field | `success` | integer | `1`: DINIS received a reply. `0`: the probe had a failure. |
| Time | — | ns | The time when DINIS sent the probe, also for a probe without a reply. DINIS writes the point of a probe failure when its timeout is completed. Thus, InfluxDB receives the point a maximum of `timeoutMs` after its time. |

InfluxDB does not accept all texts as a tag. Thus, the `alias` tag has no backslashes at the end, and it has a space as a replacement for each control character.

### Batches and the buffer

DINIS sends the points to InfluxDB in batches. DINIS sends a batch each 5 seconds or after 100 points. If InfluxDB is not available, DINIS keeps a maximum of 10 MB of points and sends them again subsequently.

If this buffer is full, DINIS discards the new points. If the buffer has no space for all points of a write with a failure, DINIS keeps the newest of these points. It discards the others. During a write, new points can go into the buffer. Thus, `dinis_influxdb_buffer_bytes` can be more than 10 MB for a short time.

If InfluxDB rejects points (a status of 400 to 499, but not 429), DINIS discards them and writes a line to its log. The metric `dinis_influxdb_lines_dropped_total` counts all discarded points.

### Latency and packet loss

A probe with a failure has `latency_ms = 0`. Because of this, use only the points with `success = 1` for latency charts. Example SQL query:

```sql
SELECT time, ip, latency_ms
FROM icmp_probe
WHERE success = 1 AND time > now() - INTERVAL '1 hour'
ORDER BY time
```

The packet loss of a host in a time bucket is `1 - avg(success)`.

## Retention and query range

Before DINIS writes the first point, it does the setup of the database. The retention period is `INFLUXDB3_RETENTION_DAYS` days (or `-influxdb-retention-days`). With a value of `0` or less, there is no setup.

- If there is no database, DINIS makes it with this retention period. Without a value, the period is 7 days.
- If there is a database and you set a value of more than `0`, DINIS changes its retention period to this value. InfluxDB then deletes the data that is not in the retention period.
- If there is a database and you set no value, DINIS does not change its retention period. An empty variable is not a value. The log has a line about this. If the database has no retention period and DINIS can read this, the line tells you that InfluxDB keeps all data. It also tells you how to set a period.
- If InfluxDB is not available, DINIS keeps the points in its buffer and tries again at the next batch. If there is a setup, DINIS sends no point before it completes the setup.
- If InfluxDB rejects the retention period, DINIS writes a warning to the log. Then DINIS writes the points, and the database keeps its retention period. For example, some previous InfluxDB versions cannot change the retention period of a database.
- If the value is `0` or less, DINIS does not change the database. If InfluxDB makes the database at the first write, InfluxDB does not delete the data.
- After DINIS completes the setup, it does not do it again before its next start. If you delete the database while DINIS operates, InfluxDB makes it again at the next write, without a retention period. With a value of more than `0`, DINIS sets the period at its next start. Without such a value, the database continues to have no period.

In the Compose stack, change the value in `.env`. Then enter `docker compose up -d`. The command `docker compose restart` does not read `.env` again.

### Settings of InfluxDB

InfluxDB 3 Core can do a query of a time range only if two settings are sufficiently large. In the Docker Compose stack, the `influxdb3` service sets them from `INFLUXDB3_RETENTION_DAYS`:

| InfluxDB setting | Value in the Compose stack | InfluxDB default |
|---|---|---|
| `--gen1-lookback-duration` | The value in days, or 60 days without a value | 1 month. At the start, InfluxDB loads the index of the data files only for this time. |
| `--query-file-limit` | 288 × these days (two files for each 10-minute block) | 432 files, approximately 72 hours |

Thus, you can get all data in the retention period with queries, also after InfluxDB starts again. If you use InfluxDB without the Compose stack, set these two flags manually.

Without a value, the limits are for 60 days, because previous versions set this period on a database. If you give a database a period of more than 60 days with a different tool, also set `INFLUXDB3_RETENTION_DAYS`. If you do not, it is possible that queries cannot read the data from before the last 60 days.

With the InfluxDB defaults, the history windows of more than approximately 72 hours have a failure (for example, the 7-day window of the dashboard chart). The chart then shows that this window has too many files for InfluxDB.

### Memory of history queries

A query of many days reads many files, and it uses much memory in the InfluxDB container. If the memory is not sufficient, the kernel stops InfluxDB, and writes stop too. The table shows measurements with 10,000 hosts and one probe each 60 seconds. [ADR 0003](adr/0003-retention-7-days.md) has the conditions and the limits of these measurements.

| Window | Memory of one query | Queries at the same time with 4 GB | With 8 GB |
|---|---|---|---|
| 24 hours | 0.25 to 0.45 GB | 20 | not measured |
| 3 days | 0.5 to 0.7 GB | 10 (20 stopped InfluxDB) | not measured |
| 7 days | 1.0 to 1.3 GB | 4 (5 usually stopped InfluxDB) | 10 (20 stopped InfluxDB) |
| 30 days | more than 4 GB | none (most queries stopped InfluxDB, also with only one query) | 2 (5 stopped InfluxDB) |
| 60 days | more than 4 GB | none (most queries stopped InfluxDB, also with only one query) | none: the time of one query is more than the 30 seconds that DINIS waits |

DINIS did not operate during the measurements: a test program wrote the data and sent the queries. While this program wrote 167 points each second, InfluxDB with 4 GB did 2 queries of 7 days at the same time, but 5 queries stopped it. The values for 50,000 hosts and for an interval of 10 seconds are not known.

For the method that DINIS uses to read history windows, refer to [History windows](api.md#history-windows).

DINIS runs a maximum of 2 history queries in InfluxDB at the same time, because a query of many days uses much memory there. Refer to [History queries of InfluxDB](api.md#history-queries-of-influxdb) for the limits of this protection.

## InfluxDB 3 Explorer

**CAUTION:** Set a limit on the access to port 8888. The Explorer operates in admin mode and has no login. The configured connection uses the InfluxDB admin token. Because of this, all persons who can connect to port 8888 have admin access to InfluxDB.

Use InfluxDB 3 Explorer to examine the tables and to run SQL queries without Grafana. Open `https://localhost:8888` in a browser on the server, or use an SSH tunnel. Refer to [Access from other systems](installation.md#access-from-other-systems).

In the Docker Compose stack, Explorer starts with a configured connection with the name `dinis`. It is not necessary to configure this connection manually. The connection uses these values from `.env`:

| Explorer value | Variable in `.env` | Default |
|---|---|---|
| Server name | — | `dinis` |
| Server URL | `INFLUXDB3_URL` | `http://influxdb3:8181` |
| Token | `INFLUXDB3_TOKEN` | empty |
| Database | `INFLUXDB3_BUCKET` | `dinis` |

Docker Compose gives these values to the Explorer container as environment variables. Their names are `DEFAULT_SERVER_NAME`, `DEFAULT_INFLUX_SERVER`, `DEFAULT_API_TOKEN`, and `DEFAULT_INFLUX_DATABASE`. After you change a value in `.env`, enter `docker compose up -d` again. For the token, refer to [Change the InfluxDB token](security.md#change-the-influxdb-token).

Explorer keeps its settings and saved connections on the `influxdb-explorer-data` volume. After Explorer starts again, it can read these settings only with the same session key. Set `INFLUXDB3_EXPLORER_SESSION_KEY` in `.env` one time. Do not change it after that. To make a key, use `openssl rand -hex 32`. If the variable is empty, Docker Compose uses a constant default key.

## Connect an external Grafana instance

The URL of InfluxDB is different for each location of Grafana. The table is for the ports of `.env.example`:

| Location of Grafana | URL |
|---|---|
| On a different system | `http://<server-ip>:8181`. Open the port for it first. Refer to [Access from other systems](installation.md#access-from-other-systems). |
| On the server, not in a container, or in a container with the host network | `http://localhost:8181` |
| In a different container on the server | `http://influxdb3:8181`. Connect the container to the network of the stack first. Refer to [Grafana in a container](#grafana-in-a-container). |

### Grafana in a container

**CAUTION:** Connect only containers that you trust. DINIS trusts the containers in the network of the stack as proxies (`DINIS_TRUSTED_PROXIES`). These containers can also connect to InfluxDB Explorer, which has no login.

Connect the container to the network of the stack with `docker network connect dinis_default <grafana-container>`. The name of the network starts with the name of the directory of `docker-compose.yml`. The command `docker network ls` shows it. Do this again each time you make the Grafana container again. As an alternative, add the network to the Compose file of Grafana as an external network.

**CAUTION:** Disconnect the container before you change `DINIS_SUBNET`, and before `docker compose down`. Docker Compose cannot remove a network that has a container of a different project. With a new `DINIS_SUBNET`, `docker compose up -d --force-recreate` then stops with an error, and the containers of DINIS stay stopped.

Use this sequence:

1. `docker network disconnect dinis_default <grafana-container>`
2. Change `.env`. Then enter `docker compose up -d --force-recreate`.
3. `docker network connect dinis_default <grafana-container>`

If the error occurred before you disconnected the container, do the steps that follow.

**CAUTION:** Do not add `-v` to `down`, because it deletes your data.

1. Do step 1 of the previous sequence.
2. Enter `docker compose down`.
3. Enter `docker compose up -d`.
4. Do step 3 of the previous sequence.

Use alternative A if it is possible.

### Alternative A: Native InfluxDB 3 with Flight SQL

1. In Grafana, go to **Connections** > **Data Sources** > **Add data source**.
2. Select **InfluxDB**.
3. Set these values:
   - **Query Language:** `SQL`
   - **URL:** the URL from the previous table
   - **Database:** `dinis`, or the value of `INFLUXDB3_BUCKET`
   - **Token:** the value of `INFLUXDB3_TOKEN`
   - **Insecure Connection:** **ON** (this value is necessary for HTTP/2 without TLS).
4. Click **Save & test**.

### Alternative B: InfluxQL compatibility mode

1. In Grafana, select **InfluxDB**.
2. Set these values:
   - **Query Language:** `InfluxQL`
   - **URL:** the URL from the previous table
   - **Database:** `dinis`, or the value of `INFLUXDB3_BUCKET`
   - **HTTP Method:** `POST`
3. If you set `INFLUXDB3_TOKEN`, go to **Custom HTTP Headers**. Then click **Add header**.
4. Set these values for the header:
   - **Header:** `Authorization`
   - **Value:** `Bearer <your_INFLUXDB3_TOKEN>`
5. Click **Save & test**.

## Alerts with Grafana

DINIS does not send alerts. Set the InfluxDB export to on. Then make alert rules in Grafana with the SQL data source (alternative A). We did a test of the queries in this section on InfluxDB 3 Core 3.12.4.

### Host down

This query gives one row for each host if its last 3 probes all had a failure:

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

Let the rule fire for each row (`failed_probes` is more than 0). If there is no row, no host is down. Thus, set the rule to the "Normal" status when there is no data.

- One probe without a reply does not make a row. For a larger or smaller number of probes in sequence, change the two numbers `3`.
- One reply removes the host from the result. The status in DINIS changes only after `recoveryThreshold` replies (default 2). Thus, the two can be different for a short time.
- The 5 minutes must be longer than two of your longest probe intervals. The 15 minutes must have space for more than 3 probes. Change them for long intervals and for `downProbeIntervalSec`.
- The export has the scheduled probes only. It does not have manual probes, or probes that had a failure because of the DINIS system.

### Host down, with the name of the host

This is the same query with the column `alias`:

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

DINIS writes the alias of a host into its points. For a host with no alias, it writes the description of the CIDR. If a host has no alias and no description, its column is empty. If no point with an alias went into the database, InfluxDB rejects this query with `No field named alias`. Use the first query then.

### Removed and excluded hosts

DINIS sends no more probes to removed and excluded hosts, thus no new points come. The result does not show the host 5 minutes after its last probe. In Grafana, you cannot see a difference between this and a recovery.

### DINIS is down

If DINIS is down, no new points come. The first query continues to show the hosts that were down until 5 minutes after their last probe. After that, it gives no row. This is also the result when all hosts are up. The query with the name has the same conditions.

The same occurs if DINIS cannot write to InfluxDB. Thus, add a second rule that fires when this query gives `0`:

```sql
SELECT count(*) AS probes
FROM icmp_probe
WHERE time >= now() - INTERVAL '5 minutes'
```

This query gives `0` only when there is no point from the last 5 minutes. Thus, the second rule cannot fire before 5 minutes after the last probe. Also let this rule fire on an error of the query, for example when InfluxDB is down.
