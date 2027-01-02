# DINIS

DINIS is a daemon that monitors IPv4 hosts with ICMP echo requests (ping). You give it CIDR ranges and single addresses: it finds the hosts that reply, probes them at a fixed interval, records the latency and the packet loss, and shows which hosts are `DOWN`, and since when. It has a web dashboard, a REST API and an export to InfluxDB 3. It does not send alerts: make them from the data in InfluxDB, for example [with Grafana](docs/influxdb-grafana.md#alerts-with-grafana).

## Prerequisites

- A Linux system with `git`, Docker and Docker Compose (`docker compose`).
- For a build from the source code without Docker: **Go 1.27.5 or a later version.** Refer to [Install the standalone binary](docs/installation.md#install-the-standalone-binary).

### Permission for ICMP sockets

The Docker Compose stack needs no step. For the standalone binary, refer to [Permission for ICMP sockets](docs/installation.md#permission-for-icmp-sockets).

## Security

Know these points before the first start:

- **Who can reach it.** The dashboard and the API are on the ports 443 and 80 (a redirect) of all addresses of the server. With `.env.example`, InfluxDB (8181) and InfluxDB 3 Explorer (8888) are only on the server itself. Docker can open a port also if a firewall such as `ufw` blocks it.
- **API token.** `DINIS_API_TOKEN` is empty in `.env.example`. Without a token, each person who can reach DINIS can change its configuration and make it ping any address.
- **InfluxDB token.** The token in `.env.example` is public. Set your own one before the first start: InfluxDB keeps its first token.
- **InfluxDB 3 Explorer** has no login and uses the admin token. Each person who can reach port 8888 has full access to InfluxDB.
- **Default targets.** A new installation probes `127.0.0.1` and the public DNS resolvers `1.1.1.1` and `8.8.8.8`, until you delete them.

For other networks, read [Security](docs/security.md). Before you use a reverse proxy of your own, read [Reverse proxy](docs/installation.md#reverse-proxy).

## Start with Docker Compose

1. Get DINIS and copy the example settings:

   ```bash
   git clone https://github.com/kljama/dinis.git
   cd dinis
   cp .env.example .env
   ```

2. Edit `.env`. Set these three values to secrets of your own:
   - `DINIS_API_TOKEN` and `INFLUXDB3_EXPLORER_SESSION_KEY`: for each one, the output of `openssl rand -hex 32`.
   - `INFLUXDB3_TOKEN`: it must start with `apiv3_`. Use the output of `echo "apiv3_$(openssl rand -hex 32)"`.

3. Start the stack. The first start builds the DINIS image.

   ```bash
   docker compose up -d
   ```

4. Open `https://<server-ip>` in a browser. The browser shows a warning, because the certificate is [self-signed](docs/installation.md#https-certificate).
5. Open the **Settings** page, click **Set token**, and enter the value of `DINIS_API_TOKEN`.

### Add your first target

1. In the dashboard, open the **Subnets** page and click **Add subnet**.
2. Enter a range or an address, for example `192.168.1.0/24`, and click **Add subnet**. DINIS then looks for the hosts that reply.
3. In the same window, delete the entries `1.1.1.1/32` and `8.8.8.8/32` if you do not want these probes.

### Change the InfluxDB token

Do not change the token only in `.env`: InfluxDB then refuses the new one. Refer to [Change the InfluxDB token](docs/security.md#change-the-influxdb-token).

### Unknown admin tokens in InfluxDB

If the log of the `influxdb3` service has a warning about `_admin`, refer to [Unknown admin tokens in InfluxDB](docs/security.md#unknown-admin-tokens-in-influxdb).

## Update

Make a [backup](docs/installation.md#backup), and read the part "Before you update" of the new version in [CHANGELOG.md](CHANGELOG.md). Then run these commands in the directory of DINIS:

```bash
git pull &&
docker compose pull --ignore-buildable &&
docker compose build --pull &&
docker compose up -d --force-recreate
```

Your data stays. [Update](docs/installation.md#update) in the installation manual has the details.

## Manuals

| Manual | Contents |
|---|---|
| [Installation](docs/installation.md) | Docker Compose, standalone binary, reverse proxy, update, backup |
| [Configuration](docs/configuration.md) | Flags, environment variables, settings, configuration file, host CSV |
| [How DINIS works](docs/how-it-works.md) | Discovery, probes, states, data, limits, capacity |
| [REST API](docs/api.md) | Authentication, endpoints, health check, metrics, live events |
| [InfluxDB and Grafana](docs/influxdb-grafana.md) | Data, retention, Explorer, Grafana, alerts |
| [Security](docs/security.md) | Safe settings, InfluxDB tokens, protection against other web pages |
| [Development](docs/development.md) | Build, tests, benchmarks, structure of the project, decisions |

To report a vulnerability, refer to [SECURITY.md](SECURITY.md). DINIS has the [MIT License](LICENSE).
