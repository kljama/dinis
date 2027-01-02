# How DINIS works

This manual tells how DINIS finds and probes hosts, and what it stores. Back to the [README](../README.md).

## Discovery

DINIS does not probe all addresses of a CIDR range at each interval. A discovery sweep sends a probe to each address in the range. If an address does not reply, DINIS sends one more probe. The timeout of each probe is `timeoutMs`, but a minimum of 750 ms and a maximum of 2 seconds. A sweep sends a maximum of `concurrency` probes at the same time, and never more than 256. DINIS monitors only the hosts that reply.

DINIS starts a discovery sweep at these times:

- 5 seconds after DINIS starts, if `autoDiscovery` is `true`.
- Each `discoveryIntervalMin` minutes. The default is 240 minutes.
- When you add a CIDR, if `autoDiscovery` is `true`.
- When you start a sweep in the dashboard or through the API.

Rules for discovery sweeps:

- If a sweep runs and you start a new sweep, DINIS puts the new sweep in a queue. The new sweep starts when the current sweep is complete.
- DINIS calculates the periodic schedule from the last full sweep. A sweep of only one range does not change this schedule.
- If `autoDiscovery` is `false` and `discoveryIntervalMin` is more than 0, the first full sweep starts approximately 1 minute after DINIS starts.
- DINIS does not probe the addresses in an exclusion rule.
- DINIS always monitors single-IP targets (`/32`), also if they do not reply.

## Monitored hosts

DINIS does not remove a host that does not reply. The status of the host changes to `DOWN`.

DINIS stops the probes to a host only after an action of yours:

