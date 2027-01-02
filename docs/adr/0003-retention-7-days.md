# 0003. Keep the probe results for 7 days by default

Status: accepted. For version 2.0.0.

## Problem

DINIS set a retention period of 60 days on its InfluxDB database. A history window of the dashboard reads the probe results of the full window from InfluxDB. The memory that InfluxDB uses for such a query increases with the window. If InfluxDB does not get sufficient memory, the kernel stops it. Then InfluxDB also keeps no new probe results.

### Measurements

These values are from 2027-01-02, with the image `influxdb:3-core` (built on 2026-12-18).

DINIS did not operate during the measurements. A test program made data in the format of DINIS, wrote it to InfluxDB, and sent the history query of DINIS (the SQL text of `pkg/influxdb/query.go` at commit `fb0401a`). InfluxDB started with `docker/influxdb3/start.sh` of this commit. The data had 10,000 hosts with one probe each 60 seconds. One query reads the history of one host. The memory is the largest anonymous memory of the InfluxDB container, with the test program.

| Window | Data that one query reads | Time of one query (first, subsequent) | Memory of one query |
|---|---|---|---|
| 24 hours | 143 files, 96 MB | 0.27 s, 0.17 s | 0.25 to 0.45 GB |
| 3 days | 431 files, 286 MB | 0.72 s, 0.55 s | 0.5 to 0.7 GB |
| 7 days | 1,007 files, 670 MB | 1.7 s, 1.25 s | 1.0 to 1.3 GB |
| 30 days | 4,319 files, 2.9 GB | 12 s, 9.7 s | more than 4 GB |
| 60 days | 8,639 files, 5.7 GB | 37 s, 29.5 s | more than 4 GB |

- With a limit of 4 GB, most queries of 30 days and of 60 days stopped InfluxDB.
- With a limit of 8 GB, one query of 30 days used 4.5 GB to 5.0 GB, and InfluxDB completed it in 8 s to 9 s.
- With a limit of 8 GB, the time of one query of 60 days was 32 s to 37 s. DINIS waits a maximum of 30 seconds.
- With a limit of 4 GB, InfluxDB did 4 queries of 7 days at the same time. With 5 queries, InfluxDB usually stopped.
- A server with limits for 7 days and with 60 days of data accepted a query of 30 days. The response had only the last 7 days, without an error.

**Estimate, not measured:** for one query of 14 days, approximately 3 s and 2.4 GB are necessary.

### Limits of the measurements

- During some of the runs, other containers on the same host did tests and built software. Different runs of the same condition gave times with a difference of approximately 10 % or less.
- The machine had 12 processors, and the InfluxDB container had 8 of them. Other hardware gives other times.
- There are only some runs of each condition.
- **Not measured:** 50,000 hosts, and a probe interval of 10 seconds. 50,000 hosts give 5 times more probe results, and an interval of 10 seconds gives 6 times more. It is very possible that a query then uses much more time and memory.
- Not measured: memory limits other than 4 GB and 8 GB, and the effect of a retention period of 7 days that operates for some weeks.

## Decision

The default retention period is 7 days. DINIS must not delete data of an installation when you update it. Thus, the default has an effect only on a new database:

| `INFLUXDB3_RETENTION_DAYS` or `-influxdb-retention-days` | New database | Database that is there |
|---|---|---|
| Not set, or an empty variable | 7 days | DINIS does not change it. It writes a line to its log. |
| A number of days | This period | DINIS sets this period. This did not change. |
| `0` or less | DINIS does not change it. | DINIS does not change it. |

- Docker Compose gives the two services an empty variable if `.env` has no value.
- The `influxdb3` service keeps its query limits for 60 days with an empty variable. Previous versions set 60 days on a database without a value. With limits for 7 days, queries cannot read the data of such a database from before the last 7 days. A database of 7 days gets the same limits. With 7 days of data, the time of one query of 7 days was 1.2 s with the limits for 7 days and for 60 days. The effect of the larger limits on the start of InfluxDB with such a database was not measured.
- `.env.example` has `7`. An installation with a copy of the previous file has `60`, and it keeps 60 days.
- The history API reads the retention period of the database from InfluxDB, and uses it as the longest window. Thus, a database with a longer period shows all its data.

## Results

- A new installation keeps less history. To keep more, set the variable. Also give InfluxDB more memory.
- The windows **30 Days** and **60 Days** of the dashboard have only 7 days of data with the default.
- An installation that you update keeps 60 days. For its large queries, the same memory as before is necessary.
- DINIS sends small queries to InfluxDB to read the retention period. For long history windows, it sends a maximum of one each minute.
- For a database that DINIS does not change, it sends one more of these queries at the first write after each start, for the log line. The writes do not wait for this query.

## Rollback

To get 60 days for a new database, set `INFLUXDB3_RETENTION_DAYS=60`. A longer period does not restore data that InfluxDB deleted.
