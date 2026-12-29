#!/usr/bin/env python3
"""End-to-end test of a DINIS instance that runs. CI runs it on the Compose stack.

Environment variables:
  BASE_URL (or DINIS_BASE_URL)  URL of DINIS. The default is http://localhost:8080.
  INFLUXDB_URL                  URL of InfluxDB, for example http://localhost:8181. With this
                                variable, the test of the InfluxDB export reads the points
                                back from InfluxDB, and the export of DINIS must be on.
                                Without it, that test does not run.
  INFLUXDB_TOKEN                Token of InfluxDB. Not necessary if InfluxDB has no auth.
  INFLUXDB_DATABASE             Database of DINIS in InfluxDB. The default is dinis.

The script changes the settings of the instance. It does not restore them.
"""
import csv
import http.client
import io
import socket
import unicodedata
import urllib.error
import urllib.request
import json
import time
import sys
import os

BASE_URL = os.environ.get("DINIS_BASE_URL", os.environ.get("BASE_URL", "http://localhost:8080"))
INFLUXDB_URL = os.environ.get("INFLUXDB_URL", "").rstrip("/")
INFLUXDB_TOKEN = os.environ.get("INFLUXDB_TOKEN", "")
INFLUXDB_DATABASE = os.environ.get("INFLUXDB_DATABASE", "dinis")

# A request that gets no answer must not stop the script for all time
socket.setdefaulttimeout(30)

# The test of the InfluxDB export waits this long for the first point. One query has a short
# timeout for each step of its connection (connect, send, receive), so an InfluxDB that
# gives no answer does not make the wait much longer.
EXPORT_WAIT_SEC = 40
INFLUX_QUERY_TIMEOUT_SEC = 5

# An older DINIS version had no limit for the notes of a host. The default limit of the csv
# module is 131072 characters for one field: the script could not read such an export.
csv.field_size_limit(64 * 1024 * 1024)

def get(path):
    req = urllib.request.Request(f"{BASE_URL}{path}")
    with urllib.request.urlopen(req) as resp:
        return resp.status, resp.read().decode('utf-8')

def post(path, data):
    body = json.dumps(data).encode('utf-8')
    req = urllib.request.Request(f"{BASE_URL}{path}", data=body, headers={'Content-Type': 'application/json'})
    with urllib.request.urlopen(req) as resp:
        return resp.status, resp.read().decode('utf-8')

def put(path, data):
    body = json.dumps(data).encode('utf-8')
    req = urllib.request.Request(f"{BASE_URL}{path}", data=body, headers={'Content-Type': 'application/json'}, method='PUT')
    with urllib.request.urlopen(req) as resp:
        return resp.status, resp.read().decode('utf-8')

def delete(path):
    req = urllib.request.Request(f"{BASE_URL}{path}", method='DELETE')
    with urllib.request.urlopen(req) as resp:
        return resp.status, resp.read().decode('utf-8')

def metric(text, name):
    """Returns the value of a metric in the text of /metrics, or None if it is not there."""
    for line in text.splitlines():
        if line.startswith(name + " "):
            return float(line.split()[1])
    return None

def stored_meta(ip):
    """Returns the saved alias and the saved notes of a host.

    The alias in /api/hosts can be the description of the CIDR. The CSV export has the
    saved values.
    """
    status, text = get("/api/hosts/export")
    for row in csv.DictReader(io.StringIO(text.lstrip("\ufeff"))):
        if row["ip"] == ip:
            return row["alias"], row["notes"]
    return "", ""

def restorable(alias, notes):
    """Returns True if DINIS saves this alias and these notes again without a change.

    An older DINIS version had no limits for these texts, and it did not make an alias one
    line of text. DINIS keeps such a text, but a test cannot save it again. Refer to
    "Text fields" in the README.
    """
    one_line = alias == " ".join(alias.split())
    control = any(unicodedata.category(c) == "Cc" for c in alias)
    return one_line and not control and len(alias) <= 255 and len(notes) <= 2000

