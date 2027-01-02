# DINIS

DINIS is a daemon that monitors network hosts with ICMP echo requests (ping). DINIS has a web dashboard and a REST API.

You give DINIS IPv4 CIDR ranges and single IPv4 addresses. DINIS then does these tasks:

- It finds the hosts that send an echo reply.
- It probes these hosts at a fixed interval.
- It records the latency and the packet loss of each host.
- It sets the status of a host to `DOWN` when the host does not reply.
- It can export each probe result to InfluxDB 3.

DINIS does not send alerts. Make them from the data in InfluxDB, for example with Grafana. Refer to [Alerts with Grafana](#alerts-with-grafana).

## How DINIS operates

### Discovery

DINIS does not probe all addresses of a CIDR range at each interval. A discovery sweep sends a probe to each address in the range. If an address does not reply, DINIS sends one more probe. The timeout of each probe is `timeoutMs`, but a minimum of 750 ms and a maximum of 2 seconds. A sweep sends a maximum of 256 probes at the same time. DINIS monitors only the hosts that reply.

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

### Monitored hosts

DINIS does not remove a host that does not reply. The status of the host changes to `DOWN`.

DINIS stops the probes to a host after one of these actions:

- You delete the CIDR of the host.
- You disable the CIDR of the host.
- You add an exclusion rule for the host.

If you un-enroll a discovered host, the next discovery sweep can find the host again. Refer to [Remove a target](#remove-a-target).

### Probe schedule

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
- The statistics of a host contain only the scheduled probes: the packet loss, the minimum, average and maximum latency, and the latency history. A manual probe (`POST /api/hosts/{ip}/ping`) changes only the status and the current latency.
- The packet loss of a host is the total loss since the start of DINIS.
- The average latency of a host is the mean of the replies to its last 25 probes.

### Measurement

DINIS sends all probes through one ICMP socket. One reader receives all replies. This section does not apply to the `ping` command method (refer to [Prerequisites](#prerequisites)).

- Each sample in the history and in the InfluxDB export has the time when DINIS sent the probe. This also applies to a probe that timed out. Thus the samples of a host are on its time slots, and an outage does not start or end late by the timeout. DINIS writes a failed sample when its timeout ends, thus the sample arrives in InfluxDB up to `timeoutMs` after its timestamp.
- The round-trip time starts immediately before DINIS sends the request. It ends at the time when the Linux kernel received the reply. Thus a busy DINIS process does not increase the measured latency.
- If a router or the kernel reports that the host cannot be reached (ICMP Destination Unreachable or Time Exceeded), the probe fails immediately. The reason shows in the last error of the host and in the dashboard.
- If a probe fails because of the DINIS system (for example, no free buffer space, or a local firewall rule), DINIS does not count it as packet loss, and the status of the host does not change. DINIS logs these errors a maximum of one time each minute. The metric `dinis_probe_local_errors_total` counts them.

### Probe capacity during outages

A probe to a host that does not reply uses a worker for the full timeout. A worker that waits for a reply uses only a small amount of memory. Thus the default `concurrency` is 1000 workers. Probes to hosts with a failed last probe can use a maximum of three quarters of the workers (`concurrency`). The other workers are for the hosts that reply. Thus an outage does not delay the probes to the hosts that reply.

With the default settings (1000 workers, a timeout of 1000 ms, an interval of 60 seconds), approximately 45,000 hosts can fail at the same time, and all probes stay on time. Each failing probe uses a worker for `timeoutMs`. Thus a shorter timeout or more workers increase this number.

By default, DINIS probes `DOWN` hosts at their normal interval. Thus DINIS finds a recovery within one interval, and the probe data in InfluxDB has no gaps during an outage.

Optional back-off: if you set `downProbeIntervalSec` to a value that is longer than the normal interval, DINIS probes a host that is `DOWN` for more than `downProbeIntervalSec` seconds (and whose last probe failed) only each `downProbeIntervalSec` seconds. This saves probes during long outages. But DINIS finds a recovery up to `downProbeIntervalSec` seconds late, so outages in DINIS and in InfluxDB are longer than the real outages. The [query for alerts](#alerts-with-grafana) also needs a longer time range then. Use it only if more hosts fail at the same time than the workers can probe.

Versions before data file version 2 had a default of 300 seconds. When DINIS loads an older data file that still has 300, it sets the value to `0`. Other values do not change. The import of an older [configuration file](#configuration-file) does the same.

### Outages

A host with the status `DOWN` has the field `downSince` in the API: the time when its status changed to `DOWN`. The dashboard shows this time. The field stays until the host is `UP` again, or until DINIS excludes the host or stops its monitoring.

DINIS does not keep a history of outages, and it does not send email, webhook messages, or other notifications. The InfluxDB export has each probe result. Refer to [Alerts with Grafana](#alerts-with-grafana).

### Data storage

DINIS keeps its data in these locations:

- **Data file.** This JSON file contains the CIDRs, the exclusion rules, the discovered hosts, the host aliases and notes, and the settings. It also contains the time of the last reply of each host. DINIS saves these times each 5 minutes and when it stops. Thus, after a restart, DINIS shows when each host replied last.

  If DINIS cannot write the data file (for example, the disk is full), a request that changes the CIDRs, the exclusion rules, the monitored hosts, the host aliases and notes, or the settings gets `500`, and DINIS does not make the change. The answer does not have the path of the file. It has the error of the operating system, if the save failed with one (for example, `no space left on device`). DINIS writes the request and the full error to its log. If more such requests come, DINIS does not write a line for each one: it writes one line each minute, with the number of these requests and with the last one. It does the same if it cannot write the state file. DINIS continues to monitor. The hosts that DINIS finds and the times of the last replies stay in memory, and the next save that works writes them.
- **State file.** This file is in the same directory as the data file. Its name is the name of the data file with `.state.json` in place of the extension. For example, `data/dinis.json` gives `data/dinis.state.json`. The file contains the IP address and `downSince` of each `DOWN` host. DINIS saves this file each 5 seconds while the `DOWN` hosts change, and when it stops. A host that is `UP` again, that is excluded, or that DINIS does not monitor now leaves the file.

  After an update from DINIS 1.x, there is no state file. DINIS then takes the start times of the active alerts from the alert file of DINIS 1.x (`data/dinis.alerts.json`) one time. It never changes or deletes that file, so you can go back to 1.x. If DINIS cannot read the file, or if it is larger than 64 MiB (67,108,864 bytes), DINIS writes a warning to the log and starts without these times. It still writes the state file at this start. Thus a later start does not read the alert file again. To try again:

  1. Correct the cause that the warning names, for example the permission of the file. For a file that is too large, see below.
  2. Stop DINIS.
  3. Delete the state file.
  4. Start DINIS.

  This deletes the start times that DINIS recorded since the update. A `DOWN` host that is not in the alert file starts as `PENDING`, and gets a new, later start time. A host with an active alert in the file starts as `DOWN`, with the time of that alert, also if it replies now.

  The alert file has the notes of the acknowledgements, so it can be large. With notes of 2000 letters, about 29,000 active alerts reach the limit. With notes of 2000 `<` characters, about 5,400 do. The file also has the history of alerts, so it reaches the limit with somewhat fewer active alerts. DINIS needs only `ip` and `startedAt` of each active alert. For a file that is too large, stop DINIS and make a small file with [jq](https://jqlang.org/). The paths are for a data file of your own (a binary that you start yourself, or your own volume): in the Compose stack, the files are in the volume `dinis-data`, not in `data/`. Run the two commands one at a time:

  ```bash
  cp -n data/dinis.alerts.json data/dinis.alerts.json.orig
  cmp data/dinis.alerts.json data/dinis.alerts.json.orig &&
    jq -c '{active: [.active[] | {ip, startedAt}]}' data/dinis.alerts.json.orig > data/dinis.alerts.json.small &&
    cat data/dinis.alerts.json.small > data/dinis.alerts.json
  ```

  The first command makes a copy. It does not overwrite a copy that is there. The second command changes the alert file only if the copy is the same as the alert file and `jq` succeeds. The alert file keeps its owner and mode. When the second command runs without a message, delete the state file and start DINIS.

  If `cmp` reports a difference, the second command changes nothing. If the alert file is already the small file, you are done. If the copy is old or not complete, give it a different name, do not delete it, and run the two commands again.

  If you made the small file, put the copy with all the alerts back before you go back to 1.x: the small file has no acknowledgements and no history. The command is `test -s data/dinis.alerts.json.orig && cat data/dinis.alerts.json.orig > data/dinis.alerts.json`. Refer to [the decision record](docs/adr/0002-remove-alerting.md).
- **Memory.** DINIS keeps a latency history in memory. After a restart, this history is empty. For each host, the history contains:
  - The last 128 raw samples.
  - 1-minute rollups for 2 hours.
  - 1-hour rollups for 30 days. DINIS keeps these rollups only if the InfluxDB export is off.

  Each rollup contains one full clock minute or one full clock hour.

  If the InfluxDB export is on, DINIS reads history windows of more than 2 hours from InfluxDB. This history is available for the full retention period (default 60 days), also after a restart of DINIS. Refer to [History windows](#history-windows).

  The history of one host uses approximately 9 KB of memory with the InfluxDB export, and approximately 44 KB without it. For the default `maxMetricHosts` of 10,000 hosts, this is approximately 90 MB or 430 MB. At the start and when you change `maxMetricHosts`, DINIS writes an estimate to the log.
- **Lock file.** The file `<data file>.lock` makes sure that only one DINIS process uses a data file.

After a restart, a host that is in the state file starts with the status `DOWN` and its `downSince`. It stays `DOWN` until the probes show a different status. All other hosts that DINIS probes start with the status `PENDING`.

### Limits

- DINIS monitors only IPv4 addresses. It refuses an IPv6 address or range as a target. Earlier versions accepted a single IPv6 address, but each probe failed, and DINIS showed the host as `DOWN`. At the start, DINIS removes all saved IPv6 targets, also disabled and excluded ones, and they are not `DOWN` after that. The log has a line for each target, with the description of a CIDR entry. The exclusion rules, the aliases and the notes stay. A configuration file with an IPv6 target from an earlier version is not valid: delete the entry from the file before the import.
- A CIDR entry can contain a maximum of a /16 range (65,536 addresses). DINIS rejects larger ranges. For a larger range, add more than one CIDR entry.
- When DINIS starts without a data file, it adds three targets: `127.0.0.1`, `1.1.1.1`, and `8.8.8.8`. The last two targets are public DNS resolvers. To stop the pings to them, delete their CIDR entries.
- DINIS keeps the latency history for a maximum of `maxMetricHosts` hosts. The default is 10,000. DINIS also probes the other hosts. But these hosts have no history charts. Each host with a history uses approximately 9 KB of memory with the InfluxDB export, and approximately 44 KB without it.

## Prerequisites

- **Go 1.27.5 or a later version.** A build of DINIS from the source code needs this version or a later one. It is the `go` line of `go.mod`. CI runs `govulncheck` with this version for each change and one time each week, and the run fails if this version has a known vulnerability in code that DINIS calls. If the Go on your system is older (1.21 or later), the `go` command downloads this version and builds with it (`GOTOOLCHAIN=auto`, the default). If `GOTOOLCHAIN` is `local`, it does not download: it stops with the message `go.mod requires go >= ...`. The `go` line sets only the oldest version that is permitted. It is best to build with the newest patch release (the third number: Go 1.27.5 is newer than Go 1.27.4) of a Go that is not older than this version. Install that release yourself: this automatic download gets exactly the version of the `go` line, also when a newer patch release exists. `go.mod` also permits the first release of a later Go (for example, Go 1.28.0), which can have a vulnerability that a later patch release corrects.
- **Permission for ICMP sockets on Linux.** If possible, DINIS uses an unprivileged ping socket. If this is not possible, DINIS uses a raw socket. Use one of these options:
  - Option 1, unprivileged ICMP:
    ```bash
    sudo sysctl -w net.ipv4.ping_group_range="0 2147483647"
    ```
    Linux does not keep this setting after a reboot. To keep the setting, add the line `net.ipv4.ping_group_range = 0 2147483647` to a file in `/etc/sysctl.d/`.
  - Option 2, the `CAP_NET_RAW` capability:
    ```bash
    sudo setcap cap_net_raw+ep ./dinis
    ```

  If DINIS cannot open an ICMP socket, DINIS starts the system `ping` command for each probe. For this method, the system must have the `ping` command. This method is much slower. Use it only for small installations.

  At the start, DINIS writes the method to the log (`ICMP probes use ...`). The metric `dinis_icmp_socket_info` also shows it.
- **Kernel settings for large installations.** These settings are necessary only for many hosts:
  - **Neighbor (ARP) table.** For each host in a network that the DINIS system is directly connected to, Linux keeps an ARP entry. With Docker, these are the networks of the Docker host. By default, Linux can delete old entries when the table has more than 128 entries, and it accepts a maximum of 1024 entries. Then probes can wait for a new ARP request, or fail with `neighbour table overflow` in the kernel log. If DINIS monitors more than approximately 100 directly connected hosts, set the limits higher than this number of hosts:
    ```
    net.ipv4.neigh.default.gc_thresh1 = 4096
    net.ipv4.neigh.default.gc_thresh2 = 8192
    net.ipv4.neigh.default.gc_thresh3 = 16384
    ```
  - **Connection tracking.** In a Docker bridge network, Docker translates the address of each probe (NAT). Each probed address uses a conntrack entry for 30 seconds. A discovery sweep of a large range uses many entries. Make sure that `net.netfilter.nf_conntrack_max` is much higher than `net.netfilter.nf_conntrack_count` during a sweep.
  - **Receive buffer.** DINIS requests a receive buffer of 1 MiB for its ICMP socket. Linux limits it to two times `net.core.rmem_max` (by default 416 KiB). If the metric `dinis_icmp_rx_dropped_total` increases, set `net.core.rmem_max = 1048576`.
- **Docker and Docker Compose.** These are necessary only for the installation with containers.

## Installation

### Install the standalone binary

1. Build DINIS from the source code:
   ```bash
   go build -o dinis .
   ```
2. Start DINIS:
   ```bash
   ./dinis -port 8080 -data data/dinis.json
   ```
3. Open the dashboard at `http://localhost:8080`.

**CAUTION:** Read [Security](#security) before you connect DINIS to a network that is not safe. By default, DINIS listens on all interfaces (`0.0.0.0`, which includes IPv6 if the system has IPv6) and does not use authentication.

**NOTE:** In this installation, the InfluxDB export is off. To set the export to on, use the `-influxdb-url` flag.

### Install with Docker Compose

1. Copy the example file for the environment variables:
   ```bash
   cp .env.example .env
   ```
2. Edit `.env`. Set `INFLUXDB3_TOKEN`, `DINIS_API_TOKEN`, and `INFLUXDB3_EXPLORER_SESSION_KEY`.
3. Start the containers:
   ```bash
   docker compose up -d
   ```

The stack has four containers and two start jobs:

| Service | Address | Notes |
|---|---|---|
| Nginx → DINIS | `https://<server-ip>` (port `NGINX_HTTPS_PORT`, default 443) | Dashboard and REST API, through the reverse proxy. Port `NGINX_HTTP_PORT` (default 80) only sends a redirect to HTTPS. |
| Nginx → InfluxDB 3 Explorer | `https://localhost:8888`, only on the server (`NGINX_EXPLORER_PORT`) | Admin mode with the configured connection `dinis`. **There is no login.** A plain HTTP request to this port gets a redirect to HTTPS. |
| InfluxDB 3 Core | `http://localhost:8181`, only on the server (`INFLUXDB3_PORT`) | Docker publishes this port directly on the host, not through Nginx. |
| DINIS | Only in the container network (`dinis:8080`) | Runs without root and without capabilities (user ID 10001). It can write only to `/data`. |
| dinis-data | — | Start job. It gives the files in the `dinis-data` volume to the user of DINIS, then it stops. |
| nginx-certs | — | Start job. It makes a self-signed certificate if there is no certificate, then it stops. Refer to [HTTPS certificate](#https-certificate). |

**NOTES:**

- In the Compose stack, the InfluxDB export is always on. The default value of `INFLUXDB3_URL` is `http://influxdb3:8181`.
- With `.env.example`, only programs on the server can connect to ports 8181 and 8888. Refer to [Access from other systems](#access-from-other-systems).
- If `INFLUXDB3_TOKEN` is empty, InfluxDB operates without authentication. Docker also publishes port 8181 on the host in this condition.
- `.env.example` contains a placeholder token (`apiv3_dinis_secret_token`). Replace this token with a new secret value before the first start. After the first start, refer to [Change the InfluxDB token](#change-the-influxdb-token).
- InfluxDB keeps the probe results for `INFLUXDB3_RETENTION_DAYS` days. The default is 60. Refer to [Retention and query range](#retention-and-query-range).
- Docker keeps a maximum of five log files of 10 MB for each container.
- When DINIS stops, it has 30 seconds to save its data and to send the last points to InfluxDB.
- If your Docker sets a proxy in each container (`proxies` in `~/.docker/config.json`), add `influxdb3` to `noProxy` there. DINIS uses the variables `http_proxy` and `no_proxy` for the InfluxDB export, and a proxy cannot find the name `influxdb3`. Without this entry, DINIS also sends the InfluxDB token to the proxy: if you do not trust the proxy, [change the token](#change-the-influxdb-token) after you correct `noProxy`. After the change of `noProxy`, make the containers again with `docker compose up -d --force-recreate`: a restart is not sufficient.
- Docker builds the DINIS image at the first start. If the build stops with the message `go.mod requires go >= ...`, the Go image of the build is too old. Docker can have it from an earlier build: get the new images and build again with `docker compose build --pull`, then run `docker compose up -d`. If the message comes again, the registry that your Docker uses (for example a mirror) does not have the new Go image yet.

#### Update

Read the part "Before you update" of the new version in [CHANGELOG.md](CHANGELOG.md). Then get the new version, and make the containers again:

```bash
git pull &&
docker compose pull --ignore-buildable &&
docker compose build --pull &&
docker compose up -d --force-recreate
```

- `git pull` gets the newest state of the branch `main`. To use only published versions, run `git fetch --tags && git checkout vX.Y.Z` (with the number of the version, which is on the [page of the releases](https://github.com/kljama/dinis/releases)) in place of `git pull`. `git checkout main && git pull` goes back to the branch.
- To see the version that runs, use `docker compose exec dinis dinis -version`.
- If a command stops with an error, the commands after it do not run. For example, `git pull` can stop if you changed a file of the repository. Correct the problem, then run all commands again.
- Do not use only `git pull` and `docker compose up -d`. DINIS then continues to run from the old image, and Nginx can continue to use its old configuration. Docker shows no message about it.
- The Docker volumes stay: the hosts, the aliases, the settings, and the probe results in InfluxDB. The files in `NGINX_CERT_DIR` and your `.env` also stay.
- Compare your `.env` with the new `.env.example`: a new version can have new variables or new recommended values.
- DINIS does not monitor the hosts while Docker makes the containers again.
- In earlier versions, DINIS ran as root in its container. The `dinis-data` job changes the owner of the data at the update, and no other step is necessary. If you use your own Compose file, copy the settings of the `dinis` service and the `dinis-data` job: without the job, DINIS cannot open the files of root and does not start, and without the `sysctls` entry, DINIS possibly cannot send probes. If you use a different directory for `/data`, stop DINIS (`docker compose stop dinis`), and then change the owner of the directory: `chown -R 10001:10001 <directory>`. An earlier version that still runs makes new files of root.

#### Access from other systems

`INFLUXDB3_PORT` and `NGINX_EXPLORER_PORT` can have an address before the port. `.env.example` has `127.0.0.1:8181` and `127.0.0.1:8888`: only programs on the server can connect.

- **Explorer from your computer.** Use an SSH tunnel. Then open `https://localhost:8888`:
  ```bash
  ssh -L 8888:127.0.0.1:8888 <user>@<server-ip>
  ```
  If your computer uses port 8888 for another program, use `-L 9888:127.0.0.1:8888` and open `https://localhost:9888`. The browser shows a warning if the certificate does not have the name `localhost`.
- **Grafana on another system.** InfluxDB must have your own secret token first: not an empty one, and not the public one of `.env.example`. To set or change it, refer to [Change the InfluxDB token](#change-the-influxdb-token). Then set `INFLUXDB3_PORT` to the address of the server in your network, for example `192.168.1.10:8181`, and run `docker compose up -d`. Programs on the server must then also use this address, and not `localhost`. The port has no TLS: Grafana sends the token without encryption, so do this only in a network that you trust.

A value with only a port, for example `8181`, usually opens the port on all addresses of the server. This is the value of an `.env` from an earlier version of DINIS, and an update does not change it. If no other system uses the two ports, set the values of the new `.env.example` and run `docker compose up -d`. On Linux, Docker can open a port also if a firewall such as `ufw` blocks it.

#### Network of the containers

By default, the containers use the network `172.30.0.0/24`. Change it in these two cases:

- `docker compose up` stops with the message `Pool overlaps with other one on this address space`: another Docker network on the server uses these addresses.
- Your own network uses these addresses. DINIS then cannot connect to these hosts.

Set `DINIS_SUBNET` in `.env` to a private network that nothing else uses, for example `DINIS_SUBNET=10.213.77.0/24`. If your `.env` has a value for `DINIS_TRUSTED_PROXIES`, remove the value or change it too: DINIS must trust the new network. If the value does not contain the new network, DINIS sees the address of Nginx for all users: they are one client for the [limits](#limits-for-one-client), and if you use `DINIS_ALLOWED_CLIENT_IPS`, DINIS can refuse all of them. Then make the containers again:

```bash
docker compose up -d --force-recreate
```

Do not omit `--force-recreate` if the stack runs. Without it, Docker Compose shows no error, but DINIS does not find the name `influxdb3` in the new network, and the probe results do not go to InfluxDB. The data in the Docker volumes stays.

#### Change the InfluxDB token

These steps are for the InfluxDB of the Compose stack. For a different InfluxDB, refer to [Change the token of your own InfluxDB](#change-the-token-of-your-own-influxdb).

InfluxDB keeps its first token: it reads `INFLUXDB3_TOKEN` only if it has no token with the name `admin`. **If you only change the value in `.env` later, InfluxDB keeps the old token and refuses the new one. DINIS then loses its probe results.** To change the token and keep the data:

1. If you already changed `.env` and started the containers again, put the old token back in `.env` first, and run `docker compose up -d`. Without the old token, these steps do not work. If you never set your own token, it is the one of `.env.example`. If the token was always empty, refer to the end of this section.
2. Set the new token in `.env`. It must start with `apiv3_`. Do not start the containers again yet.
3. Delete the old token. Type `yes` and press Enter, also if you see no question:
   ```bash
   docker compose exec influxdb3 sh -c 'influxdb3 delete token --token-name admin --token "$INFLUXDB3_TOKEN"'
   ```
4. Immediately after that, start the containers with the new token:
   ```bash
   docker compose up -d
   ```
5. Set the new token in Grafana and in your other clients.
6. This change does not stop other admin tokens. Refer to [Unknown admin tokens in InfluxDB](#unknown-admin-tokens-in-influxdb) to find out if other persons could have made one.

DINIS can lose the probe results between step 3 and step 4.

If InfluxDB never had a token (`INFLUXDB3_TOKEN` was always empty), there is no old token to delete: set the token in `.env` and run `docker compose up -d`.

#### Change the token of your own InfluxDB

These steps are for an InfluxDB 3 Core that is not the one of the Compose stack. If it operates without authentication, there is no token to change. If InfluxDB is not on the computer where you run the commands, or does not use the port 8181, add `--host <url>` to each command.

1. Make a second admin token with a new name. InfluxDB shows it only one time. The old token stays valid until step 4:
   ```bash
   influxdb3 create token --admin --name <new_name> --token "<old_token>"
   ```
2. Set the new token in `INFLUXDB3_TOKEN` or `-influxdb-token`, and start DINIS again. Set it also in Grafana and in your other clients that use the old token. Make sure that new probe results arrive in InfluxDB.
3. If InfluxDB starts with a token file (the option `--admin-token-file`, or its environment variable), remove this setting, and delete the file. **If you do not do this, the next start of InfluxDB can make the old token again.**
4. Stop the old token. Type `yes` to confirm. If its name is `_admin`, InfluxDB cannot delete it. Make a new value for it, which you must also keep secret:
   ```bash
   influxdb3 create token --admin --regenerate --token "<new_token>"
   ```
   If it has a different name, delete it:
   ```bash
   influxdb3 delete token --token-name <old_name> --token "<new_token>"
   ```
5. Show the names of all tokens. This change does not stop other tokens:
   ```bash
   influxdb3 show tokens --token "<new_token>"
   ```

#### HTTPS certificate

Nginx reads the certificate from two files in the directory `NGINX_CERT_DIR` (default `./docker/nginx/certs`):

| File | Contents |
|---|---|
| `tls.crt` | The server certificate in PEM format. If the CA uses intermediate certificates, add them after the server certificate in the same file. |
| `tls.key` | The private key of the server certificate in PEM format, without a password. |

At each start, the `nginx-certs` job does a check of this directory:

- If the two files exist, the job does not change them.
- If the two files are missing, the job makes a self-signed certificate (ECDSA P-256, 825 days). It uses `TLS_SELF_SIGNED_CN` and `TLS_SELF_SIGNED_SAN` from `.env`. The browser accepts the certificate only for the names and IPs in `TLS_SELF_SIGNED_SAN`, so add the name or IP that you use, for example `DNS:dinis.example.lan,IP:192.168.1.10`.
- If only one of the two files exists, the job stops with an error, and Nginx does not start.

The browser shows a warning for a self-signed certificate. This is normal.

To use a signed certificate:

1. Copy the certificate (with the intermediate certificates) to `tls.crt` and the key to `tls.key`. Replace the two files. The job gives the self-signed files to the owner of the directory, so root access is not necessary.
2. Load the new certificate:
   ```bash
   docker compose exec nginx nginx -s reload
   ```
   Nginx does a check of the configuration and the files before the reload. If a file is not correct, Nginx shows an error and continues with the old certificate.

To get a new self-signed certificate, for example after you change `TLS_SELF_SIGNED_SAN`, remove the two files and run `docker compose up -d --force-recreate nginx-certs nginx`.

**NOTE:** Do not set `NGINX_CERT_DIR` to a Let's Encrypt `live/` directory. The files in that directory are symbolic links to `../../archive/`, and the container cannot follow them. Copy the files instead.

**NOTE:** Port 8181 (InfluxDB) does not go through Nginx and has no TLS. Grafana and other clients send the InfluxDB token on this port without encryption.

## Use the REST API

### Examples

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

- To sweep only one range, send `{"cidr": "192.168.1.0/24"}` as the request body.
- If a sweep runs, DINIS puts your sweep in a queue and returns `202`.
- You can send a maximum of one request each 30 seconds. DINIS returns `429` for more requests.

Show the summary values:
```bash
curl http://localhost:8080/api/summary
```

Show the monitored hosts, one page at a time:
```bash
curl "http://localhost:8080/api/hosts?page=1&limit=50&status=up&sort=status"
```

Probe a host one time, immediately:
```bash
curl -X POST http://localhost:8080/api/hosts/192.168.1.1/ping
```

- You can probe any IPv4 address. If DINIS monitors the host, DINIS updates the status and the current latency of the host. The probe is not part of the statistics and the history of the host.
- If an exclusion rule applies to the host, DINIS only returns the result. The status of the host does not change.
- You can probe each address a maximum of one time each second. DINIS returns `429` for more probes.

Receive the real-time events (Server-Sent Events):
```bash
curl -N http://localhost:8080/api/stream
```

### Authentication

If you set `DINIS_API_TOKEN`, each `/api/*` request and each `/metrics` request must send the token in a header. Use one of these headers:

- `Authorization: Bearer <token>`
- `X-API-Key: <token>`

DINIS does not accept a token in the query string (`?token=`), and the dashboard does not read a token from its URL. Do not put the token in a URL: a proxy can write the URL to its access log.

These requests do not use authentication:

- The health checks (`/health` and `/api/health`).
- The static files of the dashboard.

To use the token in the dashboard, click the key button in the header. Then enter the token. The browser keeps the token, also after you close it. To remove the token from the browser, click the key button and then **Clear Token**.

Browsers cannot set headers for an `EventSource`. Because of this, the SSE stream uses a ticket. To open the stream, do these steps:

1. Send a request for a ticket. Send the token with this request.
2. Open the stream not more than 30 seconds after you receive the ticket.

You can use each ticket for one connection only.

```bash
TICKET=$(curl -s -X POST -H "Authorization: Bearer $DINIS_API_TOKEN" http://localhost:8080/api/stream/ticket | jq -r .ticket)
curl -N "http://localhost:8080/api/stream?ticket=$TICKET"
```

### API endpoints

| Method | Path | Description |
|---|---|---|
| `GET` | `/health`, `/api/health` | Health check. It does not use authentication. It returns `200` for the status `ok` or `degraded`, and `503` for `fail`. Refer to [Health check and metrics](#health-check-and-metrics). |
| `GET` | `/metrics` | Metrics in the Prometheus text format. If you set a token, the request must contain it. Refer to [Health check and metrics](#health-check-and-metrics). |
| `GET` | `/api/summary` | Values for all hosts: the number of hosts for each status, the average latency, the probe rate, and the subnet capacity. The probe rate gives the probes each second and the average time between two probes. |
| `GET` | `/api/stream` | Server-Sent Events stream. If you set a token, add a ticket with `?ticket=`. |
| `POST` | `/api/stream/ticket` | Gives a ticket for one stream connection. You can use the ticket for 30 seconds. The request must contain the API token header. |
| `GET` | `/api/cidrs` | Returns the configured CIDRs. |
| `POST` | `/api/cidrs` | Adds a CIDR, or replaces the CIDR with the same range. Fields: `cidr`, `description`, `enabled`, `includeNetAndBcast`, `intervalSec`. |
| `PUT` | `/api/cidrs` | Changes the fields of a CIDR. DINIS changes only the fields in the request. |
| `DELETE` | `/api/cidrs` | Deletes a CIDR (`?cidr=...` or JSON body). DINIS stops the probes to the hosts from this CIDR. DINIS keeps the promoted hosts. If DINIS does not have the CIDR, DINIS returns `404`. |
| `GET` | `/api/discovery/status` | Returns the discovery state: a sweep runs or not, the last run, the next run, and the counts. |
| `POST` | `/api/discovery/run` | Starts a discovery sweep. You can send `{"cidr": ...}` as the body. If DINIS cannot read the body, DINIS returns `400` (refer to [Request bodies](#request-bodies)) and starts no sweep. If a sweep runs, DINIS puts the new sweep in a queue and returns `202`. Maximum one request each 30 seconds. |
| `GET` | `/api/hosts` | Returns the hosts. Refer to the query parameters below. |
| `GET` | `/api/hosts/{ip}` | Returns the details of one host, with the alias and the notes. |
| `GET` | `/api/hosts/{ip}/history` | Returns the latency and loss history (`?window=1h`). Refer to [History windows](#history-windows). |
| `GET` | `/api/hosts/export` | Returns all monitored hosts as a CSV file (`?delimiter=semicolon` for semicolons). Refer to [Host aliases and notes as CSV](#host-aliases-and-notes-as-csv). |
| `POST` | `/api/hosts/import` | Sets the alias and the notes of monitored hosts from a CSV file (`?dryRun=true` only shows the result). Refer to [Host aliases and notes as CSV](#host-aliases-and-notes-as-csv). |
| `POST` | `/api/hosts/{ip}/ping` | Probes one IPv4 address immediately. Maximum one probe each second for each address. |
| `POST` | `/api/hosts/{ip}/promote` | Makes the host a static target. DINIS monitors a static target also after you delete its range. |
| `PUT`, `POST` | `/api/hosts/{ip}/meta` | Sets the alias and the notes. The request replaces both values. If a field is not in the request, its value becomes empty. If DINIS does not monitor the host, DINIS returns `404`. Refer to [Text fields](#text-fields). |
| `DELETE` | `/api/hosts/{ip}/enrollment` | Removes a discovered host or a promoted host from the monitored hosts. For a single-IP CIDR target, DINIS returns `409`. If DINIS does not have the host, DINIS returns `404`. Refer to [Remove a target](#remove-a-target). |
| `GET` | `/api/subnets/matrix` | Returns the subnet heatmap: the hosts in groups for each subnet, with the health of each block. DINIS divides ranges larger than /24 into /24 blocks. |
| `GET` | `/api/outliers` | Returns the hosts with packet loss, high latency, or high jitter (`?limit=50`, maximum 500). |
| `GET` | `/api/exclusions` | Returns the exclusion rules. |
| `POST` | `/api/exclusions` | Adds an exclusion rule, or replaces the rule with the same text. Fields: `rule` (IP or CIDR), `reason`, `enabled`. |
| `DELETE` | `/api/exclusions` | Deletes an exclusion rule (`?rule=...` or JSON body). If no rule has this text, DINIS returns `404`. |
| `GET`, `PUT`, `POST` | `/api/settings` | Reads or changes the runtime settings. Refer to [Settings](#settings). |
| `GET` | `/api/config` | Returns the configuration file: the CIDRs, the exclusion rules, and the settings. Refer to [Configuration file](#configuration-file). |
| `PUT`, `POST` | `/api/config` | Replaces the configuration with a configuration file. Refer to [Configuration file](#configuration-file). |
| `POST` | `/api/config/preview` | Shows the changes and the errors of a configuration file. DINIS changes nothing. |

#### Query parameters for `/api/hosts`

- If you send no parameters, only parameters without a value, or only `lightweight`, the response is a JSON array of all hosts, in no fixed order.
- If you send one or more of the other parameters with a value, the response is a JSON object: `{"total", "page", "limit", "totalPages", "hosts"}`.

| Parameter | Values |
|---|---|
| `page` | The page number. The first page is 1. A page after the last page contains no hosts. If the parameter has no value, DINIS uses 1. For another value that is not a whole number of 1 or more, and for a number that is too large for the computer (for example, `99999999999999999999`), DINIS returns `400`. |
| `limit` | The number of hosts on each page. The default is 50, also if the parameter has no value. The maximum is 500: a larger number gives 500, if it is not too large for the computer. The values that are wrong for `page` are also wrong for `limit`: DINIS returns `400`. The maximum and the wrong values are the same for the `limit` of `/api/outliers` (default 50). |
| `status` | `all`, `up`, `down` (all `DOWN` hosts), `pending`, `excluded`. Another value gives no hosts. |
| `search` | The text to find in the IP, the alias, the CIDR, the notes, or the exclusion reason |
| `sort` | `ip-asc`, `ip-desc`, `status`, `latency-asc`, `latency-desc`, `loss`. The default is `ip-asc`. |
| `lightweight` | If `true`, DINIS prepares the response faster. DINIS adds the recent latency list only to the hosts on the page. |

#### Request bodies

- DINIS reads the body of a request only if the request uses it. For example, `DELETE /api/cidrs?cidr=...` does not read a body.
- A JSON body is one JSON value. Only white space can come after the value. If DINIS cannot read the body, DINIS returns `400` and changes nothing.
- The maximum size of a body is 1 MB. For a CSV file and a configuration file, the maximum is 16 MB. If the body is longer, DINIS returns `413` and changes nothing. If DINIS finds an error in the JSON before it gets to the limit, DINIS returns `400`.
- Some requests have an optional body. A request without a body, or with a body of only white space, is a request with no fields.

#### Limits for one client

These limits keep the probes on time and the memory small if a client sends too many requests:

| Requests | For one client | For all clients |
|---|---|---|
| `/api/hosts`, `/api/hosts/export`, `/api/hosts/import`, `/api/config` and `/api/config/preview`, at the same time | 2 | 8 |
| Open event streams (`/api/stream`) | 64 | 256 |

- More requests of the first row wait for a maximum of 10 seconds. After that, or if 64 requests of the client wait, DINIS returns `429`. If the limit for all clients is the cause, DINIS returns `503`. The dashboard shows a message that the page is not up to date, and it requests the data again each 3 seconds.
- For more event streams, DINIS returns `429` (one client) or `503` (all clients) at once.
- If a client does not read its answer for 15 seconds, DINIS closes the connection. A slow client gets its full answer if it reads approximately 20 KB each second or more.
- A client must send the body of a request in 15 seconds. After that, DINIS closes the connection.
- A client is an IPv4 address or an IPv6 /64 network. If DINIS is behind a reverse proxy, add the proxy to `DINIS_TRUSTED_PROXIES`, and make sure that the proxy sends the address of the user (refer to [Security](#security)). Without this, all users of the proxy are one client. In the Docker Compose stack, this is set for Nginx. Nginx must also see the address of the user: with some Docker installations (for example rootless Docker), it can see one address for all users. If a different proxy is in front of this Nginx, refer to the comment in `docker/nginx/conf.d/default.conf`.
- Do not use the presets `docker` and `private` if other systems can connect to DINIS directly: such a system can send a different address with each request, and only the limits for all clients then apply to it.
- These limits do not replace a firewall: many clients together can use all places.

#### Text fields

The text fields have a maximum length:

| Fields | Maximum |
|---|---|
| The `alias` of a host, the `description` of a CIDR | 255 characters |
| The `notes` of a host, the `reason` of an exclusion rule | 2000 characters |

- If a text is too long, DINIS returns `400`. DINIS changes nothing. For the size limit of the full request, refer to [Request bodies](#request-bodies).
- The alias and the description are one line of text. DINIS changes a tab, a line break, and each other control character to a space. DINIS removes the spaces at the start and at the end. Two or more spaces become one space.
- A text must be UTF-8. In a JSON request, DINIS replaces a byte that is not UTF-8 with the character U+FFFD.
- The CSV import and the configuration file have the same limits.
- An older DINIS version had no limits. DINIS keeps a text from that version that is longer than the maximum. To change such an entry, make the text shorter: DINIS returns `400` if a request sends the long text again.

#### History windows

The `window` parameter is a Go duration, for example `30m`, `1h`, `24h`, `168h`, `720h` (30 days), or `1440h` (60 days). A Go duration has no unit for days: for `7d`, and for each other value that is not a duration of more than 0, DINIS returns `400`. The default is `1h`.

For a window of 2 hours or less, DINIS returns 1-minute rollups from memory. The timestamp of each point is the start of its minute.

For a longer window with the InfluxDB export, DINIS reads the history from InfluxDB:

- Each point contains 1 hour. For a window of more than 30 days, each point contains more hours, so that the response has a maximum of 720 points. For example, a point of a 60-day window contains 2 hours.
- The maximum window is the retention period (`INFLUXDB3_RETENTION_DAYS`), but not less than 30 days. DINIS makes a longer window shorter.
- The timestamp of each point is the start of its period. The periods start at full UTC hours.
- The first point and the last point have `"partial": true`. They contain only a part of their period.
- `p50LatencyMs`, `p95LatencyMs`, and `p99LatencyMs` are approximate percentiles of all successful probes in the point.
- `jitterMs` is the mean difference between two consecutive successful probes. The first successful probe of the window has no previous probe.
- DINIS keeps each response for 60 seconds. During this time, a request with the same host and window gets the same response.
- A window of many days reads many files in InfluxDB. The first response can take some seconds.
- If InfluxDB does not respond or returns an error, DINIS returns `502` with a short text for the cause, for example `No history: InfluxDB did not get a valid token from DINIS (status 401)`. The dashboard shows this text in the chart. The text does not have the address of InfluxDB or the text of its answer. For more details, refer to the log of DINIS: it gets a line for the first error, and then a maximum of one line each minute with the number of the errors and the last one.

For a longer window without the InfluxDB export, DINIS returns 1-hour rollups from memory and the current hour:

- The maximum window is 30 days.
- The timestamp of each point is the start of its hour.
- The point of the current hour has `"partial": true`. It contains the data up to the last full minute.
- `p50LatencyMs`, `p95LatencyMs`, and `p99LatencyMs` are the percentiles of all samples in the point. For a 1-hour point, the error is approximately 2 % of the value.
- `jitterMs` is the mean difference between two consecutive successful probes. The first difference starts at the last probe before the point. If the point has no such pair, the value is `null`.
- After a restart, the history is empty. The first 1-hour point is available shortly after the end of the first full clock hour. This point contains only the data after the start of DINIS.

The dashboard shows the windows 1 hour, 24 hours, 7 days, and 30 days. With the InfluxDB export, it also shows 60 days.

#### Probe response

`/api/hosts/{ip}/ping` returns `{"IP", "Success", "Latency", "LatencyMs", "Error", "Timestamp"}`. These keys start with a capital letter. The keys of all other endpoints start with a lowercase letter.

### Health check and metrics

`/health` (also `/api/health`) shows if the monitoring operates correctly. It does not use authentication. The Docker health check of the DINIS container uses it.

| Status | HTTP status | Meaning |
|---|---|---|
| `ok` | `200` | DINIS probes all hosts on schedule. |
| `degraded` | `200` | DINIS probes, but there is a problem. The probes of failing hosts are more than 5 minutes late (for example, during a large outage). Or the InfluxDB export has data in its buffer, and no write was successful for 2 minutes. |
| `fail` | `503` | The monitoring does not operate. The probe engine does not run, or the probes of hosts that reply are more than 2 minutes late. Then the probe capacity is too low or the engine is stuck. |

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
| `dinis_health_status` | The result of the health check: `0` ok, `1` degraded, `2` fail. |
| `dinis_hosts{status}` | The monitored hosts for each status (`up`, `down`, `pending`, `excluded`). |
| `dinis_probe_rate_per_second` | The planned probes each second. |
| `dinis_probes_total`, `dinis_probe_failures_total` | The scheduled probes and the probes without a reply since the start. |
| `dinis_probe_local_errors_total` | The probes that failed because of the DINIS system (for example, no free buffer space). DINIS does not count them as packet loss. |
| `dinis_probe_late_replies_total` | The echo replies that arrived after their probe ended, and duplicate replies. |
| `dinis_icmp_socket_info{mode}` | How DINIS sends probes: `ping_socket`, `raw_socket`, or `ping_command`. |
| `dinis_icmp_rx_dropped_total` | The packets that Linux dropped because the receive buffer of the ICMP socket was full. |
| `dinis_probe_workers`, `dinis_probe_workers_busy` | The probe workers, and the probes that run now. |
| `dinis_probe_schedule_lag_seconds{queue}` | The time that the most overdue probe waits for a worker. `healthy`: hosts that reply. `suspect`: hosts whose last probe failed. |
| `dinis_last_probe_timestamp_seconds` | The end of the last scheduled probe (Unix time). |
| `dinis_history_hosts`, `dinis_history_hosts_max` | The hosts with a latency history in memory, and the limit (`maxMetricHosts`). |
| `dinis_history_samples_dropped_total` | The probe results without a history, because the limit was reached. |
| `dinis_discovery_running`, `dinis_discovery_last_run_timestamp_seconds` | `1` while a discovery sweep runs, and the end of the last sweep. |
| `dinis_sse_clients` | The open dashboard event streams. |
| `dinis_influxdb_buffer_bytes` | The probe data that InfluxDB has not stored yet. |
| `dinis_influxdb_write_errors_total` | The InfluxDB writes and database setups that failed after all retries. |
| `dinis_influxdb_lines_dropped_total` | The probe results that DINIS did not write to InfluxDB (buffer full, or refused by InfluxDB). |
| `dinis_influxdb_database_ready` | `1` when the database has its retention period. |
| `dinis_influxdb_last_write_timestamp_seconds` | The last successful InfluxDB write (Unix time). |
| `dinis_build_info{version}`, `dinis_start_time_seconds` | The version and the start time of DINIS. |
| `go_goroutines`, `go_memstats_heap_alloc_bytes`, `go_memstats_sys_bytes` | The Go runtime values. |

The `dinis_influxdb_*` metrics are only available if the InfluxDB export is on.

### Host aliases and notes as CSV

`GET /api/hosts/export` gives all monitored hosts as a CSV file. The columns are `ip`, `alias`, `notes`, `subnet`, `status`, `static`, and `last_reply`.

- The file starts with a UTF-8 byte order mark. Excel then shows special characters (for example umlauts) correctly.
- Add `?delimiter=semicolon` to get semicolons in place of commas. Excel with a comma as the decimal separator (for example, German) expects semicolons.
- In the dashboard, click **Export CSV** in the explorer view. The dashboard selects the delimiter from the language settings of the browser.

`POST /api/hosts/import` sets the alias and the notes of monitored hosts from a CSV file. Send the file as the request body.

- The file must have an `ip` column, and an `alias` column, a `notes` column, or both. DINIS ignores all other columns. Thus you can edit an exported file and import it again.
- The delimiter can be a comma or a semicolon. DINIS finds the delimiter in the first line.
- If a column is not in the file, the value does not change. An empty cell deletes the value.
- If an IP address is in more than one row, the last row applies.
- DINIS ignores rows with an IP address that it does not monitor, and rows that it cannot read. The response shows these rows (a maximum of 100 for each type).
- The file must be a UTF-8 file. DINIS cannot read a row if its alias or its notes are not UTF-8, or if they are too long. Refer to [Text fields](#text-fields). If the response shows `is not UTF-8` for rows with special characters (for example umlauts), save the file as UTF-8 and import it again.
- With `?dryRun=true`, DINIS only shows the result. It changes nothing.
- The maximum file size is 16 MB.
- In the dashboard, click **Import CSV** in the explorer view. The dashboard shows the result of a dry run first. Then you confirm the import.

```bash
curl -o dinis-hosts.csv "http://localhost:8080/api/hosts/export?delimiter=semicolon"
curl -X POST -H "Content-Type: text/csv" --data-binary @dinis-hosts.csv "http://localhost:8080/api/hosts/import?dryRun=true"
curl -X POST -H "Content-Type: text/csv" --data-binary @dinis-hosts.csv "http://localhost:8080/api/hosts/import"
```

The response shows the number of rows, of changed hosts (`updated`), and of hosts without a change (`unchanged`). It also shows the ignored rows (`unknown`, `invalid`).

### Configuration file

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
- A setting that is not in the file keeps its value. DINIS changes values that are out of range to the nearest permitted value, as for `/api/settings`.
- `schemaVersion` tells which defaults the file was written with. A file without `schemaVersion` is from a DINIS version before 2. If such a file has `downProbeIntervalSec` set to `300` (the old default), DINIS uses the current default `0`, and the preview lists this under `notes`. Thus you can import an old file after an upgrade without changes to it. To keep the back-off at 300 seconds with a file that you write yourself, add `"schemaVersion": 2`.
- If a deleted CIDR is a single IP address, DINIS also deletes its static host.
- CIDRs and rules that stay keep their creation time.
- For each new enabled CIDR, DINIS starts a discovery sweep if `autoDiscovery` is `true`.
- A description or a reason that is too long is an error. Refer to [Text fields](#text-fields).
- If the file has an error, DINIS returns `400` with the list of errors. DINIS changes nothing.

`POST /api/config/preview` shows the changes and the errors of a file. DINIS changes nothing. The response lists the added, the deleted, and the changed CIDRs and rules, the changed settings, and the old defaults that DINIS replaced (`notes`).

```bash
curl -o dinis-config.json http://localhost:8080/api/config
curl -X POST -H "Content-Type: application/json" --data-binary @dinis-config.json http://localhost:8080/api/config/preview
curl -X PUT -H "Content-Type: application/json" --data-binary @dinis-config.json http://localhost:8080/api/config
```

In the dashboard, open the settings and use **Export** or **Import** in the section **Configuration File**. The dashboard shows the changes first. Then you confirm the import.

### Remove a target

The procedure is different for each type of target.

**Single-IP target (a `/32` CIDR entry):**

- To remove the target, delete its CIDR entry.
- To stop the probes but keep the settings, disable the CIDR entry. If an enabled larger CIDR also contains the address, DINIS continues to monitor the host as part of that range.
- You cannot un-enroll this target. DINIS returns `409` and makes no change.

**Host that a discovery sweep found in a larger CIDR:**

- When you delete or disable the CIDR, DINIS stops the probes to all hosts from that CIDR.
- To stop the probes to one host permanently, add an exclusion rule for the host.
- If you un-enroll the host (`DELETE /api/hosts/{ip}/enrollment`), the next discovery sweep can find the host again.

**Promoted host:**

- DINIS keeps a promoted host when you delete or disable its range.
- To remove a promoted host, un-enroll it. If the host is in a configured range and replies, the next discovery sweep adds it again as a normal host. To prevent this, add an exclusion rule.
- If you promote a single-IP target, nothing changes. DINIS removes the target when you delete its CIDR entry.

### Settings

`GET /api/settings` returns the current values. `PUT` or `POST` changes the values. If a field is not in the request, DINIS keeps its current value.

If a value is out of range, DINIS uses the nearest value in the range. If `timeoutMs`, `failThreshold`, `concurrency`, or `maxMetricHosts` is zero or negative, DINIS uses the default value.

| Field | Default | Range | Description |
|---|---|---|---|
| `intervalSec` | `60` | 0.5–3600 | The default probe interval for each host. A CIDR can have a different interval. |
| `timeoutMs` | `1000` | 1–30000 | The probe timeout. For scheduled probes, the maximum is 90 % of the probe interval of the host. Refer to [Probe schedule](#probe-schedule). |
| `failThreshold` | `2` | 1–100 | The number of failed probes in sequence before the status changes to `DOWN`. |
| `recoveryThreshold` | `2` | 1–100 | The number of replies in sequence before a `DOWN` host changes to `UP`. With `1`, the host is `UP` at the first reply. |
| `concurrency` | `1000` | 1–10000 | The number of probes at the same time. DINIS uses a new value immediately. A data file from an earlier version with the earlier default `100` changes to `1000`. |
| `discoveryIntervalMin` | `240` | 0–525600 | The minutes between two automatic discovery sweeps. `0` stops the automatic sweeps. The maximum is 365 days. |
| `autoDiscovery` | `true` | — | If `true`, DINIS starts a sweep when DINIS starts and when you add a CIDR. |
| `maxMetricHosts` | `10000` | 500–500000 | The maximum number of hosts with a latency history. |
| `downProbeIntervalSec` | `0` | 0–86400 | The probe interval for hosts that are `DOWN` for longer than this time. `0` (default) probes `DOWN` hosts at their normal interval. Refer to [Probe capacity during outages](#probe-capacity-during-outages). |
| `confirmProbeSec` | `10` | 0–3600 | After a failed probe, the time until DINIS probes the host again. `0` probes at the next time slot. Refer to [Probe schedule](#probe-schedule). |

DINIS saves the settings in the data file. If you set `-max-metric-hosts` or `DINIS_MAX_METRIC_HOSTS`, this value replaces `maxMetricHosts` at each start. The range of `maxMetricHosts` applies to this value.

At the start, DINIS brings each saved setting into its range. A saved value can be out of range if you changed the data file, or if an earlier version of DINIS saved a value of `-max-metric-hosts` that was out of range. DINIS writes the new values to the data file, and it writes each change to the log. Then the API and the data file show the values that DINIS uses.

### Live events (SSE)

`/api/stream` sends these events:

| Event | Description |
|---|---|
| `summary_update` | Each second. The content is the same as `/api/summary`. |
| `host_state_change` | The status of a host changed, for example from `UP` to `DOWN`. |
| `discovery_started`, `discovery_completed` | A discovery sweep started or stopped. |
| `desync` | The client did not receive some events. The client must load all data again. |

DINIS also sends a keepalive comment each 15 seconds.

## Configuration

### Command-line flags

| Flag | Environment variable | Default | Description |
|---|---|---|---|
| `-port` | `DINIS_PORT` | `8080` | The HTTP port for the API and the dashboard, 0 to 65535. With `0`, the system gives DINIS a free port, and the log shows it. For another number, DINIS does not start. |
| `-host` | `DINIS_HOST` | `0.0.0.0` | The HTTP listen address. The default is all interfaces. With `0.0.0.0`, DINIS also accepts IPv6 connections if the system has IPv6. An IPv6 address can have brackets or not: `::1` and `[::1]` are the same. If DINIS cannot listen on this address and the port, it does not start. |
| `-data` | `DINIS_DATA` | `data/dinis.json` | The path of the JSON data file. If the file does not exist, DINIS makes the file and adds the default targets. |
| `-static` | `DINIS_STATIC` | `""` | A directory with dashboard files. DINIS uses these files in place of the built-in files, and it sends no `Content-Security-Policy` for them. |
| `-api-token` | `DINIS_API_TOKEN` | `""` | The API token. If it is empty, the API does not use authentication. |
| `-allowed-hosts` | `DINIS_ALLOWED_HOSTS` | `""` | A list of accepted `Host` header values, with commas between the items. This gives protection against DNS rebinding. DINIS always accepts `localhost`, `127.0.0.1`, and `::1`. The value `*` accepts all hosts. If the value has no item (for example `,`), DINIS does not start. |
| `-allowed-client-ips` | `DINIS_ALLOWED_CLIENT_IPS` | `""` | A list of client IPs and CIDRs that can use the dashboard and the API, with commas between the items. DINIS always accepts loopback addresses. If an item is not an IP address or a CIDR, or if the value has no item (for example `,`), DINIS does not start. |
| `-trusted-proxies` | `DINIS_TRUSTED_PROXIES` | `""` | A list of proxy IPs and CIDRs, with commas between the items. DINIS trusts the `X-Forwarded-For`, `X-Real-IP`, and `X-Forwarded-Host` headers from these proxies. The presets `docker` and `private` are the same. They trust all private ranges and loopback ranges. If an item is not valid, DINIS does not start. If the value has no item (for example `,`), DINIS trusts no proxy. Refer to [Security](#security). |
| `-allowed-origins` | `DINIS_ALLOWED_ORIGINS` | `""` | A list of accepted origins of other web pages, with commas between the items, for example `https://dashboard.example.net`. A page of an accepted origin can read the API in the browser (CORS) and can change data. DINIS always accepts origins with the same host and port. DINIS also accepts `localhost` and `127.0.0.1` origins on all ports. The value `*` accepts all origins. If the value has no item (for example `,`), the list accepts no origin. Refer to [Requests from other web pages](#requests-from-other-web-pages). |
| `-max-metric-hosts` | `DINIS_MAX_METRIC_HOSTS` | `0` | The maximum number of hosts with a latency history (500–500000). `0` keeps the saved setting. The default of the saved setting is 10,000. A different value replaces the saved setting at each start. If the value is out of range, DINIS uses the nearest value in the range and writes a line to the log. DINIS ignores a negative value and writes a line to the log. |
| `-influxdb-url` | `INFLUXDB3_URL` | `""` | The URL of InfluxDB 3 Core, for example `http://localhost:8181`. If it is empty, the export is off. In a user name or a password, write each special character as a percent code, for example `%25` for `%`, `%23` for `#`, `%2F` for `/`, `%3F` for `?` and `%3A` for `:`. In a path, write `@` as `%40`. If the form of the URL is not correct, DINIS does not start, and the log gives the cause. The log does not show the user name and the password. |
| `-influxdb-bucket` | `INFLUXDB3_BUCKET` | `dinis` | The name of the InfluxDB database. |
| `-influxdb-token` | `INFLUXDB3_TOKEN` | `""` | The InfluxDB token. DINIS sends it as `Authorization: Bearer`. |
| `-influxdb-retention-days` | `INFLUXDB3_RETENTION_DAYS` | `60` | The retention period in days that DINIS sets on the InfluxDB database. `0` does not change the database. Refer to [Retention and query range](#retention-and-query-range). |
| `-version` | — | `false` | Shows the version, then DINIS stops. |

The value of a flag on the command line is first: DINIS then does not use the environment variable of that flag. An empty environment variable is the same as no variable.

In a container, set the port and the listen address with `DINIS_PORT` and `DINIS_HOST`, not with the flags. The health check of the Docker image reads these variables, and it cannot see the flags: if the port of `-port` is not the port of `DINIS_PORT`, Docker shows the container as `unhealthy`. The same applies to the port `0`. For `DINIS_HOST`, use an address and not a name that has an IPv4 and an IPv6 address: DINIS listens on only one of them, and the health check can ask the other one. (`localhost` works.)

`DINIS_PORT`, `DINIS_MAX_METRIC_HOSTS` and `INFLUXDB3_RETENTION_DAYS` must be whole numbers. DINIS reads digits, with a sign before them or not: `60` is a whole number for DINIS, and `60d`, `60.0` and `0x3C` are not. At the start, DINIS checks each of these three variables, unless the flag of the variable is on the command line. It checks `INFLUXDB3_RETENTION_DAYS` also if the InfluxDB export is off. If DINIS cannot read a value, or if the value is a whole number that is too large or too small for the computer (for example, `99999999999999999999`), DINIS does not start, and the log gives the variable and the value.

DINIS also does not start if it cannot read the value of `-port`, `-max-metric-hosts` or `-influxdb-retention-days` as a whole number (for example, `-port 80a` or `-port 80.0`), or if the number is too large or too small for the computer. These three flags also read the whole number forms of the Go language: `0x1F90` is 8080, and `010` is the octal number 8, so `08` is not a number for these flags. In a variable, `010` is 10.

### Environment variables for Docker Compose

In the Compose stack, DINIS always uses port 8080 in its container, and Nginx sends the requests to this port. The stack does not read `DINIS_PORT` from `.env`. Do not change the port in an override file: Nginx does not follow it. To change the port for the browser, set `NGINX_HTTPS_PORT`.

| Variable | Default | Description |
|---|---|---|
| `NGINX_HTTP_PORT` | `80` | The plain HTTP host port. It only sends a redirect to HTTPS on port 443. |
| `NGINX_HTTPS_PORT` | `443` | The HTTPS host port for the dashboard and the REST API, through Nginx. If you change it, the redirect from port 80 does not go to the correct port. |
| `NGINX_EXPLORER_PORT` | `8888` (`.env.example`: `127.0.0.1:8888`) | The HTTPS host port for InfluxDB 3 Explorer, through Nginx. It can have an address before the port. Refer to [Access from other systems](#access-from-other-systems). |
| `NGINX_CERT_DIR` | `./docker/nginx/certs` | The directory with `tls.crt` and `tls.key`. Refer to [HTTPS certificate](#https-certificate). |
| `TLS_SELF_SIGNED_CN` | `localhost` | The common name of the self-signed certificate. |
| `TLS_SELF_SIGNED_SAN` | `DNS:localhost,IP:127.0.0.1` | The names and IPs of the self-signed certificate. |
| `INFLUXDB3_PORT` | `8181` (`.env.example`: `127.0.0.1:8181`) | The host port for InfluxDB 3 Core (HTTP API and Flight SQL). Docker publishes this port directly. It can have an address before the port. Refer to [Access from other systems](#access-from-other-systems). |
| `DINIS_DATA` | `/data/dinis.json` | The path of the data file in the container, on the `dinis-data` volume. It must be in `/data`: DINIS cannot write to other directories, and it then does not start. |
| `DINIS_API_TOKEN` | `""` | The API token. If it is empty, the API does not use authentication. |
| `DINIS_ALLOWED_HOSTS` | `""` | The accepted `Host` header values. |
| `DINIS_ALLOWED_CLIENT_IPS` | `""` | The client IPs and CIDRs that can use DINIS. |
| `DINIS_SUBNET` | `172.30.0.0/24` | The network of the containers. Refer to [Network of the containers](#network-of-the-containers). |
| `DINIS_TRUSTED_PROXIES` | `DINIS_SUBNET` | The trusted proxies. The default is the network of the Compose stack, where Nginx operates. If you set a value, it must also contain this network. |
| `DINIS_ALLOWED_ORIGINS` | `""` | The accepted origins of other web pages. |
| `DINIS_MAX_METRIC_HOSTS` | `""` | The maximum number of hosts with a latency history (500–500000). If it is empty, DINIS keeps the saved setting. If it is not a whole number, DINIS does not start. |
| `INFLUXDB3_URL` | `http://influxdb3:8181` | The InfluxDB endpoint. In Docker Compose, the export is on by default. The Explorer connection also uses this value. If the form of the URL is not correct, DINIS does not start. |
| `INFLUXDB3_BUCKET` | `dinis` | The name of the InfluxDB database. The Explorer connection also uses this value. |
| `INFLUXDB3_TOKEN` | `""` | The InfluxDB admin token. InfluxDB accepts only tokens that start with `apiv3_`. The Explorer connection also uses this value. **If the token is empty, InfluxDB operates without authentication.** A later change needs more steps: refer to [Change the InfluxDB token](#change-the-influxdb-token). |
| `INFLUXDB3_NODE_ID` | `dinis-node` | The node identifier of InfluxDB 3. |
| `INFLUXDB3_RETENTION_DAYS` | `60` | The number of days that InfluxDB keeps the probe results. All of these days stay available for queries. The `influxdb3` service also reads this value. With a value that is not a whole number, such as `60d`, InfluxDB and DINIS do not start. InfluxDB also does not start with a number of more than 15 digits (zeros before the number do not count). The log of the `influxdb3` service gives the value. `0` does not change the database. Refer to [Retention and query range](#retention-and-query-range). |
| `INFLUXDB3_EXPLORER_SESSION_KEY` | `""` | The session key of InfluxDB 3 Explorer. Explorer keeps its saved settings only while this key does not change. If it is empty, Docker Compose uses a fixed default key. |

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
| Time | — | ns | The time when the probe was complete. |

InfluxDB does not accept all texts as a tag. Thus the `alias` tag has no backslashes at the end, and it has a space in place of each control character.

DINIS sends the points to InfluxDB in batches. DINIS sends a batch each 5 seconds or after 100 points. If InfluxDB is not available, DINIS keeps a maximum of 10 MB of points and sends them again later. If this buffer is full, DINIS drops the new points. If a write fails and its points no longer fit in the buffer, DINIS drops the oldest of them. During a write, new points can come to the buffer, so `dinis_influxdb_buffer_bytes` can be above 10 MB for a short time.

A failed probe has `latency_ms = 0`. Because of this, use only the points with `success = 1` for latency charts. Example SQL query:

```sql
SELECT time, ip, latency_ms
FROM icmp_probe
WHERE success = 1 AND time > now() - INTERVAL '1 hour'
ORDER BY time
```

The packet loss of a host in a time bucket is `1 - avg(success)`.

### Retention and query range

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

**NOTE:** A query over many days reads many files. For example, a query over 60 days reads up to 17,280 files. Such a query is slow and uses much memory in the InfluxDB container. The 30-day and 60-day windows of the dashboard chart are such queries. DINIS keeps each response for 60 seconds.

### InfluxDB 3 Explorer

Use InfluxDB 3 Explorer to examine the tables and to run SQL queries without Grafana. Open `https://localhost:8888` in a browser on the server, or use an SSH tunnel. Refer to [Access from other systems](#access-from-other-systems).

In the Docker Compose stack, Explorer starts with a configured connection named `dinis`. It is not necessary to configure this connection manually. The connection uses these values from `.env`:

| Explorer value | Variable in `.env` | Default |
|---|---|---|
| Server name | — | `dinis` |
| Server URL | `INFLUXDB3_URL` | `http://influxdb3:8181` |
| Token | `INFLUXDB3_TOKEN` | empty |
| Database | `INFLUXDB3_BUCKET` | `dinis` |

Docker Compose gives these values to the Explorer container as the environment variables `DEFAULT_SERVER_NAME`, `DEFAULT_INFLUX_SERVER`, `DEFAULT_API_TOKEN`, and `DEFAULT_INFLUX_DATABASE`. After you change a value in `.env`, run `docker compose up -d` again. For the token, refer to [Change the InfluxDB token](#change-the-influxdb-token).

Explorer keeps its settings and saved connections on the `influxdb-explorer-data` volume. After a restart, Explorer can read these settings only with the same session key. Set `INFLUXDB3_EXPLORER_SESSION_KEY` in `.env` one time, and do not change it. To make a key, use `openssl rand -hex 32`. If the variable is empty, Docker Compose uses a fixed default key.

**CAUTION:** Limit the access to port 8888. The Explorer operates in admin mode and has no login. The configured connection uses the InfluxDB admin token. Because of this, all persons who can connect to port 8888 have admin access to InfluxDB.

### Connect an external Grafana instance

The URL of InfluxDB depends on the location of Grafana. The table is for the ports of `.env.example`:

| Location of Grafana | URL |
|---|---|
| On another system | `http://<server-ip>:8181`. Open the port for it first. Refer to [Access from other systems](#access-from-other-systems). |
| On the server, not in a container, or in a container with the host network | `http://localhost:8181` |
| In a container of its own on the server | `http://influxdb3:8181`. Connect the container to the network of the stack first: `docker network connect dinis_default <grafana-container>`. The name of the network starts with the name of the directory of `docker-compose.yml`; `docker network ls` shows it. Do this again each time you make the Grafana container again, or add the network to the Compose file of Grafana as an external network. |

DINIS trusts the containers in the network of the stack as proxies (`DINIS_TRUSTED_PROXIES`), and they can connect to InfluxDB Explorer, which has no login. Connect only containers that you trust.

Use option A if possible.

#### Option A: Native InfluxDB 3 with Flight SQL

1. In Grafana, go to **Connections** > **Data Sources** > **Add data source**.
2. Select **InfluxDB**.
3. Set these values:
   - **Query Language:** `SQL`
   - **URL:** the URL from the table above
   - **Database:** `dinis`, or the value of `INFLUXDB3_BUCKET`
   - **Token:** the value of `INFLUXDB3_TOKEN`
   - **Insecure Connection:** **ON**. This value is necessary for HTTP/2 without TLS.
4. Click **Save & test**.

#### Option B: InfluxQL compatibility mode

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

### Alerts with Grafana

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

## Security

To report a vulnerability, refer to [SECURITY.md](SECURITY.md).

The default settings are for a safe test network. Before you use DINIS on a different network, do these steps:

- **Set `DINIS_API_TOKEN`.** If you do not set a token, all persons who can connect to the dashboard can change the CIDRs, the exclusions, and the settings. They can also make DINIS ping any address.
- **Set `DINIS_ALLOWED_HOSTS` to the host names that you use for DINIS.** This gives protection against DNS rebinding attacks from web pages in the browser of an operator.
- **Set `DINIS_TRUSTED_PROXIES` to the address of your proxy.** DINIS reads the address of the client from the `X-Forwarded-For` header of a trusted proxy, and it uses this address for the `DINIS_ALLOWED_CLIENT_IPS` filter and for the [limits for one client](#limits-for-one-client).
  - The proxy must replace the `X-Forwarded-For` header of the client with the address that it sees. For Nginx, use `proxy_set_header X-Forwarded-For $remote_addr;`. It is not sufficient to set only `X-Real-IP`: DINIS uses that header only if `X-Forwarded-For` is missing or empty, and Nginx sends the `X-Forwarded-For` header of the client without a change if you do not set it. A client can then send a false address.
  - If the proxy adds the address to the header, or adds a second header line (for example HAProxy with `option forwardfor`), DINIS reads the list from the end and uses the first address that is not a trusted proxy. If two proxies are in a row, `DINIS_TRUSTED_PROXIES` must have the addresses of both: if it has only the last one, DINIS uses the address of the outer proxy for all users. If all addresses are trusted proxies, DINIS uses the first one of the list. If DINIS finds an item that is not an address (for example `unknown`), it does not know the client, and `DINIS_ALLOWED_CLIENT_IPS` refuses the request.
  - The filter always permits the loopback addresses of the server. If the proxy connects to DINIS from such an address and sends no address of the client, all of its users pass the filter.
  - The proxy must also replace the `X-Forwarded-Host` header of the client. DINIS uses this header in place of the `Host` header. If the proxy sends the header of the client, `DINIS_ALLOWED_HOSTS` gives no protection. For Nginx, use `proxy_set_header X-Forwarded-Host $http_host;`. For HAProxy, use `http-request set-header X-Forwarded-Host %[req.hdr(Host)]`.
  - The `docker` and `private` presets trust all private addresses. A client with a private address can then send a false `X-Forwarded-For` header and pass the filter. This is possible if the client can connect to DINIS directly, or if the proxy adds its address to the header of the client and does not replace the header.
  - In the Docker Compose stack, the default is the Compose network (`DINIS_SUBNET`, `172.30.0.0/24`). Nginx replaces the `X-Forwarded-For` header of the client with the address that it sees.
  - In some Docker configurations (for example rootless Docker), Nginx sees the same Docker address for all clients. If you set `DINIS_ALLOWED_CLIENT_IPS` in such a configuration, DINIS refuses all clients.
  - If a different proxy is in front of Nginx, Nginx sees the address of that proxy. Refer to the comment in `docker/nginx/conf.d/default.conf`.
- **Protect InfluxDB.**
  - Set a strong `INFLUXDB3_TOKEN`. Do not use the placeholder from `.env.example`. Set the token before the first start: a later change needs more steps. Refer to [Change the InfluxDB token](#change-the-influxdb-token).
  - If you do not set a token, InfluxDB accepts reads and writes without authentication.
  - Use `127.0.0.1:8181` or one address of your network for `INFLUXDB3_PORT`. With only `8181`, Docker usually publishes the port on all interfaces. Refer to [Access from other systems](#access-from-other-systems).
  - After an update from an earlier version, look for unknown admin tokens. Refer to [Unknown admin tokens in InfluxDB](#unknown-admin-tokens-in-influxdb).
- **Limit the access to port 8888.** Use `127.0.0.1:8888` for `NGINX_EXPLORER_PORT`. The InfluxDB Explorer has no login, and its configured connection uses the admin token.

### Unknown admin tokens in InfluxDB

InfluxDB gives an admin token with the name `_admin` to the first client that asks for it, without authentication. In earlier versions of the Compose stack, each system that could connect to port 8181 could get full access to InfluxDB in this way, also if `INFLUXDB3_TOKEN` was set. Now the `influxdb3` service makes this token itself at its first start and does not keep it. InfluxDB then refuses such a request.

If a client already made the token before the update, that client still has access. The log then has a warning at each start:

```bash
docker compose logs influxdb3 | grep "influxdb3: WARNING"
```

Other persons could have made an admin token in each of these cases:

- The log has the warning about `_admin`.
- They could connect to port 8888. Explorer has no login and uses the admin token, so they did not have to know the token.
- They could connect to port 8181, and they could know the token of `INFLUXDB3_TOKEN`, for example the public one of `.env.example`. The log has no warning in this case.

If one of the cases applies, or if you are not sure, do these steps in this order:

1. Close the two ports for other persons: set `INFLUXDB3_PORT=127.0.0.1:8181` and `NGINX_EXPLORER_PORT=127.0.0.1:8888` in `.env`, and run `docker compose up -d`.
2. If other persons could know the token of `INFLUXDB3_TOKEN`, or if you are not sure, do steps 1 to 5 of [Change the InfluxDB token](#change-the-influxdb-token).
3. Make a new `_admin` token and do not keep it. The old one then does not work. Type `yes` and press Enter, also if you see no question:
   ```bash
   docker compose exec influxdb3 sh -c 'influxdb3 create token --admin --regenerate --token "$INFLUXDB3_TOKEN" > /dev/null && touch "/var/lib/influxdb3/data/$INFLUXDB3_NODE_ID/.dinis-admin-token-made"'
   ```
4. Show all tokens. Only `admin` (the token of `INFLUXDB3_TOKEN`), `_admin`, and tokens that you made must be there:
   ```bash
   docker compose exec influxdb3 sh -c 'influxdb3 show tokens --token "$INFLUXDB3_TOKEN"'
   ```
5. Delete each unknown token:
   ```bash
   docker compose exec influxdb3 sh -c 'influxdb3 delete token --token-name <name> --token "$INFLUXDB3_TOKEN"'
   ```
6. If a Grafana on another system uses InfluxDB, open port 8181 for it again. Refer to [Access from other systems](#access-from-other-systems).

If you made the `_admin` token yourself and use it, step 3 also stops your token. Use the token of `INFLUXDB3_TOKEN` in its place.

If `INFLUXDB3_TOKEN` is empty, InfluxDB has no authentication: each client can read and write the data, but InfluxDB refuses to make or change tokens.

### Files and scripts of the dashboard

The built-in dashboard loads all its files from DINIS, also the fonts. It needs no connection to the internet.

After an update of DINIS, load the page again in each browser where the dashboard is open. A page that stays open continues to run the program of the old version.

DINIS sends a `Content-Security-Policy` with the built-in dashboard. The browser then does not run a script in the HTML code of the page, and it does not run a script file of another site. This policy gives no protection against a proxy in front of DINIS: the browser runs each script file that comes from the address of the dashboard, also if the proxy made it.

### Requests from other web pages

A web page of a different site can send requests to DINIS from the browser of an operator. The browser has network access to DINIS, also when the site does not. DINIS has these protections:

- **Requests that change data.** DINIS refuses a `POST`, `PUT`, or `DELETE` request with the status `403` if a browser sent it from a page of a different origin. This is a protection against cross-site request forgery. The dashboard, `curl`, and scripts are not browser pages of a different origin, so DINIS accepts their requests.
- **Requests that read data.** DINIS sends the answer, but the browser does not give it to the page, because DINIS sends no CORS headers for the origin of the page.
- **Accepted origins.** A page of an origin in `DINIS_ALLOWED_ORIGINS` can read and change data. DINIS also accepts pages on `localhost`. Do not use the value `*` without `DINIS_API_TOKEN`.

The browser tells DINIS in the `Sec-Fetch-Site` header if a request comes from a page of a different origin. A browser does not send this header to a plain HTTP address, and an old browser never sends it. DINIS then compares the `Origin` header with the host of the request. Capital and small letters are equal in this comparison. The default port (80 for `http`, 443 for `https`) can be there or not.

For this comparison behind a reverse proxy, DINIS must know the host that the browser used. The proxy must do one of these things:

- It sends the `Host` header of the client, with the port.
- It sends the `X-Forwarded-Host` header, and the address of the proxy is in `DINIS_TRUSTED_PROXIES`.

If the proxy does none of them, and the browser uses plain HTTP, DINIS refuses the changes that you make in the dashboard. You can then also add the address of the dashboard to `DINIS_ALLOWED_ORIGINS`. The Nginx configuration of the Docker Compose stack sends the two headers.

## Project structure

```
.
├── CHANGELOG.md          # The changes of each version, and what to do before an update
├── SECURITY.md           # How to report a vulnerability
├── main.go               # Entry point. Reads the flags and the environment variables, and connects the components.
├── Dockerfile            # Multi-stage build with an Alpine runtime image
├── .dockerignore         # The Docker build gets only go.mod, the Go files of this directory, and pkg/
├── docker-compose.yml    # DINIS, InfluxDB 3 Core, InfluxDB 3 Explorer, and Nginx
├── .env.example          # Template for the Docker Compose settings. Copy it to .env.
├── docker/
│   ├── influxdb3/        # Start script of the InfluxDB service. It sets the limits for the retention period.
│   └── nginx/            # Configuration of the Nginx reverse proxy. certs/ holds tls.crt and tls.key.
├── data/                 # Default directory for the data file and the state file
├── verify_e2e.py         # End-to-end API test script. CI runs it on the Compose stack.
├── scripts/              # Test scripts: the ICMP tests in a network namespace, the proxy headers of Nginx, the start script and the admin tokens of InfluxDB, the health check and the user of the DINIS container. go-line.sh raises the oldest permitted Go release. bench-compare.sh compares the benchmarks of two commits (benchgate/ has the limits).
├── docs/adr/             # Decisions about the project, with their reasons
├── tools/                # The versions of staticcheck and govulncheck for CI. A Go module of its own: DINIS has no dependency.
├── .github/workflows/    # CI: gofmt, go vet, staticcheck, govulncheck, tests with the race detector and for a 32-bit platform, configuration checks, end-to-end test, benchmarks of a pull request against its base. go-line.yml opens a pull request if the oldest permitted Go release has a vulnerability.
└── pkg/
    ├── influxdb/         # InfluxDB 3 exporter for line protocol, with batches. SQL queries for the long history windows.
    ├── network/          # CIDR parser, IP expansion, exclusion rules
    ├── pinger/           # ICMP sockets, probe engine, probe schedule for each host, UP and DOWN status
    ├── server/           # Coordinator for the engine, the discovery, and the storage. REST API, SSE, health check, metrics, CSV and configuration file.
    │   └── web_dist/     # Built-in web dashboard. fonts/ has the fonts Inter and JetBrains Mono with their licenses (SIL Open Font License 1.1).
    ├── store/            # Data file and state file with atomic writes, lock for one process
    └── timeseries/       # Latency history in memory, rollups, outlier detection
```
