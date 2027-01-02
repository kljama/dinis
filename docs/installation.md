# Installation

This manual is for the person who installs, updates and backs up DINIS. Back to the [README](../README.md).

## System requirements

### Go for a build from the source code

A build of DINIS from the source code needs the Go version that the README gives in [Prerequisites](../README.md#prerequisites), or a later one. It is the `go` line of `go.mod`. CI runs `govulncheck` with this version for each change and one time each week, and the run fails if this version has a known vulnerability in code that DINIS calls. If the Go on your system is older (1.21 or later), the `go` command downloads this version and builds with it (`GOTOOLCHAIN=auto`, the default). If `GOTOOLCHAIN` is `local`, it does not download: it stops with the message `go.mod requires go >= ...`. The `go` line sets only the oldest version that is permitted. It is best to build with the newest patch release (the third number of the version) of a Go that is not older than this version. Install that release yourself: this automatic download gets exactly the version of the `go` line, also when a newer patch release exists. `go.mod` also permits the first release of a later Go line, which can have a vulnerability that a later patch release corrects.

### Permission for ICMP sockets

If possible, DINIS uses an unprivileged ping socket. If this is not possible, DINIS uses a raw socket. Use one of these options:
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

### Kernel settings for large installations

These settings are necessary only for many hosts:
- **Neighbor (ARP) table.** For each host in a network that the DINIS system is directly connected to, Linux keeps an ARP entry. With Docker, these are the networks of the Docker host. By default, Linux can delete old entries when the table has more than 128 entries, and it accepts a maximum of 1024 entries. Then probes can wait for a new ARP request, or fail with `neighbour table overflow` in the kernel log. If DINIS monitors more than approximately 100 directly connected hosts, set the limits higher than this number of hosts:
  ```
  net.ipv4.neigh.default.gc_thresh1 = 4096
  net.ipv4.neigh.default.gc_thresh2 = 8192
  net.ipv4.neigh.default.gc_thresh3 = 16384
  ```
- **Connection tracking.** In a Docker bridge network, Docker translates the address of each probe (NAT). Each probed address uses a conntrack entry for 30 seconds. A discovery sweep of a large range uses many entries. Make sure that `net.netfilter.nf_conntrack_max` is much higher than `net.netfilter.nf_conntrack_count` during a sweep.
- **Receive buffer.** DINIS requests a receive buffer of 1 MiB for its ICMP socket. Linux limits it to two times `net.core.rmem_max` (by default 416 KiB). If the metric `dinis_icmp_rx_dropped_total` increases, set `net.core.rmem_max = 1048576`.

## Install with Docker Compose

Do the steps of [Start with Docker Compose](../README.md#start-with-docker-compose) in the README. This section has the details.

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
- Before the first start, set your own secrets. For the safe settings, refer to [Security](security.md).
- InfluxDB deletes old probe results. Refer to [Retention and query range](influxdb-grafana.md#retention-and-query-range).
- Docker keeps a maximum of five log files of 10 MB for each container.
- When DINIS stops, it has 30 seconds to save its data and to send the last points to InfluxDB.
- If your Docker sets a proxy in each container (`proxies` in `~/.docker/config.json`), add `influxdb3` to `noProxy` there. DINIS uses the variables `http_proxy` and `no_proxy` for the InfluxDB export, and a proxy cannot find the name `influxdb3`. Without this entry, DINIS also sends the InfluxDB token to the proxy: if you do not trust the proxy, [change the token](security.md#change-the-influxdb-token) after you correct `noProxy`. After the change of `noProxy`, make the containers again with `docker compose up -d --force-recreate`: a restart is not sufficient.
- Docker builds the DINIS image at the first start. If the build stops with the message `go.mod requires go >= ...`, the Go image of the build is too old. Docker can have it from an earlier build: get the new images and build again with `docker compose build --pull`, then run `docker compose up -d`. If the message comes again, the registry that your Docker uses (for example a mirror) does not have the new Go image yet.

### HTTPS certificate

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

### Access from other systems

`INFLUXDB3_PORT` and `NGINX_EXPLORER_PORT` can have an address before the port. `.env.example` has `127.0.0.1:8181` and `127.0.0.1:8888`: only programs on the server can connect.

- **Explorer from your computer.** Use an SSH tunnel. Then open `https://localhost:8888`:
  ```bash
  ssh -L 8888:127.0.0.1:8888 <user>@<server-ip>
  ```
  If your computer uses port 8888 for another program, use `-L 9888:127.0.0.1:8888` and open `https://localhost:9888`. The browser shows a warning if the certificate does not have the name `localhost`.
- **Grafana on another system.** InfluxDB must have your own secret token first: not an empty one, and not the public one of `.env.example`. To set or change it, refer to [Change the InfluxDB token](security.md#change-the-influxdb-token). Then set `INFLUXDB3_PORT` to the address of the server in your network, for example `192.168.1.10:8181`, and run `docker compose up -d`. Programs on the server must then also use this address, and not `localhost`. The port has no TLS: Grafana sends the token without encryption, so do this only in a network that you trust.

A value with only a port, for example `8181`, usually opens the port on all addresses of the server. This is the value of an `.env` from an earlier version of DINIS, and an update does not change it. If no other system uses the two ports, set the values of the new `.env.example` and run `docker compose up -d`. On Linux, Docker can open a port also if a firewall such as `ufw` blocks it.

### Network of the containers

By default, the containers use the network `172.30.0.0/24`. Change it in these two cases:

- `docker compose up` stops with the message `Pool overlaps with other one on this address space`: another Docker network on the server uses these addresses.
- Your own network uses these addresses. DINIS then cannot connect to these hosts.

Set `DINIS_SUBNET` in `.env` to a private network that nothing else uses, for example `DINIS_SUBNET=10.213.77.0/24`. If your `.env` has a value for `DINIS_TRUSTED_PROXIES`, remove the value or change it too: DINIS must trust the new network. If the value does not contain the new network, DINIS sees the address of Nginx for all users: they are one client for the [limits](api.md#limits-for-one-client), and if you use `DINIS_ALLOWED_CLIENT_IPS`, DINIS can refuse all of them. If you connected another container to the network of the stack, for example Grafana, disconnect it first: refer to [Connect an external Grafana instance](influxdb-grafana.md#connect-an-external-grafana-instance). Then make the containers again:

```bash
docker compose up -d --force-recreate
```

Do not omit `--force-recreate` if the stack runs. Without it, Docker Compose shows no error, but DINIS does not find the name `influxdb3` in the new network, and the probe results do not go to InfluxDB. The data in the Docker volumes stays.

## Install the standalone binary

The system needs what [System requirements](#system-requirements) lists.

1. Get the source code:
   ```bash
   git clone https://github.com/kljama/dinis.git
   cd dinis
   ```
2. Build DINIS:
   ```bash
   go build -o dinis .
   ```
3. Start DINIS:
   ```bash
   ./dinis -port 8080 -data data/dinis.json
   ```
4. Open the dashboard at `http://localhost:8080`.

A new data file has three targets, and two of them are public. Refer to [Limits](how-it-works.md#limits). For all flags, refer to [Command-line flags](configuration.md#command-line-flags).

**CAUTION:** Read [Security](security.md) before you connect DINIS to a network that is not safe. By default, DINIS listens on all interfaces (`0.0.0.0`, which includes IPv6 if the system has IPv6) and does not use authentication.

**NOTE:** In this installation, the InfluxDB export is off. To set the export to on, use the `-influxdb-url` flag.

## Reverse proxy

- **Set `DINIS_TRUSTED_PROXIES` to the address of your proxy.** DINIS reads the address of the client from the `X-Forwarded-For` header of a trusted proxy, and it uses this address for the `DINIS_ALLOWED_CLIENT_IPS` filter and for the [limits for one client](api.md#limits-for-one-client).
  - The proxy must replace the `X-Forwarded-For` header of the client with the address that it sees. For Nginx, use `proxy_set_header X-Forwarded-For $remote_addr;`. It is not sufficient to set only `X-Real-IP`: DINIS uses that header only if `X-Forwarded-For` is missing or empty, and Nginx sends the `X-Forwarded-For` header of the client without a change if you do not set it. A client can then send a false address.
  - If the proxy adds the address to the header, or adds a second header line (for example HAProxy with `option forwardfor`), DINIS reads the list from the end and uses the first address that is not a trusted proxy. If two proxies are in a row, `DINIS_TRUSTED_PROXIES` must have the addresses of both: if it has only the last one, DINIS uses the address of the outer proxy for all users. If all addresses are trusted proxies, DINIS uses the first one of the list. If DINIS finds an item that is not an address (for example `unknown`), it does not know the client, and `DINIS_ALLOWED_CLIENT_IPS` refuses the request.
  - The filter always permits the loopback addresses of the server. If the proxy connects to DINIS from such an address and sends no address of the client, all of its users pass the filter.
  - The proxy must also replace the `X-Forwarded-Host` header of the client. DINIS uses this header in place of the `Host` header. If the proxy sends the header of the client, `DINIS_ALLOWED_HOSTS` gives no protection. For Nginx, use `proxy_set_header X-Forwarded-Host $http_host;`. For HAProxy, use `http-request set-header X-Forwarded-Host %[req.hdr(Host)]`.
  - The `docker` and `private` presets trust all private addresses. A client with a private address can then send a false `X-Forwarded-For` header and pass the filter. This is possible if the client can connect to DINIS directly, or if the proxy adds its address to the header of the client and does not replace the header.
  - In the Docker Compose stack, the default is the Compose network (`DINIS_SUBNET`, `172.30.0.0/24`). Nginx replaces the `X-Forwarded-For` header of the client with the address that it sees.
  - In some Docker configurations (for example rootless Docker), Nginx sees the same Docker address for all clients. All users are then one client for the [limits for one client](api.md#limits-for-one-client). If you set `DINIS_ALLOWED_CLIENT_IPS` in such a configuration, DINIS refuses all clients.
  - If a different proxy is in front of Nginx, Nginx sees the address of that proxy. Refer to the comment in `docker/nginx/conf.d/default.conf`.

## Update

For the Compose stack, run the commands of [Update](../README.md#update) in the README. Read the part "Before you update" of the new version in [CHANGELOG.md](../CHANGELOG.md) first.

For the standalone binary, read the part "Before you update" and make a [backup](#backup) first. Then run this command in the directory of the source code:

```bash
git pull && go build -o dinis .
```

Then stop DINIS and start it again. The data file stays. If you gave the binary the capability with `setcap` (refer to [Permission for ICMP sockets](#permission-for-icmp-sockets)), run that command again before the start: a new build removes the capability.

Notes for the Compose stack:

- `git pull` gets the newest state of the branch `main`. To use only published versions, run `git fetch --tags && git checkout vX.Y.Z` (with the number of the version, which is on the [page of the releases](https://github.com/kljama/dinis/releases)) in place of `git pull`. `git checkout main && git pull` goes back to the branch.
- To see the version that runs, use `docker compose exec dinis dinis -version`.
- If a command stops with an error, the commands after it do not run. For example, `git pull` can stop if you changed a file of the repository. Correct the problem, then run all commands again.
- Do not use only `git pull` and `docker compose up -d`. DINIS then continues to run from the old image, and Nginx can continue to use its old configuration. Docker shows no message about it.
- The Docker volumes stay: the hosts, the aliases, the settings, and the probe results in InfluxDB. The files in `NGINX_CERT_DIR` and your `.env` also stay.
- Compare your `.env` with the new `.env.example`: a new version can have new variables or new recommended values.
- DINIS does not monitor the hosts while Docker makes the containers again.
- In earlier versions, DINIS ran as root in its container. The `dinis-data` job changes the owner of the data at the update, and no other step is necessary. If you use your own Compose file, copy the settings of the `dinis` service and the `dinis-data` job: without the job, DINIS cannot open the files of root and does not start, and without the `sysctls` entry, DINIS possibly cannot send probes. If you use a different directory for `/data`, stop DINIS (`docker compose stop dinis`), and then change the owner of the directory: `chown -R 10001:10001 <directory>`. An earlier version that still runs makes new files of root.

### Update from DINIS 1.x

After an update from DINIS 1.x, there is no state file. DINIS then takes the start times of the active alerts from the alert file of DINIS 1.x (`data/dinis.alerts.json`) one time. It never changes or deletes that file, so you can go back to 1.x. If DINIS cannot read the file, it writes a warning to the log and starts without these times.

DINIS reads an alert file of at most 64 MiB (67,108,864 bytes). The file has the notes of the acknowledgements, so it can be large. With notes of 2000 letters, about 29,000 active alerts reach the limit. With notes of 2000 `<` characters, about 5,400 do. The file also has the history of alerts, so it reaches the limit with somewhat fewer active alerts. If the file is larger, DINIS writes a warning to the log and starts without the old start times, and the `DOWN` hosts get new ones. DINIS does not change the alert file.

DINIS writes the state file also after such a warning. Thus a later start does not read the alert file again. If you can correct the cause without a change of the content of the file, for example its permission, you can try again:

1. Correct the cause that the warning names.
2. Stop DINIS.
3. Delete the state file.
4. Start DINIS.

This deletes the start times that DINIS recorded since the update. A `DOWN` host that is not in the alert file starts as `PENDING`, and gets a new, later start time. A host with an active alert in the file starts as `DOWN`, with the time of that alert, also if it replies now. Refer to [the decision record](adr/0002-remove-alerting.md).

## Backup

Make a backup before each update. These are the parts:

| Part | How to save it |
|---|---|
| CIDRs, exclusion rules, settings | The [configuration file](configuration.md#configuration-file). |
| Aliases and notes of the monitored hosts | The [CSV export](configuration.md#host-aliases-and-notes-as-csv). |
| All data of DINIS: the data file, the state file and the fleet history file | A copy of the data directory (see below). Refer to [Data storage](how-it-works.md#data-storage). |
| Your settings of the stack | `.env`, and `tls.crt` and `tls.key` in `NGINX_CERT_DIR`. These files have secrets. |
| Probe results | The Docker volume `influxdb3-data`. This manual has no procedure for a backup of InfluxDB. Refer to the documentation of InfluxDB 3 Core. |

### Back up the data directory

The commands make a new directory in `dinis-backup/`, with the date and the time in its name. You can run them while DINIS runs. If the directory of that second exists already, they stop and copy nothing. They do not copy `.env` and the certificate files: save a copy of these files too.

For the Compose stack, in the directory of DINIS. The copy contains `dinis.json`, `dinis.state.json` and `dinis.history.json`:

```bash
D="dinis-backup/$(date +%Y%m%d-%H%M%S)" && mkdir -p dinis-backup && mkdir "$D" && docker compose cp dinis:/data/. "$D/"
```

For the standalone binary, go to the directory where you start DINIS. Then run this command. It copies `data/dinis.json`, `data/dinis.state.json` and `data/dinis.history.json`:

```bash
D="dinis-backup/$(date +%Y%m%d-%H%M%S)" && mkdir -p dinis-backup && mkdir "$D" && cp data/dinis.json data/dinis.state.json "$D/" && { [ ! -f data/dinis.history.json ] || cp data/dinis.history.json "$D/"; }
```

The file `data/dinis.history.json` is there only after the first fleet sample. With a different `-data` value, copy that data file, its state file and its fleet history file.

### Restore the data directory

**Stop DINIS before you copy.** DINIS keeps its data in memory and writes its files again, so the copy can be lost. The copied files can also belong to another user, and DINIS then does not start again (`permission denied`). If you copied into a DINIS that runs, do all steps of the restore again.

A restore replaces the current data. To keep the current data too, make a backup of it first. In the commands, put the name of the directory of your backup in place of `<date-time>`.

**On a new server, put your `.env` and your certificate files (`tls.crt` and `tls.key`, in `NGINX_CERT_DIR`) in place before the first command.** Without `.env`, InfluxDB starts without a token, and InfluxDB and InfluxDB 3 Explorer listen on all addresses of the server. The API of DINIS then also has no token.

For the Compose stack, in the directory of DINIS. The first command makes the containers if there are none, for example after `docker compose down` or on a new server. The command before the last one gives the files to the user of DINIS:

```bash
docker compose up --no-start
docker compose stop dinis
docker compose cp dinis-backup/<date-time>/. dinis:/data/
docker compose run --rm --no-deps dinis-data
docker compose up -d
```

For the standalone binary:

1. Stop DINIS (press Ctrl+C, or stop its service).
2. Copy `dinis.json`, `dinis.state.json` and `dinis.history.json` back:
   ```bash
   mkdir -p data && cp dinis-backup/<date-time>/dinis.json dinis-backup/<date-time>/dinis.state.json data/ && { [ ! -f dinis-backup/<date-time>/dinis.history.json ] || cp dinis-backup/<date-time>/dinis.history.json data/; }
   ```
   If the backup has no `dinis.history.json`, DINIS keeps the current fleet history. With a different `-data` value, copy the three files into the directory of the data file. The directory must exist: create it first.
3. Start DINIS.

The latency history in memory is not part of the backup.

### Restore only the configuration and the names

For example in a new installation, import the [configuration file](configuration.md#configuration-file), then the [CSV file](configuration.md#host-aliases-and-notes-as-csv). The CSV import changes only hosts that DINIS monitors, so wait until the discovery sweep is complete.

The CSV file has a row for each monitored host, also for the discovered and the promoted ones. But the import does not add hosts and does not promote them:

- A discovered host comes back only if the sweep finds it again. A host that does not reply stays missing.
- A promoted host comes back only as a discovered host, if the sweep finds it.

A restore of the data directory brings all of them back.

**CAUTION:** `docker compose down -v` deletes the volumes with all data.
