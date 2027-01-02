# 0002. Remove alerting from DINIS

Status: accepted. For version 2.0.0.

## Context

DINIS had its own alerting: alerts with acknowledgements, a history, four API endpoints, events, and an alert center in the dashboard. It showed alerts only in the dashboard. It did not send email or other messages.

DINIS can export each probe result to InfluxDB 3. Tools such as Grafana can make alerts from this data, send them to many targets, and handle acknowledgements and silences. Two places for alerts are more code to keep and two answers to one question.

## Decision

DINIS does not do alerting. Alerting is done outside DINIS, for example with Grafana queries on InfluxDB 3. The manual has the queries in [Alerts with Grafana](../influxdb-grafana.md#alerts-with-grafana).

DINIS keeps one fact that the alerts had: since when a host is `DOWN`.

- A `DOWN` host has the field `downSince` in the API.
- The state file keeps it across restarts.

The API does not get a new version path. The removal is a breaking change, so the next version is 2.0.0.

## The state file

The file is next to the data file: `data/dinis.json` gives `data/dinis.state.json`.

```json
{"downSince":{"192.0.2.5":"2026-12-30T08:15:00.123456789Z"}}
```

- It has each `DOWN` host and the start of its outage. It has no other host.
- DINIS writes it in the same atomic way as the other files: when the `DOWN` hosts changed, at most each 5 seconds, and when it stops.
- A host leaves it when it is `UP` again, excluded, or not monitored.
- At the start, a host of the file is `DOWN` until the probes show a different status.
- If a save fails, DINIS writes the error to the log, not more than one line each minute, and tries again.
- If DINIS cannot read the file, it writes a warning and starts without the start times. The next change of the `DOWN` hosts replaces the file.

The data file has no change of its format.

## Migration from 1.x

If there is no state file and there is `data/dinis.alerts.json`, DINIS takes `ip` and `startedAt` of each active alert. Then it writes the state file at once, so this happens at one start only.

DINIS only reads the old file. A file that it cannot read, that is not a regular file, or that is larger than 64 MiB (67,108,864 bytes) gives a warning, and DINIS starts without these start times. The `DOWN` hosts get new ones. It writes the state file also then. Thus a later start does not read the old file again.

The old file has the notes of the acknowledgements. With DINIS 1.6.0 and a note of 2000 letters, one active alert took 2,315 bytes, so about 29,000 alerts reach the limit. With a note of 2000 `<` characters, it took 12,315 bytes, so about 5,400 do. The file also has the history of alerts, so it reaches the limit with somewhat fewer active alerts.

There is no command to make a large file smaller, because manual edits of the only copy of the alert data were error prone.

If you can correct the cause of the warning without a change of the content of the file, for example its permission, you can try again:

1. Correct the cause.
2. Stop DINIS.
3. Delete the state file.
4. Start DINIS.

This deletes the start times that DINIS recorded since the update. We accept this: to merge old and new times would need more code for a rare case.

## What is lost

- Acknowledgements: who, when, and the note. The data stays in the old alert file.
- The history of resolved alerts. It also stays in the old alert file. The InfluxDB data has the failed probes for the retention period.
- Alerts in the dashboard, and the events for them.
- Alerting without InfluxDB. An installation without the export has no alerts now.

## Rollback

Start the 1.x version again on the same data directory. It reads the data file and the old alert file, which DINIS 2.0.0 did not change.

- The old alert file has the state of the time of the update. A host with an active alert in it starts as `DOWN`, with that start time, until the probes show a different status. If the host replies, 1.x resolves the alert then, so the history shows an outage that is too long.
- If such a host is still or again `DOWN`, it keeps the old alert, with its old start time and acknowledgement.
- All other hosts that are `DOWN` get a new alert with a new start time.
- 1.x does not read or change the state file.

Before you update to 2.0.0 a second time, delete `data/dinis.state.json`. If it is there, DINIS uses its old start times and does not read the alert file again.
