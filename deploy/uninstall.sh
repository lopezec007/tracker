#!/usr/bin/env bash
# Remove the Tracker service from this machine.
#
# Usage (as root):
#   deploy/uninstall.sh            # stop and remove the service, unit and binary, and take
#                                  # Tracker off the portal's launcher; KEEP its data (its
#                                  # schema in Burrow's database), /etc/tracker,
#                                  # /var/lib/tracker and the system user
#   deploy/uninstall.sh --purge    # also DROP Tracker's schema and database role, and remove
#                                  # /etc/tracker, /var/lib/tracker and the system user (asks first)
#
# The database itself is Burrow's and stays. A Tracker 0.1 SQLite file left
# from before the move behind Burrow (/var/lib/tracker/tracker.db, and the
# copies 0.1 kept beside it, tracker.db.bak-...) is not deleted either:
# --purge leaves it where it is, root's, and says so.
#
# PostgreSQL and Burrow are left installed either way.
set -euo pipefail

NAME=tracker
SVC_USER=tracker
UNIT=tracker.service
UNIT_DST=/etc/systemd/system/$UNIT
BIN_DST=/usr/local/bin/tracker
DB_NAME=burrow
ENV_DIR=/etc/tracker
STATE_DIR=/var/lib/tracker
APPS_DIR=/etc/burrow/apps.d
UPDATE_DIR=/var/lib/burrow/update

die() { echo "uninstall.sh: $*" >&2; exit 1; }
log() { echo "==> $*"; }
pg() { runuser -u postgres -- psql -X -v ON_ERROR_STOP=1 -tA "$@"; }

PURGE=0
case "${1:-}" in
    "") ;;
    --purge) PURGE=1 ;;
    *) die "unknown argument: $1 (usage: $0 [--purge])" ;;
esac
[[ $EUID -eq 0 ]] || die "must be run as root (try: sudo $0 $*)"

if [[ -f "$UNIT_DST" ]]; then
    log "stopping and disabling $UNIT"
    systemctl disable --now "$UNIT" >/dev/null 2>&1 || true
else
    log "$UNIT not installed"
fi
rm -f "$UNIT_DST"
systemctl daemon-reload
systemctl reset-failed "$UNIT" >/dev/null 2>&1 || true
log "removing $BIN_DST"
rm -f "$BIN_DST" "$BIN_DST.prev" "$BIN_DST.pre-burrow" "$BIN_DST.migrating" "$BIN_DST.tmp" "$BIN_DST.prev.tmp"

# Off the portal's launcher and its Updates page; the portal notices by
# itself. What the updater wrote about Tracker goes too: it is about a
# checkout that is no longer registered.
if [[ -e "$APPS_DIR/$NAME.conf" || -e "$APPS_DIR/$NAME.svg" ]]; then
    log "unregistering tracker from Burrow ($APPS_DIR/$NAME.conf)"
    rm -f "$APPS_DIR/$NAME.conf" "$APPS_DIR/$NAME.svg"
fi
rm -f "$UPDATE_DIR/status/$NAME.json" "$UPDATE_DIR/log/$NAME.log" \
    "$UPDATE_DIR/notes/$NAME.txt" "$UPDATE_DIR/notes/$NAME.last.txt"

