#!/usr/bin/env bash
# Install or upgrade Tracker as a systemd service on Debian 13, behind the
# Burrow portal.
#
# Burrow has to be installed first (from its own checkout: sudo
# deploy/install.sh there): it does the HTTPS and the logging in for the web
# UI, holds the database Tracker's tables are a schema of, and supplies the
# functions this script is made of (/usr/local/lib/burrow/install-lib.sh).
# The phones come in through it too (the Android app is signed in through the
# Burrow app); Tracker's own port stays open for those not yet connected,
# until TRACKER_ADDR=off closes it.
#
# Usage (as root):
#   deploy/install.sh                 # build with the local Go toolchain (as the checkout's owner, into dist/tracker)
#   deploy/install.sh dist/tracker    # install a prebuilt binary (e.g. from `make dist`)
#
# What it does:
#   1. creates the system user "tracker", and in Burrow's database the role
#      and schema of the same name (the service logs in over the local socket
#      by peer authentication, so there is no database password);
#   2. on a machine that runs Tracker 0.1 (a SQLite file of its own): moves
#      it behind Burrow with deploy/migrate-to-burrow.sh, once. The SQLite
#      file is copied first and left untouched; the phones' port is kept;
#   3. installs the binary, the systemd unit and /etc/tracker/tracker.env,
#      and registers Tracker with the portal (/etc/burrow/apps.d);
#   4. starts the service, which creates or upgrades its schema itself (an
#      existing one is first dumped to /var/lib/tracker/backups).
#
# It installs no packages: PostgreSQL and its client tools (pg_dump, for the
# dump before a schema upgrade) came with Burrow.
#
# Idempotent: re-running upgrades the binary and unit and restarts the
# service; /etc/tracker/tracker.env and the data are left untouched. If the
# new binary does not start, the previous one is put back (never a 0.1 one:
# see 4). This is also what Burrow's Updates page runs (as root, with
# BURROW_UPDATER=1).
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEPLOY_DIR="$REPO_DIR/deploy"

LIB=/usr/local/lib/burrow/install-lib.sh
if [[ ! -r "$LIB" ]]; then
    echo "install.sh: Burrow is not installed on this machine ($LIB is missing)." >&2
    echo "Tracker runs behind the Burrow portal from 0.2: install that first, from a checkout of the" >&2
    echo "burrow repository (sudo deploy/install.sh), then run this again. (A Tracker 0.1 that is" >&2
    echo "running here has not been touched: the phones go on reporting to it.)" >&2
    exit 1
fi
# shellcheck source=/dev/null
. "$LIB"

NAME=tracker
SVC_USER=tracker
UNIT=tracker.service
BIN_DST=/usr/local/bin/tracker
ENV_DIR=/etc/tracker
ENV_DST=$ENV_DIR/tracker.env
STATE_DIR=/var/lib/tracker
DEFAULT_ADDR=:8081                              # these two as in tracker.service
DEFAULT_WEB_ADDR=unix:/run/tracker/tracker.sock

burrow_require_root "$@"
burrow_require_burrow
[[ ${BURROW_LIB_VERSION:-0} -ge 1 ]] || die "the Burrow installed here is too old for this Tracker: update Burrow first"
for f in tracker.service tracker.env.example tracker.conf tracker.svg migrate-to-burrow.sh; do
    [[ -f "$DEPLOY_DIR/$f" ]] || die "deploy files not found in $DEPLOY_DIR (missing $f)"
done
# The registry entry is a KEY="VALUE" file with this path in it.
case "$REPO_DIR" in
    *\"*|*$'\n'*) die "this checkout's path ($REPO_DIR) contains a quote or a newline; move it" ;;
esac

