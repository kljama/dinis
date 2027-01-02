# Changelog

The changes of each version of DINIS. Read the part "Before you update" first. It has the changes for which it is possible that you must do a step.

The version is in the log at the start, in the metric `dinis_build_info`, and in the output of `dinis -version`. A version with `-dev` at the end is from the branch `main`, between two versions.

## Unreleased

This will be version 2.0.0. It removes alerting from DINIS: from the API and from the dashboard. DINIS continues to show which hosts are `DOWN`, and since when. Make your alerts in a different tool, with queries on InfluxDB 3, for example in Grafana.

### Before you update

- **The default retention period is 7 days. It was 60 days.** This is applicable only to a new database. Refer to [the decision record](docs/adr/0003-retention-7-days.md).
- **Without a value, DINIS does not change a database that is there.** This is the condition: `INFLUXDB3_RETENTION_DAYS` is not set or is empty, and `-influxdb-retention-days` is not on the command line. Previous versions then set 60 days at each start. With this version, the database keeps the period that it has. If it has no period, it continues to have none, and InfluxDB keeps all data. If DINIS can read the period, the log then tells you how to set one.
- **With a value, there is no change.** DINIS sets a value of more than `0` also on a database that is there. A `.env` from the previous `.env.example` has `INFLUXDB3_RETENTION_DAYS=60`, thus your database keeps 60 days.
- **CAUTION:** Before you replace your `.env` with the new `.env.example`, change `INFLUXDB3_RETENTION_DAYS=7` to your value. With `7`, InfluxDB deletes all data from before the last 7 days.
- **Docker Compose:** update `docker-compose.yml` together with DINIS. The previous file gives `60` to the two services if `.env` has no value. Thus, DINIS then sets 60 days, and a new database also gets 60 days.
- **Shorter history windows:** with the InfluxDB export, the longest window of `/api/hosts/{ip}/history` is the retention period of the database. It was not less than 30 days. With a period of 7 days, the windows **30 Days** and **60 Days** of the dashboard have data only for 7 days.
- **DINIS has no alerting in this version.** It has no alerts, no acknowledgements, and no history of alerts. If you use the alerts of DINIS, make alert rules in a different tool before you update. The manual has the queries for Grafana in [Alerts with Grafana](docs/influxdb-grafana.md#alerts-with-grafana), and the limits of these queries. For these queries, the InfluxDB export is necessary. DINIS does not come with Grafana.
- **Removed endpoints:** `GET /api/alerts`, `GET /api/alerts/history`, `POST /api/alerts/acknowledge`, and `POST /api/alerts/acknowledge-all`. A request that DINIS accepts gets `404` there. Each unknown path also gets `404`. You must change a script that uses these endpoints.
- **Removed events of `/api/stream`:** `alert_fired`, `alert_acknowledged`, and `alert_resolved`. DINIS sends `host_state_change` when a probe changes the status of a host. It sends no event of this type when you exclude or remove a host that is `DOWN`.
- **Removed fields of a host** (`/api/hosts`, `/api/hosts/{ip}`, and the `host` of `host_state_change`): `alertActive`, `alertId`, `alertAcknowledged`, `alertAckBy`, `alertAckNote`, `alertAckAt`, and `alertStartedAt`. Replace `alertStartedAt` with the new field `downSince`. Only a `DOWN` host has it.
- **Removed fields of `/api/summary`** and of the event `summary_update`: `ackCount`, `alertsActive`, and `alertsUnack`. Use `downCount`, which is the number of all `DOWN` hosts.
- **Removed fields of the cells of `/api/subnets/matrix`:** `alertActive` and `alertAck`.
- **Removed value of the status filter** of `/api/hosts`: `ack`. This value gives no hosts in this version. Each unknown value also gives no hosts. `down` gives all `DOWN` hosts, also those that you acknowledged before.
- **This version does not have the metric `dinis_alerts`.** A Prometheus rule such as `dinis_alerts{state="firing"} > 0` gets no data and does not fire, and Prometheus shows no error for it. Change these rules before you update. `dinis_hosts{status="down"}` has the number of `DOWN` hosts. It has no labels for single hosts.
- **Removed from the dashboard:** the alert center, the alert banner, the button "Acknowledge All", and the card "Active Alerts". **Also removed:** the filter "Acknowledged" and the amber color of acknowledged hosts. A `DOWN` host shows "Down since". After the update, load the dashboard again in each open browser tab.
- **Your data:** the data file keeps its format. Refer to [Your data](#your-data).
- **The start times come from the alert file at one start only.** Refer to [The size limit of the alert file](#the-size-limit-of-the-alert-file).
- **Back to 1.6.0:** refer to [Go back to 1.6.0](#go-back-to-160).
- **CAUTION:** Before you go back to 1.6.0, make sure that you set a value for the retention period. A value is a number in `INFLUXDB3_RETENTION_DAYS` or in the flag `-influxdb-retention-days`. Without a value, 1.6.0 sets 60 days on the database. This also occurs if the database has no period or a longer period. InfluxDB then deletes all data from before the last 60 days.
- **To 2.0.0 again after you went back:** stop DINIS. Then delete the state file (`<data>.state.json`). Do this before you start 2.0.0. In the Compose stack, it is `/data/dinis.state.json` in the volume `dinis-data`. If you do not delete it, DINIS uses the start times of that file and does not read the alert file again. Then hosts can start as `DOWN` with an incorrect time.
- The update from 1.6.0 does not change the Nginx files. It changes the retention period in `.env.example` and in `docker-compose.yml`. For an update from a previous version, also read "Before you update" of each version after it.

#### Your data

DINIS does not write the alert file `<data>.alerts.json` in this version, for example `data/dinis.alerts.json`. It writes `<data>.state.json` with the start time of each `DOWN` host.

If there is no state file, DINIS reads the start times of the active alerts from the alert file one time. A host with such a time starts as `DOWN`. DINIS does not change or delete the alert file. It does not show the acknowledgements and the history of alerts: they stay only in that file.

Make a copy of the data directory before the update. Refer to [the decision record](docs/adr/0002-remove-alerting.md).

#### The size limit of the alert file

DINIS reads an alert file of a maximum of 64 MiB (67,108,864 bytes). With notes of acknowledgements of 2000 letters, approximately 29,000 active alerts give a file of this size. With notes of 2000 `<` characters, approximately 5,400 active alerts are sufficient. The file also has the history of alerts. Thus, the file is at the limit with a smaller number of active alerts.

If the file is larger, DINIS writes a warning to the log and starts without the start times of this file. The `DOWN` hosts get new start times. It does the same if it cannot read the file. The warning has the text `could not take the start times of the DOWN hosts from DINIS 1.x`. DINIS does not change the alert file. It writes the state file also then, thus a subsequent start does not read the alert file again.

It is possible to try again if you can correct the cause without a change of the content of the file. An example of such a cause is the permission of the file.

**CAUTION:** If you do these steps, you delete the start times that DINIS recorded after the update.

1. Correct the cause.
2. Stop DINIS.
3. Delete the state file.
4. Start DINIS.

#### Go back to 1.6.0

1. Stop DINIS.
2. Start version 1.6.0 (the tag `v1.6.0`) on the same data directory.

Version 1.6.0 reads the data file and the alert file. The alert file has the data from the time of your update:

- A host with an active alert in that file starts as `DOWN`, also if it replies at this time. After `recoveryThreshold` replies, it is `UP`. The history of alerts then shows an outage that stops at this time, which is after the correct time.
- If such a host continues to be `DOWN`, or is `DOWN` again, it keeps the alert from the alert file. Its start time and acknowledgement stay.
- All other hosts that are `DOWN` get a new alert, with a new start time.
- The outages that started and stopped with 2.0.0 are not in the history of alerts.

### Added

- The endpoint `GET /api/subnets` returns each configured subnet with the number of its hosts. You can filter and sort this list, find a subnet by its name or range, and read the list in pages. The limit for large requests is also applicable to it. With `minDown` and `minDownPercent`, it returns only the subnets with that number and that percentage of `DOWN` hosts or more. `sort=down` puts the subnet with the most `DOWN` hosts first.
- `/api/subnets/matrix` has the new parameter `cidr`. With it, the endpoint returns the blocks of one subnet in pages, and the limit for large requests is applicable.
- `/api/summary` and the event `summary_update` have the new field `maxHistoryWindowSec`. It is the longest history window of a host in seconds.
- `/api/hosts` has the new parameter `subnet` and the new sort values `downsince-desc` and `downsince-asc`.
- The field `downSince` of a `DOWN` host in the API.
- The response header `X-History-Window` of a history window from InfluxDB.
- A check of the documentation for some rules of ASD-STE100 Simplified Technical English. It operates with `go test ./...`. Refer to [Documentation language](docs/development.md#documentation-language).
- The fleet history. DINIS saves the number of hosts with each status (`UP`, `DOWN`, `PENDING`) each 5 minutes. It keeps a maximum of 2016 samples, which are the samples of 7 days.
- Behavior tests of the dashboard in `test/ui`, which CI runs. jsdom is necessary only for these tests, and DINIS does not include it. Refer to [Dashboard tests](docs/development.md#dashboard-tests).
- The endpoint `GET /api/fleet/history?window=24h|7d` returns the fleet history. The InfluxDB export is not necessary.
- The new file `<data>.history.json` contains the fleet history, for example `data/dinis.history.json`. Add it to your backup.

### Changed

- DINIS runs a maximum of 2 history queries in InfluxDB at the same time. Before, some queries of many days at the same time could make the kernel stop InfluxDB. A query that waits more than 10 seconds gets `503`. This limit is not applicable to Grafana or to other programs, and it does not make one query smaller. Refer to [History queries of InfluxDB](docs/api.md#history-queries-of-influxdb).
- The documentation is in `README.md` (first start) and in the manuals in `docs/`.
- The documentation is in ASD-STE100 Simplified Technical English, but the released sections of this file did not change. The README gives the minimum Go version as "or a newer version".
- The `search` parameter of `/api/hosts` also finds the name of the subnet. Thus, a search can give more hosts than before.
- The dashboard has a new layout with three pages: **Status**, **Explore**, and **Settings**. Their links are in a bar on the left. On a phone, the bar is at the bottom. **Explore** has the views **Hosts** and **Subnets**.
- Each view has its own address, for example `#/explore/subnets`. The address of a subnet, for example `#/explore/subnet/192.168.1.0%2F24`, shows only its hosts.
- The dashboard has one search for subnets and hosts. To open it, click **Search**, or press `/` or `Ctrl+K`. Spaces around the text have no effect. Upper-case and lower-case letters are equal.
- The dashboard has a light theme and a dark theme. By default, it uses the theme of your system. In **Settings**, you can select a different theme.
- **Run discovery**, **Exclusions**, and **Add subnet** are in the view **Subnets**. The settings are in **Settings**. To set the API token, click **Set token** there.
- The name of the button **Un-enroll Host** is now **Stop monitoring**. The name of the button **Probe Now (Manual Ping)** is now **Probe now**.
- The dashboard uses the word "probe" for each ICMP echo request, and not "ping".
- On the Settings page, **Save** sends only the fields that you changed. Thus it does not overwrite changes of other users in the other fields.
- The Settings page keeps the changes that you did not save when you go to a different page. Then a dot shows next to **Settings**. A screen reader reads **(not saved)**. Before you reload or close the page, the browser asks you.
- An open dialog can have changes that you did not save. If you then go to a different page of the dashboard, the dashboard asks you first. If you continue, it discards the changes. The token dialog stays open, and the dashboard does not ask about it.
- Before you reload or close the page, or leave the dashboard, the browser asks you about these changes. When you close the dialog **Subnets** or **Exclusions**, the text stays in its fields. The browser does not ask you about a closed dialog.
- In one browser tab, you cannot import a configuration while a Save of the settings is not complete. A Save in a different tab, or by a different user, does not stop an import.

### Removed

- Alerting. Refer to "Before you update".

## 1.6.0

With this version, DINIS makes changes one after the other. A save in a dialog of the dashboard can still overwrite what a different user saved. A change of the targets and an import are much faster with many CIDR exclusion rules, and with large CIDR blocks that have few hosts.

### Before you update

- **DINIS does not start if `INFLUXDB3_URL` (`-influxdb-url`) has `http://` or `https://` two times at its start**, for example `http://http://influxdb3:8181`. It then does not monitor your hosts. Before, it started with this example, and it stored no probe results in InfluxDB. A second URL later in the path, as some proxies use it, is still permitted. In the Compose stack, a DINIS that cannot start tries again and again: `docker compose logs dinis` shows the cause.
- The update from 1.5.0 does not change `docker-compose.yml`, `.env.example`, the Nginx files or the files of the dashboard. For an update from an older version, also read "Before you update" of each version after it.

### Fixed

- A single-IP CIDR (for example `192.0.2.7/32`) that you delete during a discovery sweep stays deleted. Before, if the host answered the sweep, DINIS monitored it again after the sweep, until you removed the host itself.
- DINIS makes changes of CIDRs, exclusion rules, hosts and settings one after the other. Before, with two changes at the same time, an edit of a CIDR could bring back the CIDR that a different user deleted at that moment, one of two edits of the settings or of a CIDR could be lost, the import of a host file could take back an edit of the alias or the notes of a host, and DINIS could continue to monitor the host of a single-IP CIDR that was deleted. The dashboard has not changed: its dialogs for the settings, for a CIDR, and for the alias and notes of a host send all their fields. So a save can still overwrite what a different user saved after you opened the dialog. The dialog for a CIDR uses the list that the page loaded before, so its save can also overwrite an older change. Load the page again before you edit a CIDR.
- If you delete a CIDR during a discovery sweep, the sweep does not give this CIDR to a host again. Before, a host that you made static at that time could show the deleted CIDR.
- The import of a configuration file that removes a single-IP CIDR keeps its host if a different CIDR of the file contains the host. It also keeps the host if that CIDR is disabled, and DINIS then continues to monitor the host. Before, DINIS removed the host, and a host that was DOWN did not come back with the next sweep. The deletion of a CIDR in the dashboard already did the same as the import does now.
- If the setup of the database fails or InfluxDB refuses it, the log shows the answer in quotes, in one line, and not more than 300 bytes of it. Before, a line break in the answer started a new line, which could look like a line of DINIS.
- The README has the steps to change the token of your own InfluxDB, which is not a part of the Compose stack.
- With large CIDR blocks that have few hosts, a change of the targets and an import are much faster. Before, they made the list of all addresses of each block, also where DINIS needed only the number of addresses. A discovery sweep still makes this list. So with `autoDiscovery` (the default), DINIS can still need as much memory as before.
- The time to check a host against the exclusion rules no longer grows in proportion to the number of CIDR exclusion rules. DINIS looks up the address of the host one time for each different prefix length of these rules (33 at most). Before, DINIS compared a host with one CIDR rule after the other, and an import with many hosts and many CIDR exclusion rules could make other changes wait for minutes.

## 1.5.0

This version keeps the two tokens and the password of `INFLUXDB3_URL` out of the log, and it finds a wrong URL at the start.

### Before you update

- **Make sure that `INFLUXDB3_URL` (`-influxdb-url`) is correct: with a wrong form of the URL, DINIS does not start, and it does not monitor your hosts.** Before, it started, and it stored no probe results in InfluxDB. Examples are a URL with no `http://` at its start, a port above 65535, and a password with a `#`, `/` or `?` that is not written as `%23`, `%2F` or `%3F`. The default URL `http://influxdb3:8181` is correct. An empty value has the same effect as before. In the Compose stack, a DINIS that cannot start tries again and again: `docker compose logs dinis` shows the cause.
- **If the path of `INFLUXDB3_URL` has an `@`, write it as `%40`.** Such a URL worked before, and DINIS does not start with it now: it cannot know if the text before the `@` is a part of a password.
- **If `INFLUXDB3_URL` has a password:** each start of an earlier version wrote it to the log. If other persons can read your old logs, change the password.
- **If you started DINIS with `-h` or with a wrong flag (for example `-port 80a`):** an earlier version then showed the values of `INFLUXDB3_TOKEN`, `DINIS_API_TOKEN` and `INFLUXDB3_URL` on the screen, or in the log of the container. If other persons can read this output, change the two tokens, and the password if the URL has one. For the InfluxDB token, do the steps in [Change the InfluxDB token](README.md#change-the-influxdb-token): a new token only in `.env` stops the export. The Compose stack starts DINIS with no flags.
- The update from 1.4.0 does not change `docker-compose.yml`, `.env.example`, the Nginx files or the files of the dashboard. For an update from an older version, also read "Before you update" of each version after it.

### Fixed

- The log does not show the user name and the password of `INFLUXDB3_URL`. The list of the flags (`-h`) does not show the values of `INFLUXDB3_URL`, `INFLUXDB3_TOKEN` and `DINIS_API_TOKEN`.
- If the history of a host cannot come from InfluxDB, the API and the chart now give only a short text for the cause. Before, the text could have the address of InfluxDB, the user name of its URL (and the password, if the URL has a mistake), the address of the DNS server, and the answer of InfluxDB or of a proxy. In the chart, a long address could hide the cause. The details are now in the log of DINIS, which had no line for this error before. The status is still `502`. A script that compares the text of this error needs a change.

## 1.4.0

This version corrects the answers of the API to delete requests, and the load of the dashboard when many hosts are `DOWN`.

### Before you update

- **If a script deletes CIDRs or hosts through the API:** `DELETE /api/cidrs` and `DELETE /api/hosts/{ip}/enrollment` now return `404` if DINIS does not have the CIDR or the host. Before, they returned `200`. A script that deletes the same thing two times must accept `404`. An earlier request with a wrong address had no effect: make sure that your list of CIDRs is correct.
- **If you changed `docker/nginx/nginx.conf`:** this version also changes the file, and `git pull` or `git checkout v1.4.0` stops. Do these steps before the update, so that Nginx does not start without your changes:
  1. Save your copy: `cp docker/nginx/nginx.conf my-nginx.conf`
  2. Get the file of the repository back: `git checkout docker/nginx/nginx.conf`
  3. Get the new version: `git pull`. If you use only published versions: `git fetch --tags && git checkout v1.4.0`
  4. Make your changes again in `docker/nginx/nginx.conf`. Then do the update as usual.
- **If you added the line `server_tokens` to the Nginx files:** `nginx.conf` now has this line in its `http` block. Remove your line before the update if it is in `nginx.conf` in the `http` block, or in a file in `docker/nginx/conf.d` outside a `server` block. With two such lines, Nginx does not start. A line in a `server` block can stay.
- **After the update, load the page again** in each browser where the dashboard is open. A page that stays open continues to run the old program.
- If you use `-static` with a copy of the built-in dashboard, copy the new files. DINIS does not change your copy.
- The update from 1.3.2 does not change `docker-compose.yml` or `.env.example`. Your `.env` stays valid. For an update from an older version, also read "Before you update" of each version after it.

### Fixed

- API: a request to delete a CIDR or a host that DINIS does not have got the answer that it was deleted. With a wrong address in the request, DINIS continued with the probes and nobody saw the error. The answer is now `404`, as for an exclusion rule.
- API: if the `total` of `/api/hosts` with pages was 0, the answer had `"hosts": null`. It now has an empty array.
- Dashboard: if another person had already deleted an exclusion rule, its row stayed in the list after the error message. The list of the rules and the list of the CIDRs now load again if DINIS refuses to delete a rule or a CIDR. If you un-enroll a host that is already gone, the dashboard shows the error and closes the dialog of the host.
- Nginx of the Compose stack: the `Server` header and the error pages no longer show the version of Nginx.
- Dashboard: with many `DOWN` hosts, the heatmap kept the browser busy during the full outage, because each red cell pulsed. With more than 100 `DOWN` hosts that nobody acknowledged, their cells are now red and do not pulse. The dot of the live status and the alert symbols also need much less processor time, also in normal operation.
- Dashboard: if the alert window was open at midnight, the outages of the day before had no date until the list was made again (for example, after a change of an alert). The duration of an outage could also go back by one or two seconds after an answer from DINIS.

## 1.3.2

This version corrects the lists of hosts and alerts in the API, and the alert window of the dashboard.

### Before you update

- **If a script reads `/api/hosts` in pages without `sort`:** its results can be incomplete, also if you do not update. Run it again after the update, or add `sort=ip-asc` now.
- **After the update, load the page again** in each browser where the dashboard is open. A page that stays open continues to run the old program.
- If you use the metric `dinis_influxdb_buffer_bytes` for an alert: it now also counts the data of a write in progress, so its values can be higher.
- If you use `-static` with a copy of the built-in dashboard, copy the new files. DINIS does not change your copy.
- The update from 1.3.1 does not change `docker-compose.yml`, `.env.example` or the Nginx files. Your `.env` stays valid. For an update from an older version, also read "Before you update" of each version after it.

### Fixed

- `/health` and the metric `dinis_influxdb_buffer_bytes` did not count the data of a write to InfluxDB that is in progress, although this data was not stored yet. The message in `/health` now says "bytes are not stored yet" (before: "bytes wait in the buffer").
- **`/api/hosts` with pages and without `sort`:** each page was a part of a list with a different order. A script that read all pages did not get all hosts, and got others two times. The default order is now the address (`ip-asc`). The list without parameters still has no fixed order. The dashboard did not have this fault.
- `/api/alerts` and the alert window of the dashboard: the alerts had a different order after each change, so an alert could move away under the pointer. Now the newest alert is first.
- Dashboard: with thousands of alerts, the alert window opened slowly. It now shows 200 alerts, and more with a button. **Acknowledge All** still acknowledges all alerts.
- Dashboard: the duration of an outage in the alert window did not count on, and an outage that started or ended on a different day had no date.
- Dashboard: without the event stream (for example, if a proxy blocks it), the alert list did not load again at regular intervals. It now also loads when the stream opens again.

## 1.3.1

This version corrects faults of the dashboard.

### Before you update

- **If you use the dashboard with an API token:** examine your settings, also if you do not update. In the versions before, the settings form could show the default values, and **Save** then replaced your settings with them. This could also occur without a token, if the first request for the settings failed. If one or more of your settings have these values, and you had other values, set your values again:
  - Subnet Discovery Interval: 4 hours (240 minutes). If automatic discovery was off, it is now on.
  - Default Subnet Ping Interval: 60 seconds. ICMP Timeout: 1000 ms.
  - Consecutive Failures for Outage Alert: 2. Consecutive Replies for Recovery: 2.
  - Confirmation Probe Delay: 10 seconds. Probe Interval for Long-Down Hosts: 0.
  - Max Worker Concurrency: 1000.
- **After the update, load the page again** in each browser where the dashboard is open. A page that stays open continues to run the old program.
- If you use `-static` with a copy of the built-in dashboard, copy the new files. DINIS does not change your copy.
- The update from 1.3.0 does not change `docker-compose.yml`, `.env.example` or the Nginx files. Your `.env` stays valid. For an update from an older version, also read "Before you update" of each version after it.

### Fixed

- Dashboard: if a request for the data of the page fails, the dashboard now shows a message with the cause and tries again. Before, it showed old data with no message. If the first request failed, it showed "All monitored hosts are online and reachable" and "No subnets configured yet".
- **Dashboard with an API token:** after you entered the token for the first time, the settings form showed the default values and not the settings of DINIS. If you saved the form, you replaced your settings with the defaults. The dashboard now loads the settings each time that you open the form. If this fails, the form does not open. If you used the form in this situation, examine your settings.
- Dashboard: if DINIS refuses to delete a CIDR or an exclusion, the dashboard no longer says that it removed the item. It also shows the error if the settings, a manual ping, or the details of a host fail.
- Dashboard: a slow answer for an older search or page no longer replaces the newer one.
- Dashboard: if you opened the dialog of a host and saved before its data was loaded, the host got the alias and the notes of the host that you opened before. The form is now empty and disabled until the data is loaded.
- Dashboard: if the page of the host list that you see no longer exists, the dashboard shows the last page.
- Dashboard: if you excluded a host and closed its dialog before the answer, the message said "Excluded null".
- **Dashboard after an update:** the browser used the old program of the dashboard for up to one day after an update of DINIS. The address of the program now changes with its content. With `-static`, the browser now asks for each file each time that you load the page. After this update, a browser can still use its old copy of these files for up to one day: clear the cache of the browser if this is a problem.

## 1.3.0

### Before you update

- **If you use your own reverse proxy:** DINIS now reads all `X-Forwarded-For` lines, and it stops at an item that is not an address. If you use `DINIS_ALLOWED_CLIENT_IPS`, DINIS can refuse all users in these two cases. Without it, all users can become one client for the [limits](docs/api.md#limits-for-one-client).
  - Two or more proxies are in a row: add the address of each proxy to `DINIS_TRUSTED_PROXIES`, not only the last one. For a proxy in front of the Nginx of the Compose stack, refer to the comment in [default.conf](docker/nginx/conf.d/default.conf).
  - The proxy sends a different text in place of the address (for example `unknown`): change the proxy, so that it sends the address of the client. Refer to [Security](docs/installation.md#reverse-proxy).
- **If you changed `docker-compose.yml`:** this version also changes the file, and `git pull` stops. Do these steps before the update:
  1. Copy your file, for example to `my-docker-compose.yml`.
  2. Run `git checkout docker-compose.yml`. This removes your changes.
  3. If you changed a port or the network, set the variable in `.env`: `NGINX_HTTP_PORT`, `NGINX_HTTPS_PORT`, `NGINX_EXPLORER_PORT`, `INFLUXDB3_PORT`, or the new `DINIS_SUBNET`. A value of `DINIS_TRUSTED_PROXIES` in `.env` must contain the network. Refer to [Network of the containers](docs/installation.md#network-of-the-containers).
  4. Put your other changes, for example a different directory for `/data`, in `docker-compose.override.yml`. Docker Compose reads this file too, and an update does not change it. Do not put ports in this file: Docker Compose adds them to the ports of `docker-compose.yml`.
- Your `.env` stays valid. With the Nginx of the Compose stack and no changed files, no other step is necessary.

### Added

- Docker Compose: `DINIS_SUBNET` sets the network of the containers. Before, the stack did not start if another Docker network used `172.30.0.0/24`. Refer to [Network of the containers](docs/installation.md#network-of-the-containers).

### Security

- **If you use your own reverse proxy and `DINIS_ALLOWED_CLIENT_IPS`:** a client could send a false address and pass the filter if the proxy adds a second `X-Forwarded-For` line and does not replace the line of the client (for example HAProxy with `option forwardfor`), or if it adds the address with a port. DINIS now uses the address from the proxy. If the proxy sends a word such as `unknown` in place of the address, the filter now refuses the request. The Nginx of the Compose stack replaces the header and does not have this problem.
- README: a proxy must also replace the `X-Forwarded-Host` header of the client. Refer to [Security](docs/installation.md#reverse-proxy).

## 1.2.0

### Before you update

- **Programs that use the API:** one client can have 2 requests for the list of hosts, the CSV files or the configuration file at the same time. More requests wait, and DINIS can return `429` or `503`. One client can have 64 event streams: DINIS returns `429` at once for more. DINIS can also close the connection if a program does not read a large answer for 15 seconds, or reads it with less than approximately 20 KB each second. Refer to [Limits for one client](docs/api.md#limits-for-one-client).
- **If your own reverse proxy is in front of DINIS,** DINIS must see the addresses of the users. If it does not, all users of the proxy are one client for these limits.
  - Without the Nginx of the Compose stack: add the proxy to `DINIS_TRUSTED_PROXIES`.
  - In front of the Nginx of the Compose stack: this variable is not sufficient, because Nginx sends the address that it sees. Refer to the comment in [default.conf](docker/nginx/conf.d/default.conf).

### Security

- One client cannot stop the probes or use all memory with many requests for the list of hosts. Before, this was possible in a large network (measured with 16,000 hosts). One client also cannot use all event streams, and it cannot keep a connection without an end if it does not read the answer or does not send the body of its request.

## 1.1.0

The first published version. Earlier states of DINIS had no release, and all of them show the version 1.0.0. This list has the changes after commit `7620c74` (2026-12-26).

### Before you update

Do the steps of [Update](README.md#update) in the README. Your hosts, settings and probe results stay (for a data file that is not in `/data`, read the item about `DINIS_DATA` first). These changes can need an action:

**Docker Compose**

- **Close port 8888, and look for unknown InfluxDB tokens.** Explorer on port 8888 has no login and uses the admin token. With an old `.env`, this port usually stays open for all systems in the network after the update, and each person who can connect has admin access to InfluxDB. Port 8181 also stays open, and the token of the old `.env.example` is public. If you use this token, change it after the update, with the steps of [Change the InfluxDB token](README.md#change-the-influxdb-token). Do not change it only in `.env`: InfluxDB then refuses the new token, and DINIS loses its probe results. Set the values of the next item. A person who could connect to port 8888 or 8181 before can also have an admin token that still works. Refer to [Unknown admin tokens in InfluxDB](README.md#unknown-admin-tokens-in-influxdb).
- **Change your `.env`.** An update does not change this file. Compare it with the new `.env.example`:
  - `INFLUXDB3_PORT=127.0.0.1:8181` and `NGINX_EXPLORER_PORT=127.0.0.1:8888`: only programs on the server can connect. For a Grafana on another system, refer to [Access from other systems](docs/installation.md#access-from-other-systems).
  - `DINIS_TRUSTED_PROXIES=172.30.0.0/24`: the old value `docker` trusts all private addresses.
- **`DINIS_DATA` must be in `/data`.** If it is not, DINIS does not start. DINIS now runs without root, and the new job `dinis-data` changes the owner of the data at the update. If you use a directory of the server for `/data`, stop DINIS (`docker compose stop dinis`) before the update, and then change the owner of the directory: `chown -R 10001:10001 <directory>`. If your data file is in another directory of the container, copy it and the file of the alerts into the volume before you change `.env`, while the old containers run:
  ```bash
  docker compose exec dinis sh -c 'cp "$DINIS_DATA" "${DINIS_DATA%.*}.alerts.json" /data/'
  ```
  If the command shows an error, do not continue. (One error is not a problem: the `.alerts.json` file does not exist if DINIS never had an alert.) Then set `DINIS_DATA` to `/data/` and the name of your file, for example `DINIS_DATA=/data/dinis.json`, and do the update immediately: the copy does not have later changes.
- **Remove `network_mode: host` from the `dinis` service**, if you added it (a comment of the old `docker-compose.yml` had this option). The container does not start with it now.
- `DINIS_PORT` in `.env` has no effect now. The ports for the browser are `NGINX_HTTPS_PORT` and `NGINX_HTTP_PORT`.

**All installations**

- **DINIS does not start with some wrong values that it accepted before:**
  - `DINIS_PORT`, `DINIS_MAX_METRIC_HOSTS` or `INFLUXDB3_RETENTION_DAYS` is not a whole number, for example `60d`. Before, DINIS used the default. With such a number of days, the `influxdb3` container also does not start, and its log has the reason.
  - An address in the allowed client IPs or in the trusted proxies is not valid. Before, DINIS ignored the address.
  - The allowed client IPs or the allowed hosts have a value but no item, for example `,`. Before, such a list of client IPs let all clients in, and such a list of hosts refused all names apart from the local ones.
- **DINIS removes IPv6 targets at the start.** It cannot probe them: an enabled one had the status `DOWN`. The log has a line for each one. A configuration file with an IPv6 target is not valid.
- **The dashboard does not read the API token from its URL** (`?token=`). Enter the token in the dialog. If you used such a URL, a log can have the token: set a new one.
- **DINIS refuses changes from pages of other sites.** Add the address of such a page to `DINIS_ALLOWED_ORIGINS`. Behind your own reverse proxy, refer to [Requests from other web pages](docs/security.md#requests-from-other-web-pages).
- A build from the source code needs Go 1.27.5 or a later version.

**Programs that use the API**

- `400` for a wrong `page`, `limit` or `window` (for example `window=7d`: use `168h`), for data after the JSON value of a request body, and for an optional body that is not valid JSON (for example of `POST /api/discovery/run`). Before, DINIS used the default or ignored the data.
- `400` for an alias, a description or a name with more than 255 characters, and for notes or a reason with more than 2000 characters.
- `404` for the alias or the notes of a host that DINIS does not monitor.

### Security

- InfluxDB on port 8181 does not give an admin token to a client without a token. Before, the first client that asked got one with full access. If the start script cannot close this, the log of `influxdb3` has a line with `influxdb3: WARNING`. (#47, #48)
- DINIS runs without root, without capabilities, and with a read-only file system in its container. (#50)
- DINIS refuses changes that a page of another site sends through the browser of an operator. (#16, #20, #22)
- DINIS does not start with a filter for client IPs that has an invalid address, or a value but no item. Before, such a filter could let all clients in. (No value is still no filter.) (#16, #23)
- Nginx replaces the `X-Forwarded-For` header of the client, so a client cannot pass the filter for client IPs with it. (#16)
- The dashboard loads no file from other sites (before: fonts from Google), and it has a Content-Security-Policy. (#42)
- The API token and the query string of a page do not get into the access log of Nginx. (#39, #40)
- The Docker build gets only the Go code, and not `.env`, the data file or the TLS key. (#34)
- With the new `.env.example`, InfluxDB and Explorer are open only on the server. (#46)
- The README has the steps to change the InfluxDB token and to remove unknown tokens. (#46, #49)

### Corrections

- InfluxDB export: a tab, a line break or a backslash at the end of an alias stopped the export of the host, and an alias that is not UTF-8 stopped the export of all hosts. (#17)
- A change that DINIS cannot save has no effect. Before, the request got `500`, but DINIS used the change. (#26)
- Some requests with wrong values stopped with a panic: a very large `page`, and a CSV file with an error in the first column. (#15)
- A very large discovery interval started a sweep each minute. (#15)
- Requests for files that do not exist used more and more memory. (#43)
- Settings outside their range: the API and the log show the value that DINIS uses. (#28)
- `-host ::1` works, and the log shows the address on which DINIS listens. (#27)
- InfluxDB and DINIS read the same number of days from `INFLUXDB3_RETENTION_DAYS`. (#37)
- The health check of the container uses `DINIS_PORT` and `DINIS_HOST`, and it sends no request to a proxy. (#44, #45)
- Repeated save errors do not fill the log, and the answer for such an error does not have the path of the data file. (#29, #41)
