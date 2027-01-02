# Security

This manual is for the person who makes DINIS safe to use on a network. Back to the [README](../README.md).

## Before you use DINIS on a different network

The default settings are for a safe test network. Before you use DINIS on a different network, do these steps:

- **Set `DINIS_API_TOKEN`.** If you do not set a token, all persons who can connect to the dashboard can change the CIDRs, the exclusions, and the settings. They can also make DINIS ping any address.
- **Set `DINIS_ALLOWED_HOSTS` to the host names that you use for DINIS.** This gives protection against DNS rebinding attacks from web pages in the browser of an operator.
- **If you use a reverse proxy of your own, set `DINIS_TRUSTED_PROXIES` to its address.** The proxy must replace the `X-Forwarded-For` and `X-Forwarded-Host` headers of the client. If the proxy sends on these headers of the client without a change, the client chooses its address and its host name: it can then pass `DINIS_ALLOWED_CLIENT_IPS` and `DINIS_ALLOWED_HOSTS`, and avoid the limits for one client. If `DINIS_TRUSTED_PROXIES` has no value, DINIS ignores these headers and sees only the address of the proxy. All users of the proxy are then one client for the limits, and `DINIS_ALLOWED_CLIENT_IPS` permits all of them or none of them (a proxy that connects from a loopback address always passes). The Compose stack uses its own network as the default value. A value of your own must also contain this network. The presets `docker` and `private` trust all private addresses: a client with a private address can then possibly pass `DINIS_ALLOWED_CLIENT_IPS` with a false address. Read [Reverse proxy](installation.md#reverse-proxy) before you set these values.
- **Protect InfluxDB.**
  - Set a strong `INFLUXDB3_TOKEN`. Do not use the placeholder from `.env.example`. Set the token before the first start: a later change needs more steps. Refer to [Change the InfluxDB token](#change-the-influxdb-token).
  - If you do not set a token, InfluxDB accepts reads and writes without authentication.
  - Use `127.0.0.1:8181` or one address of your network for `INFLUXDB3_PORT`. With only `8181`, Docker usually publishes the port on all interfaces. Refer to [Access from other systems](installation.md#access-from-other-systems).
  - After an update from an earlier version, look for unknown admin tokens. Refer to [Unknown admin tokens in InfluxDB](#unknown-admin-tokens-in-influxdb).
- **Limit the access to port 8888.** Use `127.0.0.1:8888` for `NGINX_EXPLORER_PORT`. The InfluxDB Explorer has no login, and its configured connection uses the admin token.

## Change the InfluxDB token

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

## Change the token of your own InfluxDB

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

## Unknown admin tokens in InfluxDB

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
6. If a Grafana on another system uses InfluxDB, open port 8181 for it again. Refer to [Access from other systems](installation.md#access-from-other-systems).

If you made the `_admin` token yourself and use it, step 3 also stops your token. Use the token of `INFLUXDB3_TOKEN` in its place.

If `INFLUXDB3_TOKEN` is empty, InfluxDB has no authentication: each client can read and write the data, but InfluxDB refuses to make or change tokens.

## Files and scripts of the dashboard

The built-in dashboard loads all its files from DINIS, also the fonts. It needs no connection to the internet.

After an update of DINIS, load the page again in each browser where the dashboard is open. A page that stays open continues to run the program of the old version.

DINIS sends a `Content-Security-Policy` with the built-in dashboard. The browser then does not run a script in the HTML code of the page, and it does not run a script file of another site. This policy gives no protection against a proxy in front of DINIS: the browser runs each script file that comes from the address of the dashboard, also if the proxy made it.

## Requests from other web pages

A web page of a different site can send requests to DINIS from the browser of an operator. The browser has network access to DINIS, also when the site does not. DINIS has these protections:

- **Requests that change data.** DINIS refuses a `POST`, `PUT`, or `DELETE` request with the status `403` if a browser sent it from a page of a different origin. This is a protection against cross-site request forgery. The dashboard, `curl`, and scripts are not browser pages of a different origin, so DINIS accepts their requests.
- **Requests that read data.** DINIS sends the answer, but the browser does not give it to the page, because DINIS sends no CORS headers for the origin of the page.
- **Accepted origins.** A page of an origin in `DINIS_ALLOWED_ORIGINS` can read and change data. DINIS also accepts pages on `localhost`. Do not use the value `*` without `DINIS_API_TOKEN`.

The browser tells DINIS in the `Sec-Fetch-Site` header if a request comes from a page of a different origin. A browser does not send this header to a plain HTTP address, and an old browser never sends it. DINIS then compares the `Origin` header with the host of the request. Capital and small letters are equal in this comparison. The default port (80 for `http`, 443 for `https`) can be there or not.

For this comparison behind a reverse proxy, DINIS must know the host that the browser used. The proxy must do one of these things:

- It sends the `Host` header of the client, with the port.
- It sends the `X-Forwarded-Host` header, and the address of the proxy is in `DINIS_TRUSTED_PROXIES`.

If the proxy does none of them, and the browser uses plain HTTP, DINIS refuses the changes that you make in the dashboard. You can then also add the address of the dashboard to `DINIS_ALLOWED_ORIGINS`. The Nginx configuration of the Docker Compose stack sends the two headers.

## Report a vulnerability

To report a vulnerability, refer to [SECURITY.md](../SECURITY.md).