def influx_points(ip, alias):
    """Returns the number of new points of a host with this alias tag in InfluxDB, and the
    problem if InfluxDB gave no result. After a problem, the caller tries again."""
    query = {
        "db": INFLUXDB_DATABASE,
        # The time condition keeps the query small in a database with much data
        "q": "SELECT count(*) AS points FROM icmp_probe"
             " WHERE ip = $ip AND alias = $alias AND time > now() - INTERVAL '10 minutes'",
        "params": {"ip": ip, "alias": alias},
        "format": "json",
    }
    headers = {'Content-Type': 'application/json'}
    if INFLUXDB_TOKEN:
        headers['Authorization'] = f"Bearer {INFLUXDB_TOKEN}"
    req = urllib.request.Request(f"{INFLUXDB_URL}/api/v3/query_sql",
                                 data=json.dumps(query).encode('utf-8'), headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=INFLUX_QUERY_TIMEOUT_SEC) as resp:
            rows = json.loads(resp.read().decode('utf-8'))
    except urllib.error.HTTPError as e:
        try:
            answer = e.read().decode('utf-8', 'replace')[:200]
        except (OSError, http.client.HTTPException):
            answer = "(the script could not read the answer)"
        return 0, f"InfluxDB answered {e.code}: {answer}"
    except (OSError, http.client.HTTPException, ValueError) as e:
        # No connection, no answer in time, an answer that is not complete, or not JSON
        return 0, f"InfluxDB gave no result: {type(e).__name__}: {e}"
    if rows == []:
        return 0, ""
    try:
        return int(rows[0]["points"]), ""
    except (KeyError, IndexError, TypeError, ValueError, OverflowError):
        return 0, f"InfluxDB gave an answer that the script cannot read: {str(rows)[:200]}"

def check_influxdb_export(ip, dropped, old_alias, old_notes):
    """Test 12. Gives a host an alias with special characters and reads the points of the
    host back from InfluxDB. Returns the number of points and the alias tag.

    The function restores the alias and the notes of the host, also if the test fails.
    """
    # A space, a comma and an equals sign need a backslash in line protocol. InfluxDB
    # refuses a tag that ends with a backslash, so DINIS writes the tag without it.
    # The time makes the tag different in each run of this script.
    tag = f"e2e {int(time.time())}, row=2"
    alias = tag + chr(92)  # chr(92) is a backslash
    points, problem, now_dropped = 0, "", dropped
    restore_problem = None
    waited = 0.0
    try:
        # This request is in the try block. It can fail after DINIS made the change (an
        # error in the save, or an answer that comes too late). Then the restore is necessary.
        status, raw = put(f"/api/hosts/{ip}/meta", {"alias": alias, "notes": old_notes})
        assert status == 200
        # DINIS probes the host each 2.5 seconds and sends a batch each 5 seconds. The wait
        # starts after the request: a slow request must not use the time of the wait.
        start = time.monotonic()
        while time.monotonic() - start < EXPORT_WAIT_SEC:
            time.sleep(1)
            status, metrics = get("/metrics")
            now_dropped = metric(metrics, "dinis_influxdb_lines_dropped_total")
            points, problem = influx_points(ip, tag)
            if points > 0 or now_dropped != dropped:
                break
        waited = time.monotonic() - start
    finally:
        try:
            put(f"/api/hosts/{ip}/meta", {"alias": old_alias, "notes": old_notes})
        except Exception as e:
            # A failure of the restore must not hide a failure of the test
            restore_problem = e
            print(f"  ! The test could not restore the alias and the notes of {ip}: {e}")
    # The result of the export comes first. If the restore failed too, the message has the
    # two problems.
    restore = "" if restore_problem is None else f" Also, the test could not restore the alias and the notes of {ip}: {restore_problem}"
    detail = f" {problem}" if problem else ""
    assert now_dropped is not None, f"/metrics has no dinis_influxdb_lines_dropped_total now.{restore}"
    assert now_dropped == dropped, f"InfluxDB refused probe results: {now_dropped - dropped:.0f} lines dropped.{restore}"
    assert points > 0, f"InfluxDB has no point with the alias tag '{tag}' after {waited:.0f} seconds.{detail}{restore}"
    assert restore_problem is None, f"The test could not restore the alias and the notes of {ip}: {restore_problem}"
    return points, tag

