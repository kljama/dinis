# Installation

This manual is for the person who installs, updates, and backs up DINIS. Back to the [README](../README.md).

## System requirements

### Go for a build from the source code

To build DINIS from the source code, you must have Go. Use the version that the README gives in [Prerequisites](../README.md#prerequisites), or a newer one. This version is the `go` line of `go.mod`. CI uses `govulncheck` with this version for each change and one time each week. The run has a failure if this version has a known vulnerability in code that DINIS calls.

If your system has a Go version before this one (1.21 or newer), the `go` command downloads this version and builds with it. This occurs with `GOTOOLCHAIN=auto`, which is the default. If `GOTOOLCHAIN` is `local`, the command does not download. It stops with the message `go.mod requires go >= ...`.

The `go` line sets only the minimum version that is permitted. We recommend that you build with the newest patch release of a Go that has this version or a newer one. The patch release is the third number of the version.

Install that release manually. The automatic download gets the version of the `go` line, and not a newer patch release. `go.mod` also lets you use the first release of a subsequent Go line. That release can have a vulnerability that a newer patch release corrects.

### Permission for ICMP sockets

If it is possible, DINIS uses an unprivileged ping socket. If this is not possible, DINIS uses a raw socket. Use one of these alternatives:

- Alternative 1, unprivileged ICMP:
  ```bash
  sudo sysctl -w net.ipv4.ping_group_range="0 2147483647"
  ```
  Linux does not keep this setting after a reboot. To keep the setting, add the line `net.ipv4.ping_group_range = 0 2147483647` to a file in `/etc/sysctl.d/`.
- Alternative 2, the `CAP_NET_RAW` capability:
  ```bash
  sudo setcap cap_net_raw+ep ./dinis
  ```

If DINIS cannot open an ICMP socket, DINIS starts the system `ping` command for each probe. For this method, the system must have the `ping` command. This method is much slower. Use it only for small installations.

At the start, DINIS writes the method to the log (`ICMP probes use ...`). The metric `dinis_icmp_socket_info` also shows it.

### Kernel settings for large installations

These settings are necessary only for a large number of hosts.

- **Neighbor (ARP) table.** Linux keeps an ARP entry for each host in a network that connects directly to the DINIS system. With Docker, these are the networks of the Docker host. By default, Linux can delete expired entries when the table has more than 128 entries. By default, it accepts a maximum of 1024 entries. Then probes can wait for a new ARP request, or have a failure with `neighbour table overflow` in the kernel log.

  If DINIS monitors more than approximately 100 directly connected hosts, set limits that are more than this number of hosts:
  ```
  net.ipv4.neigh.default.gc_thresh1 = 4096
  net.ipv4.neigh.default.gc_thresh2 = 8192
  net.ipv4.neigh.default.gc_thresh3 = 16384
  ```
- **Connection tracking.** In a Docker bridge network, Docker translates the address of each probe (NAT). Each address that gets a probe uses a conntrack entry for 30 seconds. A discovery sweep of a large range uses a large number of entries. Make sure that `net.netfilter.nf_conntrack_max` is much more than `net.netfilter.nf_conntrack_count` during a sweep.
- **Receive buffer.** DINIS tells Linux to give its ICMP socket a receive buffer of 1 MiB. Linux has a limit of two times `net.core.rmem_max` (by default 416 KiB) for this buffer. If the metric `dinis_icmp_rx_dropped_total` increases, set `net.core.rmem_max = 1048576`.

## Install with Docker Compose

Do the steps of [Start with Docker Compose](../README.md#start-with-docker-compose) in the README. This section has more information.

The stack has four containers and two start jobs:

| Service | Address | Notes |
|---|---|---|
| Nginx → DINIS | `https://<server-ip>` (port `NGINX_HTTPS_PORT`, default 443) | Dashboard and REST API, through the reverse proxy. Port `NGINX_HTTP_PORT` (default 80) only sends a redirect to HTTPS. |
| Nginx → InfluxDB 3 Explorer | `https://localhost:8888`, only on the server (`NGINX_EXPLORER_PORT`) | Admin mode with the configured connection `dinis`. **There is no login.** A plain HTTP request to this port gets a redirect to HTTPS. |
| InfluxDB 3 Core | `http://localhost:8181`, only on the server (`INFLUXDB3_PORT`) | Docker publishes this port directly on the host, not through Nginx. |
| DINIS | Only in the container network (`dinis:8080`) | Operates without root and without capabilities (user ID 10001). It can write only to `/data`. |
| dinis-data | — | Start job. It gives the files in the `dinis-data` volume to the user of DINIS, then it stops. |
| nginx-certs | — | Start job. If there is no certificate, it makes a self-signed certificate. Then it stops. Refer to [HTTPS certificate](#https-certificate). |

Before the first start, set secrets that you make. For the safe settings, refer to [Security](security.md).

**NOTES:**

- In the Compose stack, the InfluxDB export is always on. The default value of `INFLUXDB3_URL` is `http://influxdb3:8181`.
- InfluxDB deletes probe results after the retention period. Refer to [Retention and query range](influxdb-grafana.md#retention-and-query-range).
- Docker keeps a maximum of five log files of 10 MB for each container.
- When DINIS stops, it has 30 seconds to save its data and to send the last points to InfluxDB.

### Proxy settings of Docker

Your Docker can set a proxy in each container (`proxies` in `~/.docker/config.json`). DINIS uses the variables `http_proxy` and `no_proxy` for the InfluxDB export, and a proxy cannot find the name `influxdb3`. Without an entry for `influxdb3` in `noProxy`, DINIS also sends the InfluxDB token to the proxy.

If your Docker sets a proxy, do these steps:

1. Add `influxdb3` to `noProxy` in `~/.docker/config.json`.
2. Make the containers again with `docker compose up -d --force-recreate`. A `docker compose restart` is not sufficient.
3. If you do not trust the proxy, [change the token](security.md#change-the-influxdb-token).

### A Go version that is too low

Docker builds the DINIS image at the first start. If the build stops with the message `go.mod requires go >= ...`, the Go image of the build has a Go version that is too low. Docker can have it from a previous build. Do these steps:

1. Enter `docker compose build --pull`. This command gets the new images and builds again.
2. Enter `docker compose up -d`.

If the message comes again, the registry that your Docker uses (for example, a mirror) does not have the new Go image at this time.

### HTTPS certificate

Nginx reads the certificate from two files in the directory `NGINX_CERT_DIR` (default `./docker/nginx/certs`):

| File | Contents |
|---|---|
| `tls.crt` | The server certificate in PEM format. If the CA uses intermediate certificates, add them after the server certificate in the same file. |
| `tls.key` | The private key of the server certificate in PEM format, without a password. |

At each start, the `nginx-certs` job does a check of this directory:

- If the two files are there, the job does not change them.
- If the two files are missing, the job makes a self-signed certificate (ECDSA P-256, 825 days). It uses `TLS_SELF_SIGNED_CN` and `TLS_SELF_SIGNED_SAN` from `.env`.
- If there is only one of the two files, the job stops with an error, and Nginx does not start.

The browser accepts the certificate only for the names and IPs in `TLS_SELF_SIGNED_SAN`. Thus, add the name or IP that you use, for example `DNS:dinis.example.lan,IP:192.168.1.10`.

The browser shows a warning for a self-signed certificate. This is usual.

To use a signed certificate:

1. Copy the certificate (with the intermediate certificates) to `tls.crt` and the key to `tls.key`. Replace the two files.
2. Load the new certificate:
   ```bash
   docker compose exec nginx nginx -s reload
   ```

The job gives the self-signed files to the owner of the directory. Thus, root access is not necessary to replace them. Nginx does a check of the configuration and the files before it loads them. If a file is not correct, Nginx shows an error and continues with the previous certificate.

To get a new self-signed certificate, for example after you change `TLS_SELF_SIGNED_SAN`, do these steps:

1. Remove the two files.
2. Enter `docker compose up -d --force-recreate nginx-certs nginx`.

Do not set `NGINX_CERT_DIR` to a Let's Encrypt `live/` directory. The files in that directory are symbolic links to `../../archive/`, and the container cannot open the files through these links. Copy the files into a different directory.

**NOTE:** Port 8181 (InfluxDB) does not go through Nginx and has no TLS. Grafana and other clients send the InfluxDB token on this port without encryption.

### Access from other systems

`INFLUXDB3_PORT` and `NGINX_EXPLORER_PORT` can have an address before the port. `.env.example` has `127.0.0.1:8181` and `127.0.0.1:8888`. With these values, only programs on the server can connect.

#### Explorer from your computer

1. Use an SSH tunnel:
   ```bash
   ssh -L 8888:127.0.0.1:8888 <user>@<server-ip>
   ```
2. Open `https://localhost:8888`.

If a different program on your computer uses port 8888, use `-L 9888:127.0.0.1:8888`. Then open `https://localhost:9888`. The browser shows a warning if the certificate does not have the name `localhost`.

#### Grafana on a different system

**CAUTION:** Do this only in a network that you trust. The port has no TLS, and Grafana sends the token without encryption.

1. Make sure that InfluxDB has a secret token that you made. An empty token and the token of `.env.example` are not permitted. To set or change the token, refer to [Change the InfluxDB token](security.md#change-the-influxdb-token).
2. Set `INFLUXDB3_PORT` to the address of the server in your network, for example `192.168.1.10:8181`.
3. Enter `docker compose up -d`.

Programs on the server must then also use this address, and not `localhost`.

#### A value with only a port

A value with only a port, for example `8181`, usually opens the port on all addresses of the server. An `.env` from some previous versions of DINIS has such a value, and an update does not change it. On Linux, Docker can open a port also if a firewall such as `ufw` has a rule against it.

If no other system uses the two ports, do these steps:

1. Set the values of the new `.env.example`.
2. Enter `docker compose up -d`.

### Network of the containers

By default, the containers use the network `172.30.0.0/24`. Change it in these two conditions:

- `docker compose up` stops with the message `Pool overlaps with other one on this address space`. A different Docker network on the server uses these addresses.
- Your network uses these addresses. DINIS then cannot connect to these hosts.

To change the network, do these steps:

1. If you connected a different container (for example, Grafana) to the network of the stack, disconnect it first. Refer to [Connect an external Grafana instance](influxdb-grafana.md#connect-an-external-grafana-instance).
2. In `.env`, set `DINIS_SUBNET` to a private network that no other network uses, for example `DINIS_SUBNET=10.213.77.0/24`.
3. If your `.env` has a value for `DINIS_TRUSTED_PROXIES`, remove the value or change it too. DINIS must trust the new network.

**CAUTION:** If the stack operates, always use `--force-recreate`. Without it, Docker Compose shows no error, but DINIS does not find the name `influxdb3` in the new network. The probe results then do not go to InfluxDB. The data in the Docker volumes stays.

4. Make the containers again:
   ```bash
   docker compose up -d --force-recreate
   ```

If the value of `DINIS_TRUSTED_PROXIES` does not contain the new network, DINIS gets the address of Nginx for all users. They are then one client for the [limits](api.md#limits-for-one-client). If you use `DINIS_ALLOWED_CLIENT_IPS`, DINIS can reject all of them.

## Install the standalone binary

The [System requirements](#system-requirements) are applicable.

**CAUTION:** Read [Security](security.md) before you connect DINIS to a network that is not safe. By default, DINIS listens on all interfaces and does not use authentication. The default address `0.0.0.0` includes IPv6 if the system has IPv6.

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

In this installation, the InfluxDB export is off. To set the export to on, use the `-influxdb-url` flag.

## Reverse proxy

Set `DINIS_TRUSTED_PROXIES` to the address of your proxy. DINIS reads the address of the client from the `X-Forwarded-For` header of a trusted proxy. It uses this address for the `DINIS_ALLOWED_CLIENT_IPS` filter and for the [limits for one client](api.md#limits-for-one-client).

These rules are applicable to the proxy and to its headers:

- **Replace the `X-Forwarded-For` header.** The proxy must replace the `X-Forwarded-For` header of the client with the address that it receives the connection from. For Nginx, use `proxy_set_header X-Forwarded-For $remote_addr;`. It is not sufficient to set only `X-Real-IP`. DINIS uses that header only if `X-Forwarded-For` is missing or empty.

  Nginx sends the `X-Forwarded-For` header of the client without a change if you do not set it. A client can then send an incorrect address.
- **A proxy that adds an address.** The proxy can add the address to the header, or add a second header line (for example, HAProxy with `option forwardfor`). DINIS then reads the list from the end and uses the first address that is not a trusted proxy.
- **Two proxies in a row.** `DINIS_TRUSTED_PROXIES` must have the addresses of the two proxies. If it has only the last one, DINIS uses the address of the outer proxy for all users. If all addresses are trusted proxies, DINIS uses the first one of the list.
- **An item that is not an address.** If DINIS finds such an item (for example, `unknown`), it does not know the client, and `DINIS_ALLOWED_CLIENT_IPS` rejects the request.
- **Loopback addresses.** The filter always accepts the loopback addresses of the server. If the proxy connects to DINIS from such an address and sends no address of the client, all of its users go through the filter.
- **Replace the `X-Forwarded-Host` header.** The proxy must also replace the `X-Forwarded-Host` header of the client. DINIS uses this header and not the `Host` header. If the proxy sends the header of the client, `DINIS_ALLOWED_HOSTS` gives no protection. For Nginx, use `proxy_set_header X-Forwarded-Host $http_host;`. For HAProxy, use `http-request set-header X-Forwarded-Host %[req.hdr(Host)]`.
- **The `docker` and `private` presets.** These presets trust all private addresses. A client with a private address can then send an incorrect `X-Forwarded-For` header and go through the filter. This is possible if the client can connect to DINIS directly. It is also possible if the proxy adds its address to the header of the client and does not replace the header.
- **The Docker Compose stack.** The default is the Compose network (`DINIS_SUBNET`, `172.30.0.0/24`). Nginx replaces the `X-Forwarded-For` header of the client with the address that it receives the connection from.
- **One Docker address for all clients.** In some Docker configurations (for example, rootless Docker), Nginx receives all connections from the same Docker address. All users are then one client for the [limits for one client](api.md#limits-for-one-client). If you set `DINIS_ALLOWED_CLIENT_IPS` in such a configuration, DINIS rejects all clients.
- **A different proxy before Nginx.** Nginx then receives the address of that proxy. Refer to the comment in `docker/nginx/conf.d/default.conf`.

## Update

**CAUTION:** In the Compose stack, do not use only `git pull` and `docker compose up -d`. DINIS then continues to operate from the previous image, and Nginx can continue to use its previous configuration. Docker shows no message about it.

For the Compose stack, first read the part "Before you update" of the new version in [CHANGELOG.md](../CHANGELOG.md). Then enter the commands of [Update](../README.md#update) in the README.

For the standalone binary, do these steps:

1. Read the part "Before you update" of the new version in [CHANGELOG.md](../CHANGELOG.md).
2. Make a [backup](#backup).
3. Enter this command in the directory of the source code:
   ```bash
   git pull && go build -o dinis .
   ```
4. If you gave the binary the capability with `setcap` (refer to [Permission for ICMP sockets](#permission-for-icmp-sockets)), enter that command again. A new build removes the capability.
5. Stop DINIS. Then start it again. The data file stays.

### Notes for the Compose stack

#### The version that you get

`git pull` gets the newest commit of the branch `main`. To use only published versions, enter `git fetch --tags && git checkout vX.Y.Z` and not `git pull`. Replace `vX.Y.Z` with the number of the version, which is on the [page of the releases](https://github.com/kljama/dinis/releases). `git checkout main && git pull` goes back to the branch.

To see the version that operates, use `docker compose exec dinis dinis -version`.

#### Commands with errors

If a command stops with an error, the commands after it do not start. For example, `git pull` can stop if you changed a file of the repository. Correct the problem. Then enter all commands again.

#### Data and settings

- The Docker volumes stay, with the hosts, the aliases, the settings, and the probe results in InfluxDB.
- The files in `NGINX_CERT_DIR` and your `.env` also stay.
- Compare your `.env` with the new `.env.example`. A new version can have new variables or new recommended values.
- **CAUTION:** To keep more than 7 days of data, do not copy `INFLUXDB3_RETENTION_DAYS=7` into your `.env`. With `7`, InfluxDB deletes all data from before the last 7 days.
- DINIS does not monitor the hosts while Docker makes the containers again.

#### The user of the container

In previous versions, DINIS operated as root in its container. At the update, the `dinis-data` job changes the owner of the data, and no other step is necessary.

If you use a Compose file that you wrote, copy the settings of the `dinis` service and the `dinis-data` job. Without the job, DINIS cannot open the files of root and does not start. Without the `sysctls` entry, it is possible that DINIS cannot send probes.

If you use a different directory for `/data`, do these steps:

1. Stop DINIS (`docker compose stop dinis`).
2. Change the owner of the directory: `chown -R 10001:10001 <directory>`.

Do this after DINIS stops, because a previous version that continues to operate makes new files of root.

### Update from DINIS 1.x

After an update from DINIS 1.x, there is no state file. DINIS then reads the start times of the active alerts from the alert file of DINIS 1.x (`data/dinis.alerts.json`) one time. DINIS always keeps that file without changes. Thus, you can go back to 1.x. If DINIS cannot read the file, it writes a warning to the log and starts without these times.

DINIS reads an alert file of a maximum of 64 MiB (67,108,864 bytes). The file has the notes of the acknowledgements, and thus it can be large. With notes of 2000 letters, approximately 29,000 active alerts give a file of this size. With notes of 2000 `<` characters, approximately 5,400 active alerts are sufficient. The file also has the history of alerts. Thus, the file is at the limit with a smaller number of active alerts.

If the file is larger, DINIS writes a warning to the log and starts without the start times of this file. The `DOWN` hosts get new start times. DINIS does not change the alert file.

DINIS writes the state file also after such a warning. Thus, a subsequent start does not read the alert file again. It is possible to try again if you can correct the cause without a change of the content of the file. An example of such a cause is the permission of the file.

**CAUTION:** If you do these steps, you delete the start times that DINIS recorded after the update.

1. Correct the cause that the warning gives.
2. Stop DINIS.
3. Delete the state file.
4. Start DINIS.

After these steps, a `DOWN` host that is not in the alert file starts as `PENDING`. It gets a new start time that is after the deleted one. A host with an active alert in the file starts as `DOWN`, with the time of that alert, also if it replies at this time. Refer to [the decision record](adr/0002-remove-alerting.md).

## Backup

**CAUTION:** If you want to keep your data, do not use `docker compose down -v`. This command deletes the volumes with all data.

Make a backup before each update. These are the parts:

| Part | Method to save it |
|---|---|
| CIDRs, exclusion rules, settings | The [configuration file](configuration.md#configuration-file). |
| Aliases and notes of the monitored hosts | The [CSV export](configuration.md#host-aliases-and-notes-as-csv). |
| All data of DINIS: the data file, the state file, and the fleet history file | A copy of the data directory (refer to [Back up the data directory](#back-up-the-data-directory)). Refer also to [Data storage](how-it-works.md#data-storage). |
| Your settings of the stack | `.env`, and `tls.crt` and `tls.key` in `NGINX_CERT_DIR`. These files have secrets. |
| Probe results | The Docker volume `influxdb3-data`. This manual has no procedure for a backup of InfluxDB. Refer to the documentation of InfluxDB 3 Core. |

### Back up the data directory

The commands make a new directory in `dinis-backup/`, with the date and the time in its name. You can use them while DINIS operates. If there is a directory of that second, the commands stop and copy no files. They do not copy `.env` and the certificate files. Save a copy of these files too.

For the Compose stack, enter this command in the directory of DINIS. The copy contains `dinis.json` and `dinis.state.json`. After the first fleet sample, it also contains `dinis.history.json`.

```bash
D="dinis-backup/$(date +%Y%m%d-%H%M%S)" && mkdir -p dinis-backup && mkdir "$D" && docker compose cp dinis:/data/. "$D/"
```

For the standalone binary, enter this command in the directory where you start it. It copies `data/dinis.json`, `data/dinis.state.json`, and `data/dinis.history.json`.

```bash
D="dinis-backup/$(date +%Y%m%d-%H%M%S)" && mkdir -p dinis-backup && mkdir "$D" && cp data/dinis.json data/dinis.state.json "$D/" && { [ ! -f data/dinis.history.json ] || cp data/dinis.history.json "$D/"; }
```

The file `data/dinis.history.json` is there only after the first fleet sample. If you use a different `-data` value, copy that data file, its state file, and its fleet history file.

### Restore the data directory

**CAUTION:** Stop DINIS before you copy. DINIS keeps its data in memory and writes its files again. Thus, it can replace the files that you copied. The copied files can also have a different user as their owner. Then it is possible that DINIS does not start again (`permission denied`), or that it cannot read the [fleet history file](how-it-works.md#fleet-history-file). If you copied into a DINIS that operates, do all steps to restore the data again.

**CAUTION:** When you restore, you replace the data of DINIS. To keep that data too, make a backup of it first.

**CAUTION:** On a new server, install `.env` and your certificate files before the first command. The certificate files are `tls.crt` and `tls.key`, in `NGINX_CERT_DIR`. Without `.env`, InfluxDB starts without a token, and InfluxDB and InfluxDB 3 Explorer listen on all addresses of the server. The API of DINIS then also has no token.

In the commands, replace `<date-time>` with the name of the directory of your backup.

For the Compose stack, enter these commands in the directory of DINIS:

```bash
docker compose up --no-start
docker compose stop dinis
docker compose cp dinis-backup/<date-time>/. dinis:/data/
docker compose run --rm --no-deps dinis-data
docker compose up -d
```

The first command makes the containers if there are none, for example after `docker compose down` or on a new server. The command before the last one gives the files to the user of DINIS.

For the standalone binary:

1. Stop DINIS (press Ctrl+C, or stop its service).
2. Copy `dinis.json`, `dinis.state.json`, and `dinis.history.json` back:
   ```bash
   mkdir -p data && cp dinis-backup/<date-time>/dinis.json dinis-backup/<date-time>/dinis.state.json data/ && { [ ! -f dinis-backup/<date-time>/dinis.history.json ] || cp dinis-backup/<date-time>/dinis.history.json data/; }
   ```
   If the backup has no `dinis.history.json`, DINIS keeps the fleet history that it has. If you use a different `-data` value, copy the three files into the directory of the data file. Before you copy, make sure that this directory is there. If it is not there, make it.
3. If a different user (for example, `root`) copied the files, change the owner of the directory and the files. The command in this step is only for the default data file `data/dinis.json`. Enter it as `root`. Replace `<user>` with the user of DINIS:
   ```bash
   chown <user> data data/dinis*
   ```
   If you use a different `-data` value, change the owner of the copied files to the user of DINIS. Make sure that this user can write in the directory of the data file.
4. Start DINIS.

The latency history in memory is not part of the backup.

### Restore only the configuration and the names

You can do this, for example, in a new installation.

1. Import the [configuration file](configuration.md#configuration-file).
2. Wait until the discovery sweep is completed.
3. Import the [CSV file](configuration.md#host-aliases-and-notes-as-csv).

The CSV import changes only hosts that DINIS monitors. The CSV file has a row for each monitored host, also for the discovered and the promoted hosts. But the import does not add hosts and does not promote them:

- A discovered host comes back only if the sweep finds it again. A host that does not reply stays missing.
- A promoted host comes back only as a discovered host, if the sweep finds it.

If you restore the data directory, you get all of them back.
