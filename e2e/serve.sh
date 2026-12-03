#!/usr/bin/env bash
# One installation for the browser tests (see playwright.config.js): build the
# tracker into DIR, fill SCHEMA of the scratch database with the demo data
# (cmd/devtool, which also sees to the Core schema and its users), and serve
# it as Alex. The server's log (a line per request, and who deleted what)
# goes to DIR/server.log, not into the test report.
#
#   serve.sh DIR WEB_PORT PHONES_PORT DATABASE_URL SCHEMA
set -euo pipefail
dir=$1 web=$2 phones=$3 dsn=$4 schema=$5
cd "$(dirname "${BASH_SOURCE[0]}")/.."
go build -o "$dir/tracker" .
go run ./cmd/devtool demo "$dsn" "$schema"
exec "$dir/tracker" -addr "127.0.0.1:$phones" -web-addr "127.0.0.1:$web" -db "$dsn" -schema "$schema" -backup-dir off \
    -dev-user Alex -tile-url 'https://tiles.test/{z}/{x}/{y}.png' 2>"$dir/server.log"
