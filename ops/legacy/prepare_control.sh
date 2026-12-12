#!/bin/bash
# Initialize a fresh controller with the installed host-side sbctl binary.
set -euo pipefail
[[ $EUID -eq 0 ]]
test -x /opt/sbctl/bin/sbctl
test -f /opt/sbctl/config/server.toml
test -f /opt/sbctl/config/server.host.toml
test ! -e /opt/sbctl/data/control/control.db
test ! -e /opt/sbctl/data/traffic/traffic.db
test ! -e /opt/sbctl/config/admin.initial
install -d -m 0755 /opt/sbctl/config /opt/sbctl/data
install -d -m 0700 -o 10001 -g 10001 /opt/sbctl/data/control /opt/sbctl/data/traffic /opt/sbctl/backups /opt/sbctl/backups/controller
install -d -m 0755 -o 10001 -g 10001 /opt/sbctl/data/publication /opt/sbctl/data/publication/subscriptions /opt/sbctl/data/inventory /opt/sbctl/data/telemetry
install -d -m 0755 -o 10003 -g 10003 /opt/sbctl/data/subscription-access
install -d -m 0755 /opt/sbctl/data/discovery
SBCTL_CONFIG=/opt/sbctl/config/server.host.toml /opt/sbctl/bin/sbctl initialize --password-file /opt/sbctl/config/admin.initial
chown 10001:10001 /opt/sbctl/config/master.key /opt/sbctl/data/control/* /opt/sbctl/data/traffic/*
printf 'control prepared; initial password stored in /opt/sbctl/config/admin.initial\n'