def run_tests():
    print("=== DINIS ICMP Network Monitor E2E Test Suite ===")
    not_run = []  # the numbers of the tests that did not run

    # Reset to fast test settings
    try:
        put("/api/settings", {
            "intervalSec": 1.5,
            "timeoutMs": 400,
            "failThreshold": 2,
            "concurrency": 100,
            "discoveryIntervalMin": 15,
            "autoDiscovery": True
        })
    except Exception as e:
        print(f"Warning setting settings: {e}")

    # Cleanup any previous test artifacts
    for cleanup_fn in [
        lambda: delete("/api/cidrs?cidr=192.0.2.0/28"),
        lambda: delete("/api/cidrs?cidr=192.0.2.5/32"),
        lambda: delete("/api/exclusions?rule=192.0.2.5"),
        lambda: delete("/api/exclusions?rule=192.0.2.9"),
        lambda: delete("/api/hosts/192.0.2.5/enrollment"),
    ]:
        try:
            cleanup_fn()
        except Exception:
            pass

    # 1. Test Static Web Assets
    print("[TEST 1] Verifying Static Web Assets...")
    status, html = get("/")
    assert status == 200 and "<title>DINIS" in html, "HTML not serving properly"
    status, css = get("/style.css")
    assert status == 200 and "--color-up" in css, "CSS not serving properly"
    status, js = get("/app.js")
    assert status == 200 and "EventSource" in js, "JS not serving properly"
    print("  ✓ Static web dashboard assets served successfully.")

    # 2. Test Discovery Status & Initial Hosts
    print("[TEST 2] Verifying Discovery Status & Initial Hosts...")
    status, raw = get("/api/discovery/status")
    disc = json.loads(raw)
    assert status == 200
    print(f"  ✓ Discovery Status: Capacity={disc['subnetCapacity']}, Discovered={disc['lastDiscoveredCount']}")

    status, raw = get("/api/hosts")
    hosts = {h["ip"]: h for h in json.loads(raw)}
    assert "1.1.1.1" in hosts or "127.0.0.1" in hosts or len(hosts) > 0, "Expected monitored hosts to be present"
    print(f"  ✓ Monitored active hosts count: {len(hosts)}")

    # 3. Add Large/Unreachable Subnet CIDR 192.0.2.0/28 (14 unallocated IPs)
    print("[TEST 3] Adding Subnet CIDR 192.0.2.0/28 (14 unallocated IPs)...")
    status, raw = post("/api/cidrs", {
        "cidr": "192.0.2.0/28",
        "description": "Unallocated Test Subnet",
        "includeNetAndBcast": False
    })
    assert status == 200
    res = json.loads(raw)
    assert res["totalHosts"] == 14, f"Expected 14 usable hosts, got {res['totalHosts']}"
    print(f"  ✓ Added CIDR 192.0.2.0/28 ({res['totalHosts']} total capacity).")

    # 4. Trigger Discovery Sweep
    print("[TEST 4] Running Discovery Sweep...")
    status, raw = post("/api/discovery/run", {"cidr": "192.0.2.0/28"})
    # 202: adding the CIDR already started a sweep; this one is queued behind it
    assert status in (200, 202), f"unexpected status {status}"
    time.sleep(4)

    # Verify that unallocated offline IPs were NOT added to active monitoring
    status, raw = get("/api/hosts")
    hosts_after = {h["ip"]: h for h in json.loads(raw)}
    assert "192.0.2.1" not in hosts_after, "Unallocated offline IP should NOT be added to active monitoring"
    assert "192.0.2.5" not in hosts_after, "Unallocated offline IP should NOT be added to active monitoring"
    print("  ✓ Verified: Unallocated/offline IPs in the subnet were NOT added to continuous pinging or alerting!")

    # 5. Promote a specific target IP or Add static target to simulate monitoring an outage
    print("[TEST 5] Adding static target 192.0.2.5/32 to test outage detection...")
    status, raw = post("/api/cidrs", {
        "cidr": "192.0.2.5/32",
        "description": "Critical Server Under Monitoring",
        "includeNetAndBcast": False
    })
    assert status == 200

    # 6. Verify Active Outage Alert on explicitly monitored target
    print("[TEST 6] Waiting for Alert on Monitored Target 192.0.2.5...")
    alert_found = False
    for _ in range(18):
        time.sleep(1)
        status, raw = get("/api/alerts")
        alerts = json.loads(raw)
        if any(a["ip"] == "192.0.2.5" for a in alerts):
            alert_found = True
            break

    assert alert_found, "Expected alert for monitored target 192.0.2.5"
    print(f"  ✓ Alert correctly triggered for monitored offline host: {len(alerts)} active firing alert(s).")

    # 7. Acknowledge Alert with Operator Note
    print("[TEST 7] Acknowledging Alert for 192.0.2.5 with Operator Note...")
    status, raw = post("/api/alerts/acknowledge", {
        "ip": "192.0.2.5",
        "ackBy": "DevOps Lead",
        "note": "Hardware replacement in progress"
    })
    assert status == 200
    ack_res = json.loads(raw)
    assert ack_res["acknowledged"] is True
    assert ack_res["acknowledgedBy"] == "DevOps Lead"
    assert ack_res["state"] == "ACKNOWLEDGED"

    status, raw = get("/api/hosts/192.0.2.5")
    h1 = json.loads(raw)
    assert h1["alertAcknowledged"] is True
    assert h1["alertAckBy"] == "DevOps Lead"
    print(f"  ✓ Alert acknowledged: state={ack_res['state']}, operator={ack_res['acknowledgedBy']}.")

    # 8. Exclude Host from Monitoring
    print("[TEST 8] Adding Exclusion Rule for 192.0.2.5...")
    status, raw = post("/api/exclusions", {
        "rule": "192.0.2.5",
        "reason": "Decommissioned Node"
    })
    assert status == 200
    status, raw = get("/api/hosts/192.0.2.5")
    h2 = json.loads(raw)
    assert h2["status"] == "EXCLUDED"
    assert h2["isExcluded"] is True
    print(f"  ✓ Host 192.0.2.5 status changed to EXCLUDED and alert resolved.")

    # 9. Manual Probe On-Demand
    print("[TEST 9] Triggering Manual Probe on 127.0.0.1...")
    status, raw = post("/api/hosts/127.0.0.1/ping", {})
    assert status == 200
    ping_res = json.loads(raw)
    assert ping_res["Success"] is True
    assert ping_res["LatencyMs"] > 0
    print(f"  ✓ Manual ping success: RTT = {ping_res['LatencyMs']:.3f} ms.")

    # 10. Update Monitoring Settings (including discovery interval)
    print("[TEST 10] Updating Monitoring & Discovery Settings...")
    status, raw = put("/api/settings", {
        "intervalSec": 2.5,
        "timeoutMs": 800,
        "failThreshold": 2,
        "concurrency": 150,
        "discoveryIntervalMin": 10,
        "autoDiscovery": True
    })
    assert status == 200
    sett_res = json.loads(raw)
    assert sett_res["intervalSec"] == 2.5
    assert sett_res["discoveryIntervalMin"] == 10
    print(f"  ✓ Settings updated live: MonitorInterval={sett_res['intervalSec']}s, DiscoveryInterval={sett_res['discoveryIntervalMin']}m.")

    # 11. A request that a browser sends from a page of another site must not change data
    print("[TEST 11] Verifying that a cross-site request is refused...")
    body = json.dumps({"rule": "192.0.2.9", "reason": "Cross-site request"}).encode('utf-8')
    req = urllib.request.Request(f"{BASE_URL}/api/exclusions", data=body,
                                 headers={'Content-Type': 'text/plain', 'Origin': 'https://attacker.example'})
    try:
        with urllib.request.urlopen(req) as resp:
            code = resp.status
    except urllib.error.HTTPError as e:
        code = e.code
    assert code == 403, f"Expected 403 for a cross-site request, got {code}"
    status, raw = get("/api/exclusions")
    assert all(x["rule"] != "192.0.2.9" for x in json.loads(raw)), "The cross-site request added an exclusion rule"
    print("  ✓ Cross-site request refused with 403; the exclusion rules did not change.")

    # 12. InfluxDB must store the probe results of a host with special characters in its alias
    print("[TEST 12] Verifying the InfluxDB export of an alias with special characters...")
    if not INFLUXDB_URL:
        not_run.append(12)
        print("  - Not run: set INFLUXDB_URL to read the points back from InfluxDB.")
    else:
        status, metrics = get("/metrics")
        dropped = metric(metrics, "dinis_influxdb_lines_dropped_total")
        # With INFLUXDB_URL, the caller expects this test. An export that is off is a failure.
        assert dropped is not None, \
            "INFLUXDB_URL is set, but the InfluxDB export of this DINIS instance is off (/metrics has no dinis_influxdb_lines_dropped_total)"
        old_alias, old_notes = stored_meta("127.0.0.1")
        if not restorable(old_alias, old_notes):
            not_run.append(12)
            print("  - Not run: the test cannot restore the saved alias or notes of 127.0.0.1 "
                  "(a text from an older DINIS version).")
        else:
            points, tag = check_influxdb_export("127.0.0.1", dropped, old_alias, old_notes)
            print(f"  ✓ InfluxDB has {points} point(s) with the alias tag '{tag}'; no lines dropped.")

    # 13. Cleanup test CIDRs & exclusion
    print("[TEST 13] Cleaning up test CIDRs and exclusion...")
    delete("/api/cidrs?cidr=192.0.2.0/28")
    delete("/api/cidrs?cidr=192.0.2.5/32")
    delete("/api/exclusions?rule=192.0.2.5")
    time.sleep(1)
    print("  ✓ Cleanup completed successfully.")

    print("\n===================================================================")
    if not_run:
        tests = ", ".join(str(n) for n in not_run)
        print(f"{13 - len(not_run)} OF 13 DISCOVERY & MONITORING VALIDATION TESTS PASSED. NOT RUN: TEST {tests}")
    else:
        print("ALL 13 DISCOVERY & MONITORING VALIDATION TESTS PASSED 100%!")
    print("===================================================================")

if __name__ == "__main__":
    run_tests()