- You add an exclusion rule for it. This works for each host, also for a single-IP target. The host stays in the list with the status `EXCLUDED`.
- You delete or disable its CIDR entry, or you un-enroll it. The result depends on the type of the target: refer to [Remove a target](#remove-a-target).

## Probe schedule

DINIS probes each host each `intervalSec` seconds. The default interval is 60 seconds. You can set a different interval for each CIDR. The minimum interval is 0.5 seconds.

Each host has a fixed time slot in its interval. DINIS distributes the probes equally across the interval. Each host has a constant probe rate.

DINIS calculates the time slot from the IP address. Adjacent addresses get time slots that are far apart. For example, at an interval of 30 seconds, the probes to the hosts of a /24 network are 58 to 151 ms apart. Thus DINIS does not send bursts of probes to one network. Some routers, firewalls, and hosts drop a part of such bursts.

- When DINIS adds a host, DINIS sends the first probe not more than 5 seconds later. This rule is for new targets and for hosts that a discovery sweep finds.
- When you change an interval, DINIS uses the new interval immediately.
- A new host has the status `PENDING`. After the first reply, the status changes to `UP`.
- After `failThreshold` failed probes in sequence, the status changes to `DOWN`. The default is 2.
- After a failed probe, DINIS probes the host again after `confirmProbeSec` seconds, not at its next time slot. The default is 10 seconds. DINIS continues until the host replies or its status is `DOWN`. Then the host goes back to its time slot. With the default settings, the status changes to `DOWN` approximately 10 to 70 seconds after an outage starts. This rule applies only if the interval is longer than `confirmProbeSec`. To probe only at the time slots, set `confirmProbeSec` to `0`.
- After `recoveryThreshold` replies in sequence, a `DOWN` host changes to `UP`. The default is 2. Thus a host with intermittent packet loss does not start a new outage with each reply and lost probe.
- After a restart, DINIS probes each host within its normal interval. This also applies to a host that was `DOWN`.
- The timeout of a scheduled probe is `timeoutMs`, but a maximum of 90 % of the probe interval of the host. For example, at an interval of 1 second, the timeout is a maximum of 900 ms. DINIS sends the next probe to a host only after the last probe ended. With a longer timeout, a host that does not reply would miss time slots, and an outage would have fewer failed probes than successful probes in the same time. A reply that comes after the timeout counts as packet loss. A manual probe uses the full `timeoutMs`.
- The statistics of a host contain only the scheduled probes: the packet loss, the minimum, average and maximum latency, and the latency history. A manual probe (`POST /api/hosts/{ip}/ping`) is not part of them. But it changes the state of the host: the status, the current latency, the last error, and the times of the last probe and the last reply. It also counts for `failThreshold` and `recoveryThreshold`. Thus some manual probes without a reply can set a host to `DOWN`.
- The packet loss of a host is the total loss since DINIS started to monitor it in this run. It starts again after a restart, and also after you stop the monitoring of the host and start it again (for example, disable and enable its CIDR).
- The average latency of a host is the mean of the replies to its last 25 probes.

## Measurement

All scheduled and manual probes use one ICMP socket, and one reader receives their replies. Each discovery sweep opens a second socket with its own reader, and closes it at the end. This section does not apply to the `ping` command method (refer to [Permission for ICMP sockets](installation.md#permission-for-icmp-sockets)).

- Each sample in the history and in the InfluxDB export has the time when DINIS sent the probe. This also applies to a probe that timed out. Thus the samples of a host are on its time slots, and an outage does not start or end late by the timeout. DINIS writes a failed sample when its timeout ends, thus the sample arrives in InfluxDB up to `timeoutMs` after its timestamp.
- The round-trip time starts immediately before DINIS sends the request. It ends at the time when the Linux kernel received the reply. Thus a busy DINIS process does not increase the measured latency.
- If a router or the kernel reports that the host cannot be reached (ICMP Destination Unreachable or Time Exceeded), the probe fails immediately. The reason shows in the last error of the host and in the dashboard.
- If a probe fails because of the DINIS system (for example, no free buffer space, or a local firewall rule), DINIS does not count it as packet loss, and the status of the host does not change. DINIS logs these errors a maximum of one time each minute. The metric `dinis_probe_local_errors_total` counts them.

## Probe capacity during outages

A probe to a host that does not reply uses a worker for the full timeout. A worker that waits for a reply uses only a small amount of memory. Thus the default `concurrency` is 1000 workers. Probes to hosts with a failed last probe can use a maximum of three quarters of the workers (`concurrency`). The other workers are for the hosts that reply. Thus an outage does not delay the probes to the hosts that reply.

With the default settings (1000 workers, a timeout of 1000 ms, an interval of 60 seconds), approximately 45,000 hosts can fail at the same time, and all probes stay on time. Each failing probe uses a worker for `timeoutMs`. Thus a shorter timeout or more workers increase this number.

By default, DINIS probes `DOWN` hosts at their normal interval. Thus DINIS finds a recovery within one interval, and the probe data in InfluxDB has no gaps during an outage.

Optional back-off: if you set `downProbeIntervalSec` to a value that is longer than the normal interval, DINIS probes a host that is `DOWN` for more than `downProbeIntervalSec` seconds (and whose last probe failed) only each `downProbeIntervalSec` seconds. This saves probes during long outages. But DINIS finds a recovery up to `downProbeIntervalSec` seconds late, so outages in DINIS and in InfluxDB are longer than the real outages. The [query for alerts](influxdb-grafana.md#alerts-with-grafana) also needs a longer time range then. Use it only if more hosts fail at the same time than the workers can probe.

Versions before data file version 2 had a default of 300 seconds. When DINIS loads an older data file that still has 300, it sets the value to `0`. Other values do not change. The import of an older [configuration file](configuration.md#configuration-file) does the same.

## Outages

A host with the status `DOWN` has the field `downSince` in the API: the time when its status changed to `DOWN`. The dashboard shows this time. The field stays until the host is `UP` again, or until DINIS excludes the host or stops its monitoring.

DINIS does not keep a history of outages, and it does not send email, webhook messages, or other notifications. The InfluxDB export has each probe result. Refer to [Alerts with Grafana](influxdb-grafana.md#alerts-with-grafana).

## Remove a target

The procedure is different for each type of target.

**Single-IP target (a `/32` CIDR entry):**

- To remove the target, delete its CIDR entry. If another CIDR entry also contains the address, DINIS keeps the host as a static target, also after you delete that entry too. Then un-enroll the host (`DELETE /api/hosts/{ip}/enrollment`, or **Un-enroll** in the dashboard).
- To stop the probes but keep the settings, disable the CIDR entry. If an enabled larger CIDR also contains the address, DINIS continues to monitor the host as part of that range.
- You cannot un-enroll this target while its entry is enabled. DINIS returns `409` and makes no change.

**Host that a discovery sweep found in a larger CIDR:**

- When you delete or disable the CIDR, DINIS stops the probes to all hosts from that CIDR.
- To stop the probes to one host permanently, add an exclusion rule for the host.
- If you un-enroll the host (`DELETE /api/hosts/{ip}/enrollment`), the next discovery sweep can find the host again.

**Promoted host:**

- DINIS keeps a promoted host when you delete or disable its range.
- To remove a promoted host, un-enroll it. If the host is in a configured range and replies, the next discovery sweep adds it again as a normal host. To prevent this, add an exclusion rule.
- If you promote a single-IP target, nothing changes. DINIS removes the target when you delete its CIDR entry.

## Data storage

DINIS keeps its data in these locations:

- **Data file.** This JSON file contains the CIDRs, the exclusion rules, the discovered hosts, the host aliases and notes, and the settings. It also contains the time of the last reply of each host. DINIS saves these times each 5 minutes and when it stops. Thus, after a restart, DINIS shows when each host replied last.

  If DINIS cannot write the data file (for example, the disk is full), a request that changes the CIDRs, the exclusion rules, the monitored hosts, the host aliases and notes, or the settings gets `500`, and DINIS does not make the change. The answer does not have the path of the file. It has the error of the operating system, if the save failed with one (for example, `no space left on device`). DINIS writes the request and the full error to its log. If more such requests come, DINIS does not write a line for each one: it writes one line each minute, with the number of these requests and with the last one. It does the same if it cannot write the state file. DINIS continues to monitor. The hosts that DINIS finds and the times of the last replies stay in memory, and the next save that works writes them.
- **State file.** This file is in the same directory as the data file. Its name is the name of the data file with `.state.json` in place of the extension. For example, `data/dinis.json` gives `data/dinis.state.json`. The file contains the IP address and `downSince` of each `DOWN` host. DINIS saves this file each 5 seconds while the `DOWN` hosts change, and when it stops. A host that is `UP` again, that is excluded, or that DINIS does not monitor now leaves the file.

- **Fleet history file.** This file is in the same directory as the data file. Its name is the name of the data file with `.history.json` in place of the extension. For example, `data/dinis.json` gives `data/dinis.history.json`.
  - The file contains the samples of the [fleet history](api.md#fleet-history): the time and the number of hosts with the status `UP`, `DOWN` or `PENDING`.
  - DINIS saves the file after each new sample. Only the owner of the file can read it (mode `0600`).
  - The file has a maximum of 2016 samples. These are the samples of 7 days.
  - At the start, DINIS reads a maximum of 1 MiB (1,048,576 bytes). If DINIS cannot read the file, it writes a warning to the log. DINIS then starts with an empty fleet history, and the next sample replaces the file.
  - If DINIS cannot write the file, it writes the error to its log. The samples stay in memory. DINIS writes them with the next sample, if the disk lets it.

- **Memory.** DINIS keeps a latency history in memory. After a restart, this history is empty. For each host, the history contains:
  - The last 128 raw samples (more if `timeoutMs` is longer than 1 second).
  - 1-minute rollups for 2 hours.
  - 1-hour rollups for 30 days. DINIS keeps these rollups only if the InfluxDB export is off.

  Each rollup contains one full clock minute or one full clock hour.

  If the InfluxDB export is on, DINIS reads history windows of more than 2 hours from InfluxDB. This history is available for the full retention period (default 60 days), also after a restart of DINIS. Refer to [History windows](api.md#history-windows).

  The history of one host uses approximately 9 KB of memory with the InfluxDB export, and approximately 44 KB without it. For the default `maxMetricHosts` of 10,000 hosts, this is approximately 90 MB or 430 MB. At the start and when you change `maxMetricHosts`, DINIS writes an estimate to the log.
- **Lock file.** The file `<data file>.lock` makes sure that only one DINIS process uses a data file.

After a restart, a host that is in the state file starts with the status `DOWN` and its `downSince`. It stays `DOWN` until the probes show a different status. All other hosts that DINIS probes start with the status `PENDING`.

## Limits

- DINIS monitors only IPv4 addresses. It refuses an IPv6 address or range as a target. Earlier versions accepted a single IPv6 address, but each probe failed, and DINIS showed the host as `DOWN`. At the start, DINIS removes all saved IPv6 targets, also disabled and excluded ones, and they are not `DOWN` after that. The log has a line for each target, with the description of a CIDR entry. The exclusion rules, the aliases and the notes stay. A configuration file with an IPv6 target from an earlier version is not valid: delete the entry from the file before the import.
- A CIDR entry can contain a maximum of a /16 range (65,536 addresses). DINIS rejects larger ranges. For a larger range, add more than one CIDR entry.
- When DINIS starts without a data file, it adds three targets: `127.0.0.1`, `1.1.1.1`, and `8.8.8.8`. The last two targets are public DNS resolvers. To stop the pings to them, delete their CIDR entries.
- DINIS keeps the latency history for a maximum of `maxMetricHosts` hosts. The default is 10,000. DINIS also probes the other hosts. But these hosts have no history charts. For the memory that a history uses, refer to [Data storage](#data-storage).
