#!/bin/sh
# Runs the prober tests that need real ICMP sockets (pkg/pinger/icmp_netns_test.go) in a
# private network namespace. No root is needed: unshare maps the user to root in a new user
# namespace, which owns the new network namespace.
#
# The namespace has the loopback interface, ping sockets allowed for this group, and veth0
# (10.99.0.1/24) whose peer has no address, so no other address of this network answers ARP
# (the tests use 10.99.0.77 and 10.99.0.78).
#
# Usage: scripts/netns-test.sh [go test flags], e.g. scripts/netns-test.sh -v -race
set -e
cd "$(dirname "$0")/.."
# A system can refuse the namespaces. Measured on Ubuntu 26.04, where
# kernel.apparmor_restrict_unprivileged_userns is 1: unshare stops with "write failed
# /proc/self/uid_map: Operation not permitted".
if ! unshare --user --map-root-user --net true; then
  echo "netns-test.sh: could not make a new user namespace with a network namespace (see the message above)." >&2
  echo "If the system refuses it: on Ubuntu, AppArmor can be the cause. This command permits such" >&2
  echo "namespaces for all programs until the next start of the system:" >&2
  echo "  sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0" >&2
  exit 1
fi
# -run: the tests with a name that starts with TestNetns. The CI step that runs this script
# compares the names of the tests that only a build with the tag has with the names of the
# tests that passed here. So give such a name to each test with the tag, and to no other
# test, and put the test in pkg/pinger.
exec unshare --user --map-root-user --net sh -ec '
  ip link set lo up
  ip link add veth0 type veth peer name veth1
  ip addr add 10.99.0.1/24 dev veth0
  ip link set veth0 up
  ip link set veth1 up
  echo "0 0" > /proc/sys/net/ipv4/ping_group_range
  go test -tags netns -count=1 -run "^TestNetns" "$@" ./pkg/pinger
' netns-test "$@"