# Tracker 0.1's SQLite files in the state directory: each file whose data
# was moved (the note beside it says so) and the default one, with what
# belongs to them (write-ahead log, index, the note, and the copies 0.1 took
# beside it before its own schema upgrades).
legacy=()
if [[ -d "$STATE_DIR" ]]; then
    bases=("$STATE_DIR/tracker.db")
    for m in "$STATE_DIR"/*.moved-to-burrow; do
        if [[ -f "$m" && "${m%.moved-to-burrow}" != "$STATE_DIR/tracker.db" ]]; then bases+=("${m%.moved-to-burrow}"); fi
    done
    for b in "${bases[@]}"; do
        [[ -f "$b" && ! -L "$b" ]] || continue
        for f in "$b" "$b-wal" "$b-shm" "$b.moved-to-burrow" "$b".bak-*; do
            if [[ -e "$f" ]]; then legacy+=("$(basename "$f")"); fi
        done
    done
fi

if [[ $PURGE -eq 0 ]]; then
    echo
    echo "Service removed. Kept: Tracker's data (schema \"$NAME\" of the PostgreSQL database \"$DB_NAME\"),"
    echo "$ENV_DIR, $STATE_DIR (backups$([[ ${#legacy[@]} -gt 0 ]] && echo ", and the Tracker 0.1 SQLite file")) and the system user."
    echo "Re-run with --purge to delete those too."
    exit 0
fi

echo
echo "--purge will permanently DELETE the schema \"$NAME\" of the PostgreSQL database"
echo "\"$DB_NAME\": every entity and the whole history of every phone, and the copies and"
echo "dumps in $STATE_DIR/backups; and $ENV_DIR, the configuration. There is no undo."
if [[ ${#legacy[@]} -gt 0 ]]; then
    echo "The Tracker 0.1 SQLite file in $STATE_DIR is NOT deleted (${legacy[*]})."
fi
read -r -p "Type the schema name to confirm: " answer
[[ "$answer" == "$NAME" ]] || die "not confirmed; nothing more was deleted"

if command -v psql >/dev/null && runuser -u postgres -- psql -X -tAc 'SELECT 1' >/dev/null 2>&1; then
    if [[ $(pg -c "SELECT 1 FROM pg_database WHERE datname = '$DB_NAME'") == 1 ]]; then
        log "dropping schema $NAME from database $DB_NAME"
        pg -d "$DB_NAME" -c "DROP SCHEMA IF EXISTS $NAME CASCADE"
        if [[ $(pg -c "SELECT 1 FROM pg_roles WHERE rolname = '$SVC_USER'") == 1 ]]; then
            pg -d "$DB_NAME" -c "DROP OWNED BY $SVC_USER"
        fi
    fi
    if [[ $(pg -c "SELECT 1 FROM pg_roles WHERE rolname = '$SVC_USER'") == 1 ]]; then
        log "dropping database role $SVC_USER"
        pg -c "DROP ROLE $SVC_USER"
    fi
else
    echo "uninstall.sh: warning: PostgreSQL is not reachable; schema and role not dropped" >&2
fi

log "removing $ENV_DIR"
rm -rf "$ENV_DIR"
if [[ ${#legacy[@]} -gt 0 ]]; then
    # Everything in the state directory but the 0.1 files.
    log "removing $STATE_DIR, except the Tracker 0.1 SQLite file"
    keep=()
    for f in "${legacy[@]}"; do keep+=(! -name "$f"); done
    find "$STATE_DIR" -mindepth 1 -maxdepth 1 "${keep[@]}" -exec rm -rf --one-file-system {} +
    chown -R root:root "$STATE_DIR"
    chmod 0700 "$STATE_DIR"
    chmod 0600 "${legacy[@]/#/$STATE_DIR/}"
    echo "        kept: ${legacy[*]/#/$STATE_DIR/} (now root's). To delete it too: sudo rm -r $STATE_DIR"
else
    log "removing $STATE_DIR"
    rm -rf --one-file-system "$STATE_DIR"
fi
# The portal's user was put in the group so that it could reach the web UI's
# socket; the group is about to go.
if getent passwd burrow >/dev/null && getent group "$SVC_USER" >/dev/null; then
    gpasswd -d burrow "$SVC_USER" >/dev/null 2>&1 || true
fi
if getent passwd "$SVC_USER" >/dev/null; then
    log "removing system user $SVC_USER"
    userdel "$SVC_USER" || true
fi
if getent group "$SVC_USER" >/dev/null; then groupdel "$SVC_USER" >/dev/null 2>&1 || true; fi
echo "Purged."