# env_get FILE KEY: print KEY's value from a systemd environment file (the
# last uncommented KEY= line, quotes removed), and fail when no line sets it:
# unlike burrow_env_get, this tells "set to nothing" from "not set" (the
# unit's default).
env_get() {
    local line
    line=$(grep -E "^[[:space:]]*$2=" "$1" 2>/dev/null | tail -n1) || return 1
    line=${line#*=}
    printf '%s' "$line" | tr -d '"'"'"
}

# url_host ADDR: the host part of a listen address, as a URL needs it: this
# machine's first address when it listens on all of them.
url_host() {
    local host=${1%:*}
    host=${host#[}; host=${host%]}
    if [[ -z "$host" || "$host" == "0.0.0.0" || "$host" == "::" ]]; then
        host=$(hostname -I 2>/dev/null | awk '{print $1}')
        host=${host:-$(hostname)}
    fi
    [[ "$host" != *:* ]] || host="[$host]"
    printf '%s' "$host"
}

# --- 1. Obtain the binary ---------------------------------------------------
# First, so a build failure leaves the machine untouched. burrow_build
# compiles as the checkout's owner (with their Go caches and their git
# access to github.com/lopezec007/burrow, a private module this one
# imports), so root never runs the compiler in the checkout or leaves
# root-owned files behind there.
TMP=$(mktemp -d)
migrated=0
# Stopping part-way after a 0.1 installation was moved must not pass for
# "nothing happened": say where things stand.
finish() {
    local rc=$?
    rm -rf "$TMP"
    if [[ $rc -ne 0 && $migrated == 1 ]]; then
        echo "install.sh: Tracker 0.1 HAS been moved behind Burrow (its data is in Burrow's database, its SQLite file untouched)," >&2
        echo "    but installing 0.2 did not finish: see above. Tracker may not be running, and then the phones' reports" >&2
        echo "    wait. Fix the cause and run this installer again; it carries on from here. (Going back to 0.1 instead:" >&2
        echo "    README, Upgrading from 0.1.)" >&2
    fi
    exit $rc
}
trap finish EXIT

if [[ $# -ge 1 ]]; then
    BIN_SRC=$1
    [[ -f "$BIN_SRC" ]] || die "prebuilt binary not found: $BIN_SRC"
    [[ -x "$BIN_SRC" ]] || die "prebuilt binary is not executable: $BIN_SRC"
    log "using prebuilt binary $BIN_SRC"
else
    BIN_SRC="$TMP/tracker"
    burrow_build "$REPO_DIR" "$NAME" "$BIN_SRC"
fi
"$BIN_SRC" -version >/dev/null || die "$BIN_SRC does not run on this machine"

# --- 2. System user, database role and schema --------------------------------
# (A machine that ran Tracker 0.1 has the user already, with /var/lib/tracker
# as its home; that is left as it is.)
burrow_system_user "$SVC_USER" "tracker service"
burrow_db_schema "$NAME"

# --- 3. A Tracker 0.1 installation moves in ----------------------------------
# Its SQLite file's data into the schema just made, its configuration into
# the new shape (the phones' port kept). Done once: afterwards there is
# nothing left for --check to find.
# (Status 3: the SQLite file and the schema could both be the data in use.
# The script has said so and how to choose; nothing is installed until then.)
rc=0
"$DEPLOY_DIR/migrate-to-burrow.sh" --check || rc=$?
case $rc in
    0)  log "this machine has a Tracker 0.1 installation: moving it behind Burrow"
        "$DEPLOY_DIR/migrate-to-burrow.sh" --binary "$BIN_SRC"
        migrated=1 ;;
    1)  ;;
    *)  die "Tracker 0.2 was not installed, and what was running is still running (see above)" ;;
esac

# --- 4. Binary ---------------------------------------------------------------
# Copy then rename (burrow_install_binary), so a running service is never
# left with a half-written or "text file busy" binary; the binary from
# before is kept as tracker.prev, for burrow_restart to put back if the new
# one does not start.
burrow_install_binary "$BIN_SRC" "$BIN_DST"
# Except when that binary is Tracker 0.1 (or 0.0). Under the new unit it
# need not fail: given a SQLite path it can write to (TRACKER_DB in a
# drop-in, or in a tracker.env that is not converted yet) it starts happily,
# on a new, empty file where there is none, and the phones' port is open
# again: they would report into a file nothing reads. It is kept under
# another name, for the way back; a 0.2 that does not start is left not
# running instead.
prev=$("$BIN_DST.prev" -version 2>/dev/null || true)
if [[ -f "$BIN_DST.prev" && "$prev" =~ ^tracker\ 0\.[01]\. ]]; then
    mv -f "$BIN_DST.prev" "$BIN_DST.pre-burrow"
    log "kept the binary from before, $(cut -d' ' -f1-2 <<<"$prev"), as $BIN_DST.pre-burrow (it is not the one to fall back on)"
fi

# --- 5. Unit and environment file --------------------------------------------
# Tracker 0.1's unit may be running still (a 0.1 whose data was moved
# earlier and that was then gone back to): burrow_restart below stops it
# when it starts the new one. An existing tracker.env is never touched (the
# one 0.1 had was converted in 3).
burrow_install_unit "$DEPLOY_DIR/tracker.service"
burrow_install_env "$DEPLOY_DIR/tracker.env.example" "$ENV_DST" "$SVC_USER"

# --- 6. The portal's registry --------------------------------------------------
# REPO is this checkout: what Burrow's Updates page fetches and installs.
# Registering also puts the portal's user in the group tracker, which is what
# lets it (and nothing else) reach the web UI's socket.
conf=$(<"$DEPLOY_DIR/tracker.conf")
printf '%s\n' "${conf//@REPO@/"$REPO_DIR"}" >"$TMP/tracker.conf"
burrow_register_app "$TMP/tracker.conf" "$DEPLOY_DIR/tracker.svg"

# --- 7. Service --------------------------------------------------------------
# On failure: the log, the previous binary put back (when there is one that
# may be), and exit 1. On success: the Updates page is told (not when the
# updater runs this).
burrow_restart "$UNIT" "$BIN_DST"

# --- 8. Report ---------------------------------------------------------------
addr=$(env_get "$ENV_DST" TRACKER_ADDR) || addr=$DEFAULT_ADDR
web=$(env_get "$ENV_DST" TRACKER_WEB_ADDR) || web=$DEFAULT_WEB_ADDR
portal=$(burrow_env_get "$BURROW_ETC/burrow.env" BURROW_ADDR)
portal=${portal:-0.0.0.0:443}
scheme=https; default_port=443
if [[ "$(burrow_env_get "$BURROW_ETC/burrow.env" BURROW_TLS)" == off ]]; then scheme=http; default_port=80; fi
url="$scheme://$(url_host "$portal")"
[[ "${portal##*:}" == "$default_port" ]] || url="$url:${portal##*:}"
socket=$(burrow_conf_get "$BURROW_APPS_DIR/$NAME.conf" SOCKET)

echo
echo "$("$BIN_DST" -version) is running, behind Burrow."
echo "  Phones:    through the portal: the Android app connects with the Burrow app on the phone (Burrow 0.6.0 or later)"
if [[ "$addr" == off ]]; then
    echo "             (their own port is closed: TRACKER_ADDR=off)"
else
    echo "             Their own port, http://$(url_host "$addr"):${addr##*:}/ (TRACKER_ADDR: plain HTTP, no login), is still open for"
    echo "             phones not yet connected: keep it on the private network, and close it with TRACKER_ADDR=off"
    echo "             in $ENV_DST once none is left."
fi
echo "  Web UI:    $url/tracker/   (or the portal's name, if it has one: Tracker is on its launcher)"
echo "             log in at the portal, with Burrow's users; everyone who can log in sees every entity"
echo "             and can delete history"
echo "  Config:    $ENV_DST   (edit, then: systemctl restart tracker)"
echo "  Database:  schema \"tracker\" of PostgreSQL database \"$BURROW_DB\"   (sudo -u tracker psql $BURROW_DB)"
echo "  Backup:    sudo -u postgres pg_dump -Fc $BURROW_DB > burrow-\$(date +%F).dump   (the portal and every app)"
echo "             (an upgrade that changes Tracker's schema first dumps it to $STATE_DIR/backups)"
echo "  Logs:      journalctl -u tracker -f"
if [[ $migrated == 1 ]]; then
    echo "  Moved:     this was a Tracker 0.1 installation; the phones keep their port and API: what else"
    echo "             there is to know is in the migration's own output above."
fi
# 0.1's SQLite file, moved and kept: it still has everything, deleted
# positions included, until someone removes it.
for marker in "$STATE_DIR"/*.moved-to-burrow; do
    [[ -f "$marker" ]] || continue
    echo "  Old data:  ${marker%.moved-to-burrow}, Tracker 0.1's SQLite file, is kept, unused: it still holds every"
    echo "             position up to the move, deleted ones included. Delete it once the move is known to be"
    echo "             good (how: $marker)."
done
if [[ "$web" != "unix:$socket" ]]; then
    warn "TRACKER_WEB_ADDR in $ENV_DST is ${web:-empty}, but the portal looks for the web UI at $socket (tracker.conf, SOCKET=): it cannot reach it"
fi
