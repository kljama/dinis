# DINIS

DINIS is a daemon that monitors IPv4 hosts with ICMP echo requests (ping). You give it CIDR ranges and single addresses. It finds the hosts that reply and sends a probe to each one at a constant interval. It records the latency and the packet loss. It shows which hosts are `DOWN`, and since when.

DINIS has a web dashboard, a REST API, and an export to InfluxDB 3. It does not send alerts. Make the alerts from the data in InfluxDB, for example [with Grafana](docs/influxdb-grafana.md#alerts-with-grafana).

## Prerequisites

- A Linux system with `git`, Docker, and Docker Compose (`docker compose`).
- For a build from the source code without Docker: **Go 1.27.5 or a newer version.** Refer to [Install the standalone binary](docs/installation.md#install-the-standalone-binary).

### Permission for ICMP sockets

For the Docker Compose stack, no step is necessary. For the standalone binary, refer to [Permission for ICMP sockets](docs/installation.md#permission-for-icmp-sockets).

## Security

Know these points before the first start:

- **Access.** The dashboard and the API are on port 443 of all addresses of the server. Port 80 of these addresses sends a redirect. With `.env.example`, only the server can connect to InfluxDB (8181) and InfluxDB 3 Explorer (8888). Docker can open a port also if a firewall such as `ufw` has a rule against it.
- **API token.** `DINIS_API_TOKEN` is empty in `.env.example`. Without a token, each person who can connect to DINIS can change its configuration. That person can also make DINIS ping each address that they select.
- **InfluxDB token.** All persons can read the token in `.env.example`. Set a secret token that you make before the first start, because InfluxDB keeps its first token.
- **InfluxDB 3 Explorer** has no login and uses the admin token. Each person who can connect to port 8888 has full access to InfluxDB.
- **Default targets.** A new installation sends probes to `127.0.0.1` and to the public DNS resolvers `1.1.1.1` and `8.8.8.8`. It does this until you delete these targets.

For other networks, read [Security](docs/security.md). Before you use a reverse proxy that is not part of the Compose stack, read [Reverse proxy](docs/installation.md#reverse-proxy).

## Start with Docker Compose

1. Get DINIS. Then copy the example settings:

   ```bash
   git clone https://github.com/kljama/dinis.git
   cd dinis
   cp .env.example .env
   ```

2. Edit `.env`. Set these three values to secret values that you make:
   - For `DINIS_API_TOKEN` and `INFLUXDB3_EXPLORER_SESSION_KEY`, use the output of `openssl rand -hex 32`. Make a different value for each one.
   - For `INFLUXDB3_TOKEN`, use the output of `echo "apiv3_$(openssl rand -hex 32)"`. The value must start with `apiv3_`.

3. Start the stack:

   ```bash
   docker compose up -d
   ```

   The first start builds the DINIS image.

4. Open `https://<server-ip>` in a browser. The browser shows a warning, because the certificate is [self-signed](docs/installation.md#https-certificate).
5. Open the **Settings** page. Click **Set token**. Then enter the value of `DINIS_API_TOKEN`.

### Add your first target

1. In the dashboard, open **Explore**. Then click **Subnets**. Then click **Add subnet**.
2. Enter a range or an address, for example `192.168.1.0/24`. Click **Add subnet**. DINIS then finds the hosts that reply.
3. If you do not want probes to `1.1.1.1` and `8.8.8.8`, delete the entries `1.1.1.1/32` and `8.8.8.8/32`. Use the same window.

### Change the InfluxDB token

**CAUTION:** Do not change the token only in `.env`. InfluxDB then rejects the new token. Refer to [Change the InfluxDB token](docs/security.md#change-the-influxdb-token).

### Unknown admin tokens in InfluxDB

If the log of the `influxdb3` service has a warning about `_admin`, refer to [Unknown admin tokens in InfluxDB](docs/security.md#unknown-admin-tokens-in-influxdb).

## Update

1. Make a [backup](docs/installation.md#backup).
2. Read the part "Before you update" of the new version in [CHANGELOG.md](CHANGELOG.md).
3. Enter these commands in the directory of DINIS:

   ```bash
   git pull &&
   docker compose pull --ignore-buildable &&
   docker compose build --pull &&
   docker compose up -d --force-recreate
   ```

The update does not delete your data. For more information, refer to [Update](docs/installation.md#update) in the installation manual.

## Manuals

| Manual | Contents |
|---|---|
| [Installation](docs/installation.md) | Docker Compose, standalone binary, reverse proxy, update, backup |
| [Configuration](docs/configuration.md) | Flags, environment variables, settings, configuration file, host CSV |
| [How DINIS operates](docs/how-it-works.md) | Discovery, probes, status, data, limits, capacity |
| [REST API](docs/api.md) | Authentication, endpoints, health check, metrics, event stream |
| [InfluxDB and Grafana](docs/influxdb-grafana.md) | Data, retention, Explorer, Grafana, alerts |
| [Security](docs/security.md) | Safe settings, InfluxDB tokens, protection against other web pages |
| [Development](docs/development.md) | Build, tests, benchmarks, structure of the project, decisions |

To send a report of a vulnerability, refer to [SECURITY.md](SECURITY.md). DINIS has the [MIT License](LICENSE).
