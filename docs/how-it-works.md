# How DINIS operates

This manual tells how DINIS finds hosts and sends probes to them, and which data it keeps. Back to the [README](../README.md).

## Discovery

DINIS does not send probes to all addresses of a CIDR range at each interval. A discovery sweep sends a probe to each address in the range. If an address does not reply, DINIS sends one more probe.

The timeout of each probe is `timeoutMs`, but a minimum of 750 ms and a maximum of 2 seconds. A sweep sends a maximum of `concurrency` probes at the same time, and no more than 256. DINIS monitors only the hosts that reply.

DINIS starts a discovery sweep at these times:

- 5 seconds after DINIS starts, if `autoDiscovery` is `true`
- Each `discoveryIntervalMin` minutes (the default is 240 minutes)
- When you add a CIDR, if `autoDiscovery` is `true`
- When you start a sweep in the dashboard or through the API.

Rules for discovery sweeps:

- If a sweep is in progress and you start a new sweep, DINIS puts the new sweep in a queue. The new sweep starts when the sweep in progress is completed.
- DINIS calculates the periodic schedule from the last full sweep. A sweep of only one range does not change this schedule.
- If `autoDiscovery` is `false` and `discoveryIntervalMin` is more than 0, the first full sweep does not start immediately. It starts approximately 1 minute after DINIS starts.
- DINIS does not send probes to the addresses in an exclusion rule.
- DINIS always monitors single-IP targets (`/32`), also if they do not reply.

## Monitored hosts

DINIS does not remove a host that does not reply. The status of the host changes to `DOWN`.

DINIS stops the probes to a host only after you do one of these steps:

