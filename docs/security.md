# Security

This manual is for the person who makes DINIS safe to use on a network. Back to the [README](../README.md).

## Before you use DINIS on a different network

The default settings are for a safe test network. Before you use DINIS on a different network, do the steps in this section.

### Set an API token

Set `DINIS_API_TOKEN`. If you do not set a token, all persons who can connect to the dashboard can change the CIDRs, the exclusions, and the settings. They can also make DINIS ping each address that they select.

### Set the accepted host names

Set `DINIS_ALLOWED_HOSTS` to the host names that you use for DINIS. This gives protection against DNS rebinding attacks from web pages in the browser of an operator.

### Set the trusted proxies

Before you set the trusted proxies, read [Reverse proxy](installation.md#reverse-proxy).

**CAUTION:** Make sure that the proxy replaces the `X-Forwarded-For` and `X-Forwarded-Host` headers of the client. If the proxy sends these client headers without a change, the client selects its address and its host name. It can then go through `DINIS_ALLOWED_CLIENT_IPS` and `DINIS_ALLOWED_HOSTS`, and the limits for one client are not applicable to it.

**CAUTION:** If you use the preset `docker` or `private`, DINIS trusts all private addresses. It is then possible that a client with a private address goes through `DINIS_ALLOWED_CLIENT_IPS` with an incorrect address.

If you use a reverse proxy that is not part of the Compose stack, set `DINIS_TRUSTED_PROXIES` to its address.

If `DINIS_TRUSTED_PROXIES` has no value, DINIS ignores the `X-Forwarded-For` and `X-Forwarded-Host` headers. It gets only the address of the proxy. All users of the proxy are then one client for the limits. `DINIS_ALLOWED_CLIENT_IPS` then accepts all of them or none of them. A proxy that connects from a loopback address always goes through.

The Compose stack uses its network as the default value. A value that you set must also contain this network.

### Give InfluxDB protection

- Set a strong `INFLUXDB3_TOKEN`. Do not use the placeholder from `.env.example`. Set the token before the first start. For a subsequent change, more steps are necessary. Refer to [Change the InfluxDB token](#change-the-influxdb-token).
- If you do not set a token, InfluxDB accepts reads and writes without authentication.
- Use `127.0.0.1:8181` or one address of your network for `INFLUXDB3_PORT`. With only `8181`, Docker usually publishes the port on all interfaces. Refer to [Access from other systems](installation.md#access-from-other-systems).
- After an update from a previous version, make sure that InfluxDB has no unknown admin tokens. Refer to [Unknown admin tokens in InfluxDB](#unknown-admin-tokens-in-influxdb).

### Set a limit on the access to port 8888

Use `127.0.0.1:8888` for `NGINX_EXPLORER_PORT`. The InfluxDB Explorer has no login, and its configured connection uses the admin token.

## Change the InfluxDB token

These steps are for the InfluxDB of the Compose stack. For a different InfluxDB, refer to [Change the token of a different InfluxDB](#change-the-token-of-a-different-influxdb).

InfluxDB keeps its first token. It reads `INFLUXDB3_TOKEN` only if it has no token with the name `admin`.

**CAUTION:** Do not only change the value in `.env` after the first start. InfluxDB then keeps the previous token and rejects the new one, and DINIS discards its probe results.

To change the token and keep the data, do these steps:

1. If you changed `.env` and started the containers again before this procedure, put the previous token back in `.env` first. Then enter `docker compose up -d`.

   Without the previous token, you cannot complete these steps. If you always used the token of `.env.example`, it is the previous token. If the token was always empty, refer to the end of this section.
2. Set the new token in `.env`. It must start with `apiv3_`. Do not start the containers again at this time.
3. Delete the previous token. After you enter the command, type `yes`. Then press Enter. Do this also if you see no question:
   ```bash
   docker compose exec influxdb3 sh -c 'influxdb3 delete token --token-name admin --token "$INFLUXDB3_TOKEN"'
   ```
4. Immediately after that, start the containers with the new token:
   ```bash
   docker compose up -d
   ```
5. Set the new token in Grafana and in your other clients.
6. To know if it was possible for other persons to make other admin tokens, refer to [Unknown admin tokens in InfluxDB](#unknown-admin-tokens-in-influxdb). This procedure does not stop those tokens.

DINIS can discard the probe results between step 3 and step 4.

If InfluxDB always operated without a token (`INFLUXDB3_TOKEN` was always empty), there is no previous token to delete. Then do these steps:

1. Set the token in `.env`.
2. Enter `docker compose up -d`.

## Change the token of a different InfluxDB

These steps are for an InfluxDB 3 Core that is not the one of the Compose stack. If it operates without authentication, there is no token to change.

Add `--host <url>` to each command if one of these conditions occurs:

- InfluxDB is not on the computer where you enter the commands.
- InfluxDB does not use the port 8181.

1. Make a second admin token with a new name. InfluxDB shows it only one time. The previous token continues to operate until step 4:
   ```bash
   influxdb3 create token --admin --name <new_name> --token "<old_token>"
   ```
2. Set the new token in `INFLUXDB3_TOKEN` or `-influxdb-token`. Then start DINIS again. Set the new token also in Grafana and in your other clients that use the previous token. Make sure that InfluxDB receives new probe results.

**CAUTION:** If you do not do step 3, the next start of InfluxDB can make the previous token again.

3. If InfluxDB starts with a token file (the flag `--admin-token-file`, or its environment variable), remove this setting. Then delete the file.
4. Stop the previous token. Type `yes` to accept. If its name is `_admin`, InfluxDB cannot delete it. Make a new value for it, which you must also keep secret:
   ```bash
   influxdb3 create token --admin --regenerate --token "<new_token>"
   ```
   If it has a different name, delete it:
   ```bash
   influxdb3 delete token --token-name <old_name> --token "<new_token>"
   ```
5. Show the names of all tokens. This procedure does not stop other tokens:
   ```bash
   influxdb3 show tokens --token "<new_token>"
   ```

## Unknown admin tokens in InfluxDB

InfluxDB gives an admin token with the name `_admin` to the first client that sends a request for it, without authentication. In previous versions of the Compose stack, each system that could connect to port 8181 could get full access to InfluxDB with this method. This also occurred if `INFLUXDB3_TOKEN` was set.

In this version, the `influxdb3` service makes this token at its first start and does not keep it. InfluxDB then rejects such a request.

If a client made the token before the update, that client continues to have access. The log then has a warning at each start:

```bash
docker compose logs influxdb3 | grep "influxdb3: WARNING"
```

It was possible for other persons to make an admin token in each of these conditions:

- The log has the warning about `_admin`.
- They could connect to port 8888. Explorer has no login and uses the admin token, thus it was not necessary to know the token.
- They could connect to port 8181, and it was possible for them to know the token of `INFLUXDB3_TOKEN` (for example, the token of `.env.example`). The log has no warning in this condition.

If one of the conditions is applicable, or if you are not sure, do these steps in this sequence:

1. Close the two ports for other persons. Set `INFLUXDB3_PORT=127.0.0.1:8181` and `NGINX_EXPLORER_PORT=127.0.0.1:8888` in `.env`. Then enter `docker compose up -d`.
2. Do steps 1 to 5 of [Change the InfluxDB token](#change-the-influxdb-token) if one of these conditions occurs:
   - It is possible that other persons know the token of `INFLUXDB3_TOKEN`.
   - You are not sure.
3. Make a new `_admin` token. Do not keep it. InfluxDB then rejects the previous one. After you enter the command, type `yes`. Then press Enter. Do this also if you see no question:
   ```bash
   docker compose exec influxdb3 sh -c 'influxdb3 create token --admin --regenerate --token "$INFLUXDB3_TOKEN" > /dev/null && touch "/var/lib/influxdb3/data/$INFLUXDB3_NODE_ID/.dinis-admin-token-made"'
   ```
4. Show all tokens. Make sure that there are only `admin` (the token of `INFLUXDB3_TOKEN`), `_admin`, and tokens that you made:
   ```bash
   docker compose exec influxdb3 sh -c 'influxdb3 show tokens --token "$INFLUXDB3_TOKEN"'
   ```
5. Delete each unknown token:
   ```bash
   docker compose exec influxdb3 sh -c 'influxdb3 delete token --token-name <name> --token "$INFLUXDB3_TOKEN"'
   ```
6. If a Grafana on a different system uses InfluxDB, open port 8181 for it again. Refer to [Access from other systems](installation.md#access-from-other-systems).

If you made the `_admin` token and use it, step 3 also stops your token. Then replace it with the token of `INFLUXDB3_TOKEN`.

If `INFLUXDB3_TOKEN` is empty, InfluxDB has no authentication. Each client can read and write the data, but InfluxDB does not make or change tokens.

## Files and scripts of the dashboard

The built-in dashboard loads all its files from DINIS, also the fonts. A connection to the internet is not necessary.

After an update of DINIS, load the page again in each browser where the dashboard is open. A page that stays open continues to run the program that it loaded before the update.

DINIS sends a `Content-Security-Policy` with the built-in dashboard. The browser then does not run a script in the HTML code of the page. It also does not run a script file of a different site.

This policy gives no protection against a proxy between the browser and DINIS. The browser runs each script file that comes from the address of the dashboard, also if the proxy made it.

## Requests from other web pages

A web page of a different site can send requests to DINIS from the browser of an operator. The browser has network access to DINIS, also when the site does not. DINIS has these protections:

- **Requests that change data.** DINIS rejects a `POST`, `PUT`, or `DELETE` request with the status `403` if a browser sent it from a page of a different origin. This is a protection against cross-site request forgery. The dashboard, `curl`, and scripts are not browser pages of a different origin, thus DINIS accepts their requests.
- **Requests that read data.** DINIS sends the response, but the browser does not give it to the page. The cause is that DINIS sends no CORS headers for the origin of the page.
- **Accepted origins.** A page of an origin in `DINIS_ALLOWED_ORIGINS` can read and change data. DINIS also accepts pages on `localhost`. Do not use the value `*` without `DINIS_API_TOKEN`.

The browser tells DINIS in the `Sec-Fetch-Site` header if a request comes from a page of a different origin. A browser does not send this header to a plain HTTP address, and some browsers do not send this header at all. DINIS then compares the `Origin` header with the host of the request. When DINIS compares them, capital and small letters are equal. The default port (80 for `http`, 443 for `https`) can be there or not.

To compare these values behind a reverse proxy, DINIS must know the host that the browser used. The proxy must do one of these steps:

- Send the `Host` header of the client, with the port.
- Send the `X-Forwarded-Host` header, while the address of the proxy is in `DINIS_TRUSTED_PROXIES`.

If the proxy does none of them, and the browser uses plain HTTP, DINIS rejects the changes that you make in the dashboard. You can then also add the address of the dashboard to `DINIS_ALLOWED_ORIGINS`. The Nginx configuration of the Docker Compose stack sends the two headers.

## Send a report of a vulnerability

To send a report of a vulnerability, refer to [SECURITY.md](../SECURITY.md).
