# 0002. Remove alerting from DINIS

Status: accepted. For version 2.0.0.

## Context

DINIS had built-in alerting: alerts with acknowledgements, a history, four API endpoints, events, and an alert center in the dashboard. It showed alerts only in the dashboard. It did not send email or other messages.

DINIS can export each probe result to InfluxDB 3. Tools such as Grafana can make alerts from this data, send them to many targets, and control acknowledgements and silences. With two locations for alerts, you must keep more code, and one question can have two different results.

## Decision

DINIS does not do alerting. A different tool does the alerting, for example Grafana with queries on InfluxDB 3. The manual has the queries in [Alerts with Grafana](../influxdb-grafana.md#alerts-with-grafana).

DINIS keeps one fact that the alerts had: since when a host is `DOWN`.

- A `DOWN` host has the field `downSince` in the API.
- The state file keeps it when DINIS starts again.

The API does not get a new version path. The removal is a breaking change, thus the next version is 2.0.0.

## The state file

The file is adjacent to the data file: `data/dinis.json` gives `data/dinis.state.json`.

```json
{"downSince":{"192.0.2.5":"2026-12-30T08:15:00.123456789Z"}}
```

- It has each `DOWN` host and the start of its outage. It has no other host.
- DINIS writes it with the same atomic method as the other files. It does this when the `DOWN` hosts changed, a maximum of one time each 5 seconds, and when it stops.
- DINIS removes a host from it when the host is `UP` again, excluded, or not monitored.
- At the start, a host of the file is `DOWN` until the probes show a different status.
- If DINIS cannot save the file, it writes the error to the log, not more than one line each minute, and tries again.
- If DINIS cannot read the file, it writes a warning and starts without the start times. The next change of the `DOWN` hosts replaces the file.

The format of the data file does not change.

## Migration from 1.x

If there is no state file and there is `data/dinis.alerts.json`, DINIS reads `ip` and `startedAt` of each active alert. Then it writes the state file immediately. Thus, this occurs at one start only.

DINIS only reads the previous file. These files give a warning, and DINIS starts without these start times:

- A file that it cannot read
- A file that is not a regular file
- A file that is larger than 64 MiB (67,108,864 bytes).

The `DOWN` hosts get new start times. DINIS writes the state file also then. Thus, a subsequent start does not read the previous file again.

The previous file has the notes of the acknowledgements. With DINIS 1.6.0 and a note of 2000 letters, one active alert used 2,315 bytes. Thus, approximately 29,000 alerts give a file at the limit. With a note of 2000 `<` characters, an alert used 12,315 bytes, thus approximately 5,400 alerts are sufficient. The file also has the history of alerts, thus it is at the limit with a smaller number of active alerts.

There is no command to make a large file smaller. The cause is that it is easy to make errors when you edit the only copy of the alert data manually.

It is possible to try again if you can correct the cause of the warning without a change of the content of the file. An example of such a cause is the permission of the file.

**CAUTION:** If you do these steps, you delete the start times that DINIS recorded after the update.

1. Correct the cause.
2. Stop DINIS.
3. Delete the state file.
4. Start DINIS.

We accept this, because more code is necessary to merge previous and new times for an unusual condition.

## What the change removes

- Acknowledgements: who, when, and the note. The data stays in the previous alert file.
- The history of resolved alerts. It also stays in the previous alert file. The InfluxDB data has the probe failures for the retention period.
- Alerts in the dashboard, and the events for them.
- Alerting without InfluxDB. An installation without the export has no alerts at this time.

## Rollback

To go back, start the 1.x version again on the same data directory. It reads the data file and the previous alert file, which DINIS 2.0.0 did not change.

- The previous alert file has the data from the time of the update. A host with an active alert in it starts as `DOWN`, with that start time, until the probes show a different status. If the host replies, 1.x resolves the alert then. Thus, the history shows an outage that is too long.
- If such a host continues to be `DOWN`, or is `DOWN` again, it keeps the previous alert, with its previous start time and acknowledgement.
- All other hosts that are `DOWN` get a new alert with a new start time.
- 1.x does not read or change the state file.

**CAUTION:** Before you update to 2.0.0 a second time, delete `data/dinis.state.json`. If it is there, DINIS uses its previous start times and does not read the alert file again.