- You add an exclusion rule for it. You can do this for each host, also for a single-IP target. The host stays in the list with the status `EXCLUDED`.
- You delete or disable its CIDR entry, or you un-enroll it. The result is different for each type of target. Refer to [Remove a target](#remove-a-target).

## Probe schedule

DINIS sends a probe to each host each `intervalSec` seconds. The default interval is 60 seconds. You can set a different interval for each CIDR. The minimum interval is 0.5 seconds.

Each host has a constant time slot in its interval. DINIS divides the probes equally across the interval. Each host has a constant probe rate.

DINIS calculates the time slot from the IP address. Adjacent addresses get time slots that are far apart. For example, at an interval of 30 seconds, the probes to the hosts of a /24 network are 58 to 151 ms apart. Thus, DINIS does not send bursts of probes to one network. Some routers, firewalls, and hosts discard a part of such bursts.

### Times of the probes

- When DINIS adds a host, DINIS sends the first probe not more than 5 seconds after that. This rule is for new targets and for hosts that a discovery sweep finds.
- When you change an interval, DINIS uses the new interval immediately.
- A new host has the status `PENDING`. After the first reply, the status changes to `UP`.
- After `failThreshold` probe failures in sequence, the status changes to `DOWN`. The default is 2.
- After `recoveryThreshold` replies in sequence, a `DOWN` host changes to `UP`. The default is 2. Thus, a host with intermittent packet loss does not start a new outage with each reply and probe without a reply.
- After DINIS starts again, it sends a probe to each host in its usual interval. This is also applicable to a host that was `DOWN`.

### Probes after a failure

After a probe failure, DINIS does not wait for the next time slot of the host. It sends the next probe after `confirmProbeSec` seconds. The default is 10 seconds. DINIS continues until the host replies or its status is `DOWN`. Then the host goes back to its time slot.

With the default settings, the status changes to `DOWN` approximately 10 to 70 seconds after an outage starts. The rules of this section are applicable only if the interval is longer than `confirmProbeSec`. To send probes only at the time slots, set `confirmProbeSec` to `0`.

### Timeout

The timeout of a scheduled probe is `timeoutMs`, but a maximum of 90 % of the probe interval of the host. For example, at an interval of 1 second, the timeout is a maximum of 900 ms.

DINIS sends the next probe to a host only after the last probe is completed. With a longer timeout, it is possible that a host without a reply gets no probe at some time slots. Then an outage has a smaller number of probe failures than the number of probes with a reply in the same time.

A reply that DINIS receives after the timeout counts as packet loss. A manual probe uses the full `timeoutMs`.

### Statistics of a host

The statistics of a host contain only the scheduled probes. These statistics are the packet loss, the minimum, average, and maximum latency, and the latency history.

A manual probe (`POST /api/hosts/{ip}/ping`) is not part of them. But it changes these data of the host:

- The status
- The latency that the host shows
- The last error
- The times of the last probe and the last reply.

A manual probe also counts for `failThreshold` and `recoveryThreshold`. Thus, some manual probes without a reply can set a host to `DOWN`.

The packet loss of a host is the total loss from the time when DINIS started to monitor it. It starts again after DINIS starts again. It also starts again if you stop the monitoring of the host and then start it again. An example is when you disable and enable its CIDR.

The average latency of a host is the mean of the replies to its last 25 probes.

## Measurement

All scheduled and manual probes use one ICMP socket, and one reader receives their replies. Each discovery sweep opens a second socket with a second reader. It closes this socket at the end of the sweep. This section is not applicable to the `ping` command method (refer to [Permission for ICMP sockets](installation.md#permission-for-icmp-sockets)).

### Time of a sample

Each sample in the history and in the InfluxDB export has the time when DINIS sent the probe. This is also applicable to a probe that had a timeout. Thus, the samples of a host are on its time slots, and the timeout does not move the start or the end of an outage. DINIS writes a failure sample when its timeout is completed. Thus, InfluxDB receives the sample a maximum of `timeoutMs` after its timestamp.

### Round-trip time

The round-trip time starts immediately before DINIS sends the request. It stops at the time when the Linux kernel received the reply. Thus, the quantity of work of the DINIS process does not increase the measured latency.

### Errors

A router or the kernel can tell DINIS that the host is not available (ICMP Destination Unreachable or Time Exceeded). The probe then has a failure immediately. The cause shows in the last error of the host and in the dashboard.

A probe can also have a failure because of the DINIS system. Examples are no free buffer space, or a local firewall rule. DINIS then does not count it as packet loss, and the status of the host does not change. DINIS writes these errors to the log a maximum of one time each minute. The metric `dinis_probe_local_errors_total` counts them.

## Probe capacity during outages

A probe to a host that does not reply uses a worker for the full timeout. A worker that waits for a reply uses only a small quantity of memory. Thus, the default `concurrency` is 1000 workers. Probes to hosts with a failure at the last probe can use a maximum of three quarters of the workers (`concurrency`). The other workers are for the hosts that reply. Thus, an outage does not cause the probes to these hosts to occur after their scheduled times.

With the default settings, approximately 45,000 hosts can be unavailable at the same time, and all probes stay at their scheduled times. These settings are 1000 workers, a timeout of 1000 ms, and an interval of 60 seconds. Each probe without a reply uses a worker for `timeoutMs`. Thus, a shorter timeout or more workers increase this number.

By default, DINIS sends probes to `DOWN` hosts at their usual interval. Thus, DINIS finds a recovery in one interval or less, and InfluxDB gets probe data during all of the outage.

### Optional back-off

You can set `downProbeIntervalSec` to a value that is longer than the usual interval. The back-off is then applicable to a host if all these conditions occur:

- The host is `DOWN` for more than `downProbeIntervalSec` seconds.
- The last probe of the host had a failure.

DINIS then sends a probe to such a host only each `downProbeIntervalSec` seconds. This decreases the number of probes during long outages. But DINIS finds a recovery a maximum of `downProbeIntervalSec` seconds after it occurs. Thus, outages in DINIS and in InfluxDB are longer than the outages of the hosts. The [query for alerts](influxdb-grafana.md#alerts-with-grafana) must then also have a longer time range. Use the back-off only if more hosts are unavailable at the same time than the workers can send probes to.

Versions before data file version 2 had a default of 300 seconds. When DINIS loads a data file with a data file version before 2 that has 300, it sets the value to `0`. Other values do not change. The import of a [configuration file](configuration.md#configuration-file) does the same if its `schemaVersion` is less than 2 or is missing.

## Outages

A host with the status `DOWN` has the field `downSince` in the API. This field gives the time when its status changed to `DOWN`. The dashboard shows this time. The field stays until the host is `UP` again. DINIS also removes it if it excludes the host or stops the monitoring of the host.

DINIS does not keep a history of outages, and it does not send email, webhook messages, or other notifications. The InfluxDB export has each probe result. Refer to [Alerts with Grafana](influxdb-grafana.md#alerts-with-grafana).

## Remove a target

The procedure is different for each type of target.

### Single-IP target (a `/32` CIDR entry)

To remove the target, delete its CIDR entry.

If a different CIDR entry also contains the address, DINIS keeps the host as a static target. The host stays a static target also after you delete that different entry. Then un-enroll the host (`DELETE /api/hosts/{ip}/enrollment`, or **Stop monitoring** in the dashboard).

To stop the probes but keep the settings, disable the CIDR entry. If an enabled larger CIDR also contains the address, DINIS continues to monitor the host as part of that range.

You cannot un-enroll this target while its entry is enabled. DINIS returns `409` and makes no change.

### Host that a discovery sweep found in a larger CIDR

- When you delete or disable the CIDR, DINIS stops the probes to all hosts from that CIDR.
- To stop the probes to one host permanently, add an exclusion rule for the host.
- If you un-enroll the host (`DELETE /api/hosts/{ip}/enrollment`), the next discovery sweep can find the host again.

### Promoted host

DINIS keeps a promoted host when you delete or disable its range.

- To remove a promoted host, un-enroll it. If the host is in a configured range and replies, the next discovery sweep adds it again as a usual host. To prevent this, add an exclusion rule.
- If you promote a single-IP target, there is no change. DINIS removes the target when you delete its CIDR entry.

## Data storage

DINIS keeps its data in the locations that follow.

### Data file

This JSON file contains the CIDRs, the exclusion rules, the discovered hosts, the host aliases and notes, and the settings. It also contains the time of the last reply of each host. DINIS saves these times each 5 minutes and when it stops. Thus, after DINIS starts again, it shows when each host replied last.

### Data file that DINIS cannot write

If DINIS cannot write the data file (for example, the disk is full), some requests get `500`, and DINIS does not make their change. These are the requests that change one of these items:

- The CIDRs or the exclusion rules
- The monitored hosts
- The host aliases and notes
- The settings.

The response does not have the path of the file. It has the error of the operating system, if such an error stopped the write (for example, `no space left on device`). DINIS writes the request and the full error to its log. If more such requests come, DINIS does not write a line for each one. It writes one line each minute, with the number of these requests and with the last one. It does the same if it cannot write the state file.

DINIS continues to monitor. The hosts that DINIS finds and the times of the last replies stay in memory. When DINIS can write the file again, it writes them.

### State file

This file is in the same directory as the data file. Its name is the name of the data file, but with `.state.json` as the extension. For example, `data/dinis.json` gives `data/dinis.state.json`. The file contains the IP address and `downSince` of each `DOWN` host.

DINIS saves this file each 5 seconds while the `DOWN` hosts change, and when it stops. DINIS removes a host from the file in these conditions:

- The host is `UP` again.
- The host is excluded.
- DINIS does not monitor the host at this time.

### Fleet history file

This file is in the same directory as the data file. Its name is the name of the data file, but with `.history.json` as the extension. For example, `data/dinis.json` gives `data/dinis.history.json`.

The file contains the samples of the [fleet history](api.md#fleet-history). A sample has the time and the number of hosts with the status `UP`, `DOWN`, or `PENDING`.

DINIS saves the file after each new sample. Only the owner of the file can read it (mode `0600`). The file has a maximum of 2016 samples, which are the samples of 7 days.

At the start, DINIS reads a maximum of 1 MiB (1,048,576 bytes). If the file is larger, or if its content is not a fleet history, DINIS writes a warning to the log. DINIS then starts with an empty fleet history, and the next sample replaces the file. A fleet history is a JSON object with a list `samples`. The list can be empty. A value of an incorrect type or format in this list also makes the content incorrect.

At the start, DINIS also removes each sample with an incorrect value from a fleet history. These values are incorrect:

- No time, or the time `0001-01-01T00:00:00Z`.
- A time with a year that is not from 0 to 9999 in UTC.
- A number of hosts that is less than zero.

DINIS gives no warning for these samples. DINIS does not include these samples when it subsequently saves the file.

If DINIS cannot read the file, it writes a warning to the log. Examples are `permission denied` and a directory with the name of the file. DINIS then starts with an empty fleet history and does not write the file. The new samples stay only in memory. Correct the cause, then start DINIS again.

If DINIS cannot write the file, it writes the error to its log. The samples stay in memory. When DINIS can write the file again, it writes them with the next sample.

#### Clock changes

The time of a sample comes from the clock of the server. This clock can be incorrect, for example on a server without a battery clock before NTP sets the time. One change of the clock does not delete the fleet history. But if the clock changes again and again, new samples can quickly replace the samples that DINIS added first. These are the rules:

- When the file has 2016 samples, each new sample replaces the sample that DINIS added first. This is not always the sample with a time before all other sample times. Thus, a sample with an incorrect time uses only one of the 2016 positions.
- The API does not return a sample with a time that is after the time of the clock. Such a sample stays in the file.
- The file can have samples with a time more than 7 days before the time of the clock. The API does not return them.
- DINIS adds no sample if one of the last two samples that it added is in the same 5-minute period of the clock.
- A sample keeps its time. DINIS does not correct it after a clock change. Thus, if the clock goes back one or more times, the response can have two or more samples for the same 5-minute period.

### Memory

DINIS keeps a latency history in memory. After DINIS starts again, this history is empty. For each host, the history contains:

- The last 128 raw samples (more if `timeoutMs` is longer than 1 second)
- 1-minute rollups for 2 hours
- 1-hour rollups for 30 days (DINIS keeps these rollups only if the InfluxDB export is off).

Each rollup contains one full clock minute or one full clock hour.

If the InfluxDB export is on, DINIS reads history windows of more than 2 hours from InfluxDB. This history is available for the full retention period (7 days for a new database without a value), also after DINIS starts again. Refer to [History windows](api.md#history-windows).

The history of one host uses approximately 9 KB of memory with the InfluxDB export, and approximately 44 KB without it. For the default `maxMetricHosts` of 10,000 hosts, this is approximately 90 MB or 430 MB. At the start and when you change `maxMetricHosts`, DINIS writes an estimate to the log.

### Lock file

The file `<data file>.lock` makes sure that only one DINIS process uses a data file.

### Status after a start

A host that is in the state file starts with the status `DOWN` and its `downSince`. It stays `DOWN` until the probes show a different status. All other hosts that get probes from DINIS start with the status `PENDING`.

## Limits

### IPv4 only

DINIS monitors only IPv4 addresses. It rejects an IPv6 address or range as a target.

Previous versions accepted a single IPv6 address, but each probe had a failure, and DINIS showed the host as `DOWN`. At the start, DINIS removes all saved IPv6 targets, also disabled and excluded ones. They are not `DOWN` after that. The log has a line for each target, with the description of a CIDR entry. The exclusion rules, the aliases, and the notes stay.

A configuration file with an IPv6 target from a previous version is not correct. Delete the entry from the file before the import.

### Other limits

- A CIDR entry can contain a maximum of a /16 range (65,536 addresses). DINIS rejects larger ranges. For a larger range, add more than one CIDR entry.
- When DINIS starts without a data file, it adds three targets: `127.0.0.1`, `1.1.1.1`, and `8.8.8.8`. The last two targets are public DNS resolvers. To stop the pings to them, delete their CIDR entries.
- DINIS keeps the latency history for a maximum of `maxMetricHosts` hosts. The default is 10,000. DINIS also sends probes to the other hosts. But these hosts have no history charts. For the memory that a history uses, refer to [Data storage](#data-storage).
