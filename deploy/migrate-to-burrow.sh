#!/usr/bin/env bash
# Move a Tracker 0.1 installation behind Burrow (Tracker 0.2).
#
# Tracker 0.1 (and 0.0) kept everything in one SQLite file
# (/var/lib/tracker/tracker.db) and served the phones' API, plain HTTP, on a
# port. From 0.2 its tables are a schema of Burrow's PostgreSQL database, and
# it has a web UI behind the portal besides. The phones' side does not
# change: same port, same API, and the server keeps its id, which the phones
# are pinned to.
#
# deploy/install.sh runs this once, when it finds a 0.1 installation; it can
# also be run by hand, as root. It does whatever of the following is still
# to do, and nothing when there is nothing left:
#
#   The data (with the service stopped)
#     1. copies the SQLite file (with its write-ahead log, which holds what
#        the service had not yet written into the file) to
#        /var/lib/tracker/backups/tracker-pre-burrow-<UTC time>.db. The file
#        itself is never changed or moved: it is the way back.
#     2. creates Tracker 0.2's tables in schema "tracker" of database
#        "burrow" (`tracker migrate`), and copies the file's data into them
#        (`tracker import-sqlite`, in one transaction): every entity, every
#        fix with its id, and the server id. Both run as the service's own
#        user: Tracker has no users of its own and touches nothing of the
#        portal's.
#     3. checks that what arrived is what the file has, and leaves a note
#        beside the file (tracker.db.moved-to-burrow) saying where its data
#        went.
#     If anything fails, the schema in "burrow" is emptied again, the old
#     service is started as it was, and nothing has changed. The script says
#     which of these it did, and what is left to do by hand if one could not
#     be done.
#
#   The configuration
#     4. writes a new /etc/tracker/tracker.env (the old one is kept as
#        tracker.env.pre-burrow). One setting is carried over: the phones'
#        address (TRACKER_ADDR), when 0.1 was given one of its own, so that
#        the phones' port does not move. The other one 0.1 had, the SQLite
#        file's path, means nothing to 0.2.
#
# Usage (as root):
#   deploy/migrate-to-burrow.sh --binary PATH   # do what is still to do, with the Tracker 0.2 binary at PATH
#   deploy/migrate-to-burrow.sh                 # the same, with /usr/local/bin/tracker (when that is 0.2 already)
#   deploy/migrate-to-burrow.sh --check         # exit 0 if there is something to do (and say what), 1 if not,
#                                               # 3 if it will not choose (see below)
#
# What it will not do is choose between two sets of data. When the SQLite
# file and Tracker's schema in Burrow's database could both be the one in
# use (the file was never moved and the schema already holds entities or
# fixes), it changes nothing, says so and how to pick one, and exits 3.
#
# Once the note is beside the file, the file is done with: the data in use
# is what Burrow's database has, whatever happens to the file afterwards (it
# is not looked at again; a 0.1 that was gone back to and wrote to it changes
# nothing here). To import it a second time instead, empty Tracker's schema
# and remove the note (README, "Upgrading from 0.1").
#
# The file still holds every position reported up to the move, including
# any that are deleted in the web UI afterwards: once the move is known to be
# good, delete it (and the copy in the backups directory). The script says
# how when it is done.
#
# Going back to 0.1 afterwards: README, "Upgrading from 0.1". In short:
# deploy/uninstall.sh, put tracker.env.pre-burrow back as tracker.env, and
# run the installer of a v0.1.0 checkout. The SQLite file is as it was at the
# moment of the move.
#
# MIGRATE_LEGACY_FILE names the SQLite file when it is not where the 0.1
# configuration says (TRACKER_DB in tracker.env or in the unit; by default
# /var/lib/tracker/tracker.db).
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEPLOY_DIR="$REPO_DIR/deploy"

SVC_USER=tracker
UNIT=tracker.service
UNIT_FILE=/etc/systemd/system/tracker.service
ENV_DIR=/etc/tracker
ENV_DST=$ENV_DIR/tracker.env
ENV_OLD=$ENV_DIR/tracker.env.pre-burrow
BIN=/usr/local/bin/tracker
STAGED=$BIN.migrating                           # the 0.2 binary, where the service's user can run it
STATE_DIR=/var/lib/tracker
OLD_ADDR=0.0.0.0:8081                           # the phones' address 0.1's unit set
NEW_ADDR=:8081                                  # the one 0.2's unit sets (the same port)

TARGET_DB=${MIGRATE_TARGET_DB:-burrow}          # Burrow's
SCHEMA=${MIGRATE_SCHEMA:-tracker}               # Tracker's schema in it
ROLE=${MIGRATE_ROLE:-tracker}                   # who owns Tracker's schema
BACKUP_DIR=${MIGRATE_BACKUP_DIR:-$STATE_DIR/backups}
DB_URL="postgres:///$TARGET_DB?host=/var/run/postgresql"

MODE=all
NEW_BIN=""
while [[ $# -gt 0 ]]; do
    case $1 in
        --check) MODE=check ;;
        --binary) [[ $# -ge 2 ]] || { echo "migrate-to-burrow.sh: --binary takes the path of the Tracker 0.2 binary" >&2; exit 2; }
                  NEW_BIN=$2; shift ;;
        *) echo "usage: $0 [--check] [--binary PATH]" >&2; exit 2 ;;
    esac
    shift
done

log()  { echo "==> $*"; }
warn() { echo "migrate-to-burrow.sh: warning: $*" >&2; }
die()  { echo "migrate-to-burrow.sh: $*" >&2; exit 1; }

# These names are written into SQL as they are: plain identifiers only.
for name in "$TARGET_DB" "$SCHEMA" "$ROLE"; do
    [[ "$name" =~ ^[a-z_][a-z0-9_]{0,62}$ ]] || die "'$name' is not a plain lower-case database, schema or role name"
done

# PostgreSQL's tools as its superuser: for looking, and for emptying the
# schema again when a move does not complete. What writes Tracker's tables
# is Tracker, as the service's user.
as_pg() { runuser -u postgres -- "$@"; }
q() { as_pg env PGOPTIONS='-c client_min_messages=warning' psql -X -v ON_ERROR_STOP=1 -tA "$@"; }

# env_get FILE KEY: the last uncommented KEY= line's value, quotes removed.
env_get() {
    [[ -f "$1" ]] || return 0
    grep -E "^[[:space:]]*$2=" "$1" 2>/dev/null | tail -n1 | cut -d= -f2- | tr -d '"'"'" || true
}
# unit_get KEY: KEY's value from an Environment= line of the installed unit
# or a drop-in beside it (Environment=KEY=VALUE, or with the assignment in
# quotes), the last one; nothing when none sets it.
unit_get() {
    local f
    for f in "$UNIT_FILE" "$UNIT_FILE.d"/*.conf; do
        [[ -f "$f" ]] || continue
        sed -n -E "s/^Environment=\"?$1=([^\"]*)\"?[[:space:]]*\$/\\1/p" "$f"
    done | tail -n1
}

# ---------------------------------------------------------------- what is there to do

# Where Tracker 0.1 keeps its SQLite file: what its configuration says (the
# environment file, else the one kept when it was converted), else what its
# unit says, else the default. (A relative path is relative to the 0.1
# unit's working directory.)
legacy_file() {
    local f=${MIGRATE_LEGACY_FILE:-}
    [[ -n "$f" ]] || f=$(env_get "$ENV_DST" TRACKER_DB)
    [[ -n "$f" ]] || f=$(unit_get TRACKER_DB)
    [[ -n "$f" ]] || f=$(env_get "$ENV_OLD" TRACKER_DB)
    [[ -n "$f" ]] || f=$STATE_DIR/tracker.db
    [[ "$f" == /* ]] || f=$STATE_DIR/$f
    printf '%s\n' "$f"
}
LEGACY_FILE=$(legacy_file)
# " (0.1)" when the installed unit is Tracker 0.1's (it names the SQLite
# file), for the messages about stopping and starting it.
OLD=""
if grep -qs '^Environment=TRACKER_DB=' "$UNIT_FILE"; then OLD=" (0.1)"; fi
MARKER=$LEGACY_FILE.moved-to-burrow

# A SQLite database, by the 16 bytes every one begins with.
is_sqlite() { [[ -f "$1" && ! -L "$1" ]] && [[ "$(head -c 15 "$1" 2>/dev/null | tr -d '\0')" == "SQLite format 3" ]]; }

pg_reachable() { command -v psql >/dev/null && q -d postgres -c 'SELECT 1' >/dev/null 2>&1; }

# How many entities and fixes Tracker's schema in Burrow's database holds,
# together: "" when it has no Entities table (or there is no such database,
# or no PostgreSQL to ask).
target_rows() {
    pg_reachable || return 0
    [[ $(q -d postgres -c "SELECT 1 FROM pg_database WHERE datname = '$TARGET_DB'") == 1 ]] || return 0
    [[ $(q -d "$TARGET_DB" -c "SELECT to_regclass('$SCHEMA.entities') IS NOT NULL AND to_regclass('$SCHEMA.fixes') IS NOT NULL") == t ]] || return 0
    q -d "$TARGET_DB" -c "SELECT (SELECT count(*) FROM $SCHEMA.entities) + (SELECT count(*) FROM $SCHEMA.fixes)"
}

# The 0.1 SQLite file is there and its data is not in Burrow's database yet:
# no note beside it says it was moved, and Tracker's schema holds no
# entities and no fixes.
need_database() {
    is_sqlite "$LEGACY_FILE" || return 1
    [[ ! -e "$MARKER" ]] || return 1
    local n; n=$(target_rows)
    [[ -z "$n" || "$n" == 0 ]]
}

# The file and the schema could both be the data in use; which, is not this
# script's to decide. Prints why (nothing when there is no such doubt: a
# file with the note beside it was moved, and is not looked at again).
conflict() {
    is_sqlite "$LEGACY_FILE" || return 0
    [[ ! -e "$MARKER" ]] || return 0
    local n; n=$(target_rows)
    [[ -n "$n" && "$n" != 0 ]] || return 0
    echo "$LEGACY_FILE is a Tracker 0.1 database that was never moved, and schema $SCHEMA of database $TARGET_DB already holds $n entities and fixes."
}

# refuse WHY: say it, and the two ways on; exit 3 with nothing changed.
refuse() {
    cat >&2 <<EOF
migrate-to-burrow.sh: $1
    Tracker 0.2 can carry on with one or the other, not both, and nothing has been changed. Choose:
      - what is in Burrow's database (the file's data is left behind, the file kept):
            sudo touch $MARKER
      - the file as it is now (what is in Tracker's schema in Burrow's database is DELETED):
            sudo -u postgres psql $TARGET_DB -c 'DROP SCHEMA $SCHEMA CASCADE' -c 'CREATE SCHEMA $SCHEMA AUTHORIZATION $ROLE'
            sudo rm -f $MARKER
    then run deploy/install.sh again.
EOF
    exit 3
}

# The environment file is 0.1's: it has the SQLite file's path (set, or
# commented out as 0.1's example had it, which is what an installation
# nobody configured has).
need_env() {
    [[ -f "$ENV_DST" ]] || return 1
    grep -qE '^[[:space:]]*#?[[:space:]]*TRACKER_DB=' "$ENV_DST"
}

why=$(conflict)
[[ -z "$why" ]] || refuse "$why"

if [[ $MODE == check ]]; then
    found=1
    if need_database; then echo "to move: the Tracker 0.1 database $LEGACY_FILE (into schema $SCHEMA of database $TARGET_DB)"; found=0; fi
    if need_env; then echo "to convert: $ENV_DST (it is Tracker 0.1's: it has the SQLite file's path)"; found=0; fi
    exit $found
fi

[[ $EUID -eq 0 ]] || die "must be run as root (try: sudo $0)"

# ---------------------------------------------------------------- the data

WORK=""
was_active=0   # 1 when this script stopped the running service
moving=0       # 1 while Tracker's schema in the target database may be half filled
db_started=0   # 1 once the move of the data has begun ...
db_done=0      # ... and 1 once it is complete (the import committed and checked)
config_started=0   # 1 once the configuration (the environment file) is being converted

# Every way out of this script goes through here. Whatever went wrong, what
# is said last is true of the machine as it is left.
cleanup() {
    local rc=$?
    trap - EXIT
    set +e
    rm -f "$STAGED"
    if [[ $rc -ne 0 && $db_started == 1 && $db_done == 0 ]]; then
        # The move did not complete. The SQLite file was never written to,
        # and the import is one transaction; put back what was touched: the
        # target schema, the service.
        local undone=1
        echo "migrate-to-burrow.sh: the move of the data did not complete; undoing it" >&2
        if [[ $moving == 1 ]]; then
            # Tracker's schema back to empty, as the installer made it.
            if ! q -d "$TARGET_DB" -c "DROP SCHEMA IF EXISTS $SCHEMA CASCADE" -c "CREATE SCHEMA $SCHEMA AUTHORIZATION $ROLE" >/dev/null 2>&1; then
                undone=0
                echo "migrate-to-burrow.sh: could not empty schema $SCHEMA in database $TARGET_DB again. Before running the installer again, do it by hand:" >&2
                echo "    sudo -u postgres psql $TARGET_DB -c 'DROP SCHEMA $SCHEMA CASCADE' -c 'CREATE SCHEMA $SCHEMA AUTHORIZATION $ROLE'" >&2
            fi
        fi
        if [[ $undone == 1 ]]; then
            echo "migrate-to-burrow.sh: nothing has been moved: $LEGACY_FILE is as it was, and Burrow's database has none of it" >&2
        else
            echo "migrate-to-burrow.sh: $LEGACY_FILE is as it was" >&2
        fi
        if [[ $was_active == 1 ]]; then
            if systemctl start "$UNIT"; then
                echo "migrate-to-burrow.sh: $UNIT$OLD has been started again and serves the phones as before" >&2
            else
                echo "migrate-to-burrow.sh: $UNIT$OLD was stopped for the move and could NOT be started again: systemctl start $UNIT; journalctl -u $UNIT" >&2
            fi
        fi
    elif [[ $rc -ne 0 && $db_done == 1 ]]; then
        # The data is over; the configuration is not (all of it). Starting
        # 0.1 again now would let the phones report into a file that is no
        # longer the one in use.
        echo "migrate-to-burrow.sh: the data HAS been moved into Burrow's database, but converting the configuration did not finish." >&2
        echo "    $UNIT is not running, and is deliberately left stopped (and not started at boot): what the phones reported" >&2
        echo "    to 0.1 now would be left behind." >&2
        echo "    Fix what the message above says and run deploy/install.sh again: it carries on from here." >&2
    elif [[ $rc -ne 0 && $config_started == 1 ]]; then
        echo "migrate-to-burrow.sh: converting Tracker 0.1's configuration did not finish (the data was not touched by this run)." >&2
        echo "    Fix what the message above says and run deploy/install.sh again: it carries on from here." >&2
    fi
    [[ -z "$WORK" ]] || rm -rf "$WORK"
    exit $rc
}
trap cleanup EXIT

# The Tracker 0.2 binary to migrate and import with.
find_binary() {
    local version
    [[ -n "$NEW_BIN" ]] || NEW_BIN=$BIN
    [[ -f "$NEW_BIN" && -x "$NEW_BIN" ]] || die "no Tracker 0.2 binary at $NEW_BIN: pass one (--binary dist/tracker), or run deploy/install.sh, which does"
    version=$("$NEW_BIN" -version 2>/dev/null || true)
    [[ "$version" =~ ^tracker\ ([1-9][0-9]*\.|0\.([2-9]|[1-9][0-9]+)\.) ]] \
        || die "$NEW_BIN is ${version:-not a tracker binary}: moving the data takes Tracker 0.2 or later (--binary PATH)"
}

# copy_db FROM TO: the SQLite file and, when there is one, its write-ahead
# log, under the same name with -wal after it (which is how SQLite finds it).
# The -shm file beside them is only an index of the log; SQLite makes it anew.
copy_db() {
    cp --no-preserve=all "$1" "$2"
    if [[ -f "$1-wal" ]]; then cp --no-preserve=all "$1-wal" "$2-wal"; fi
}

# file_facts FILE: "entities|fixes|server id" of a copy of the SQLite file,
# read by something other than Tracker (python3's sqlite3; the server id is
# empty when the file has none, as 0.0's had not), or nothing when this
# machine has no python3 with its sqlite3 module.
file_facts() {
    command -v python3 >/dev/null && python3 -c 'import sqlite3' 2>/dev/null || return 0
    python3 - "$1" 2>/dev/null <<'PY' || true
import sqlite3, sys, urllib.parse
con = sqlite3.connect("file:" + urllib.parse.quote(sys.argv[1]) + "?mode=ro", uri=True)
def one(q):
    try:
        r = con.execute(q).fetchone()
        return r[0] if r else ""
    except sqlite3.Error:
        return ""
print("%s|%s|%s" % (one("SELECT COUNT(*) FROM entities") or 0, one("SELECT COUNT(*) FROM fixes") or 0,
                    one("SELECT value FROM meta WHERE key = 'server_id'") or ""))
PY
}

SERVER_ID=""   # the server id the file had (and the schema has now), when known
NEW_ID=""      # "none" or "invalid" when the file had no usable server id, and the server got a new one

migrate_database() {
    local ts copy before after n report sid

    [[ $(q -d postgres -c "SELECT 1 FROM pg_database WHERE datname = '$TARGET_DB'") == 1 ]] \
        || die "database $TARGET_DB does not exist: install Burrow first"
    [[ $(q -d "$TARGET_DB" -c "SELECT 1 FROM pg_namespace WHERE nspname = '$SCHEMA'") == 1 ]] \
        || die "schema $SCHEMA does not exist in database $TARGET_DB (deploy/install.sh creates it before calling this)"
    [[ $(q -d postgres -c "SELECT 1 FROM pg_roles WHERE rolname = '$ROLE'") == 1 ]] || die "database role $ROLE does not exist"
    getent passwd "$SVC_USER" >/dev/null || die "system user $SVC_USER does not exist"
    find_binary

    log "moving the Tracker 0.1 database $LEGACY_FILE into schema $SCHEMA of database $TARGET_DB"

    # Scratch space: root's own, and inside it a place the service's user
    # can read and write (the copy it imports from, and the importer's own
    # working files). On disk (/var/tmp), not in /tmp, which on Debian 13 is
    # memory: a tracker's file grows with every position, and two copies of
    # it are here for a while.
    WORK=$(mktemp -d -p /var/tmp tracker-move.XXXXXXXX 2>/dev/null || mktemp -d)
    # mktemp makes it root's alone, and the service's user has to pass
    # through it to reach its own directory: passing through is all anyone
    # else may do (no listing, and root's files in it are root's alone).
    chmod 0711 "$WORK"
    mkdir -m 0700 "$WORK/imp"
    chown "$SVC_USER:$SVC_USER" "$WORK/imp"

    # Where the way back is kept. The directory is the service user's, so
    # nothing in it is trusted: it is not followed if it is a link, and the
    # copy is made elsewhere and only then put there.
    [[ ! -L "$BACKUP_DIR" && ! -L "$(dirname "$BACKUP_DIR")" ]] || die "$BACKUP_DIR (or the directory it is in) is a symbolic link; refusing to write the copy through it"
    [[ -d "$(dirname "$BACKUP_DIR")" ]] || install -d -m 0700 -o "$SVC_USER" -g "$SVC_USER" "$(dirname "$BACKUP_DIR")"
    [[ -d "$BACKUP_DIR" ]] || install -d -m 0700 -o "$SVC_USER" -g "$SVC_USER" "$BACKUP_DIR"
    ts=$(date -u +%Y%m%dT%H%M%SZ)
    copy=$BACKUP_DIR/tracker-pre-burrow-$ts.db
    n=1
    while [[ -e "$copy" || -L "$copy" || -e "$copy-wal" || -L "$copy-wal" ]]; do
        n=$((n + 1)); copy=$BACKUP_DIR/tracker-pre-burrow-$ts-$n.db
    done

    db_started=1
    if systemctl is-active --quiet "$UNIT"; then
        was_active=1
        log "stopping $UNIT$OLD; if the move does not complete it is started again"
        systemctl stop "$UNIT"
    fi

    # --- 1. the way back --------------------------------------------------------
    # One copy is taken, with the service stopped, and everything after works
    # from that copy: the file and its log are read once, together.
    log "copying $LEGACY_FILE to $copy"
    (umask 077; copy_db "$LEGACY_FILE" "$WORK/tracker.db") || die "could not copy $LEGACY_FILE"
    is_sqlite "$WORK/tracker.db" || die "the copy of $LEGACY_FILE is not a SQLite database"
    install -T -m 0600 -o "$SVC_USER" -g "$SVC_USER" "$WORK/tracker.db" "$copy"
    if [[ -f "$WORK/tracker.db-wal" ]]; then
        install -T -m 0600 -o "$SVC_USER" -g "$SVC_USER" "$WORK/tracker.db-wal" "$copy-wal"
    fi
    cmp -s "$WORK/tracker.db" "$copy" || die "$copy is not what was copied"
    # What the file has, read by other means than Tracker's (read-only), for
    # the check after the import.
    before=$(file_facts "$WORK/tracker.db")
    rm -f "$WORK/tracker.db-shm"
    # The service's user imports from the scratch copy, which becomes its own.
    mv "$WORK/tracker.db" "$WORK/imp/tracker.db"
    if [[ -f "$WORK/tracker.db-wal" ]]; then mv "$WORK/tracker.db-wal" "$WORK/imp/tracker.db-wal"; fi
    chown "$SVC_USER:$SVC_USER" "$WORK/imp/tracker.db"*
    chmod 0600 "$WORK/imp/tracker.db"*

    # --- 2. the tables, and the data into them -------------------------------------
    # The binary, where the service's user can run it (the one handed over
    # may be in a directory only root can enter).
    install -T -m 0755 -o root -g root "$NEW_BIN" "$STAGED"
    if [[ $(q -d "$TARGET_DB" -c "SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = '$SCHEMA'") != 0 ]]; then
        # Tables but no entities or fixes (need_database saw to that): what
        # an earlier move left when it was cut short, or a 0.2 that started
        # once on an empty schema. Start from the empty schema again.
        log "schema $SCHEMA has tables but no entities or fixes: emptying it first"
        q -d "$TARGET_DB" -c "DROP SCHEMA $SCHEMA CASCADE" -c "CREATE SCHEMA $SCHEMA AUTHORIZATION $ROLE" >/dev/null
    fi
    moving=1
    log "creating Tracker 0.2's tables in schema $SCHEMA (tracker migrate, as user $SVC_USER)"
    (cd / && runuser -u "$SVC_USER" -- "$STAGED" migrate -db "$DB_URL" -schema "$SCHEMA" -backup-dir off) \
        || die "creating the tables failed"
    [[ $(q -d "$TARGET_DB" -c "SELECT pg_get_userbyid(c.relowner) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = '$SCHEMA' AND c.relname = 'entities'") == "$ROLE" ]] \
        || die "the tables were not created in schema $SCHEMA as role $ROLE"

    log "importing the data (tracker import-sqlite, as user $SVC_USER)"
    report=$WORK/import.out
    # -backup-dir off: the copy above is the one kept, taken by root with
    # the service stopped.
    if ! (cd / && runuser -u "$SVC_USER" -- env TMPDIR="$WORK/imp" \
            "$STAGED" import-sqlite -from "$WORK/imp/tracker.db" -db "$DB_URL" -schema "$SCHEMA" -backup-dir off) >"$report" 2>&1; then
        sed -e "s|$WORK/imp/tracker.db|$LEGACY_FILE|g" -e 's/^/    /' "$report" >&2
        die "the import failed"
    fi
    # What it says of files is of the scratch copy: say it of the real one.
    sed -e "s|$WORK/imp/tracker.db|$LEGACY_FILE|g" -e 's/^/    /' "$report"

    # --- 3. everything arrived ---------------------------------------------------
    # What the tables hold against what the file has, read by other means.
    # The importer succeeds only when everything is in, so anything less is
    # a failure here too: the phones would find history missing.
    after=$(q -d "$TARGET_DB" -c "SELECT (SELECT count(*) FROM $SCHEMA.entities) || '|' || (SELECT count(*) FROM $SCHEMA.fixes)")
    if [[ -z "$before" ]]; then
        log "the tables hold $(cut -d'|' -f1 <<<"$after") entities and $(cut -d'|' -f2 <<<"$after") fixes; python3 (with its sqlite3 module) is not here to count the file's rows independently"
    else
        [[ "$(cut -d'|' -f1-2 <<<"$before")" == "$after" ]] \
            || die "the file has $(cut -d'|' -f1 <<<"$before") entities and $(cut -d'|' -f2 <<<"$before") fixes, and $(cut -d'|' -f1 <<<"$after") and $(cut -d'|' -f2 <<<"$after") arrived"
        sid=$(cut -d'|' -f3 <<<"$before")
        h='[0-9a-fA-F]'
        if [[ "$sid" =~ ^$h{8}-$h{4}-$h{4}-$h{4}-$h{12}$ ]]; then
            # The phones are pinned to this id: it must be in the schema's
            # settings, whatever they are called there.
            n=$(q -d "$TARGET_DB" -c "SELECT count(*) FROM $SCHEMA.settings s WHERE strpos(lower(s::text), lower('$sid')) > 0") \
                || die "could not read $SCHEMA.settings to look for the server id"
            [[ "$n" =~ ^[1-9][0-9]*$ ]] \
                || die "the server id $sid (the one the phones are pinned to) did not arrive in $SCHEMA.settings"
            SERVER_ID=$sid
            log "everything arrived: $(cut -d'|' -f1 <<<"$after") entities, $(cut -d'|' -f2 <<<"$after") fixes, and the server id $sid, as the file has them"
        elif [[ -z "$sid" ]]; then
            # Tracker 0.0 had no server id, and its phones were not pinned
            # to one: the import keeps the one the new schema was given.
            NEW_ID=none
            log "everything arrived: $(cut -d'|' -f1 <<<"$after") entities and $(cut -d'|' -f2 <<<"$after") fixes, as the file has them (it had no server id, as Tracker 0.0's had not: the server has a new one)"
        else
            # Not an id the phones can have been pinned to; the import kept
            # the one the new schema was given, and warned.
            NEW_ID=invalid
            log "everything arrived: $(cut -d'|' -f1 <<<"$after") entities and $(cut -d'|' -f2 <<<"$after") fixes, as the file has them"
            warn "the file's server id ('$sid') is not a UUID: the server has a new one, and a phone that remembers the old value has to be set up again"
        fi
    fi

    moving=0
    db_done=1
    # 0.1's unit, still installed until deploy/install.sh replaces it, would
    # start 0.1 again at the next boot, and the phones would report into the
    # file that is no longer the one in use. It is started by nobody now.
    if [[ -n "$OLD" ]]; then systemctl disable "$UNIT" >/dev/null 2>&1 || true; fi
    # The note beside the file: what keeps it from being moved a second time
    # (when it had no entities at all, nothing else would), and tells whoever
    # finds the file what it is.
    if ! { [[ ! -L "$MARKER" ]] && cat >"$MARKER" <<EOF
The data of this Tracker 0.1 database was moved into PostgreSQL (database
"$TARGET_DB", schema "$SCHEMA") on $(date -u +%Y-%m-%dT%H:%M:%SZ) by Tracker's
deploy/migrate-to-burrow.sh. Tracker 0.2 does not open this file. It is kept as
the way back to 0.1 (README, "Upgrading from 0.1"); a copy of it as it was
then is $copy.
It still holds every position reported up to then, including any deleted in
the web UI since: once the move is known to be good, delete it, this note
and that copy.
EOF
    }; then
        warn "could not write $MARKER (nothing depends on it now that the data is in Burrow's database)"
    fi
    log "the data is moved. $LEGACY_FILE is untouched and no longer used."
}

# ---------------------------------------------------------------- the configuration

PHONES_ADDR=""   # the phones' address 0.2 will listen on, as the configuration has it now

migrate_env() {
    local keep addr
    keep=$ENV_OLD
    [[ ! -e "$keep" ]] || keep=$ENV_OLD.$(date -u +%Y%m%dT%H%M%SZ)
    log "converting $ENV_DST (the old one is kept as $keep)"
    # The phones' address 0.1 listened on: its environment file's, else its
    # unit's (should someone have edited that), else 0.1's default.
    addr=$(env_get "$ENV_DST" TRACKER_ADDR)
    [[ -n "$addr" ]] || addr=$(unit_get TRACKER_ADDR)
    [[ -n "$addr" ]] || addr=$OLD_ADDR
    [[ "$addr" != *[[:space:]]* ]] || die "TRACKER_ADDR in $ENV_DST is '$addr'; it cannot be carried over as it is: put it right first"
    # The new file is made whole beside the old one, the old one copied
    # aside, and only then replaced: stopped anywhere before that last step,
    # the old file is still what is there, and a second run starts over.
    install -m 0640 -o root -g "$SVC_USER" "$DEPLOY_DIR/tracker.env.example" "$ENV_DST.new"
    if [[ "$addr" != "$OLD_ADDR" && "$addr" != "$NEW_ADDR" ]]; then
        # The phones know the port; it must not move.
        printf '\n# Carried over from Tracker 0.1 (%s) by deploy/migrate-to-burrow.sh.\nTRACKER_ADDR=%s\n' "$keep" "$addr" >>"$ENV_DST.new"
        log "carried over: TRACKER_ADDR=$addr (the phones' address)"
        PHONES_ADDR=$addr
    else
        PHONES_ADDR=$NEW_ADDR
    fi
    install -m 0600 -o root -g root "$ENV_DST" "$keep"
    install -m 0644 "$DEPLOY_DIR/tracker.env.example" "$ENV_DST.example"
    mv -f "$ENV_DST.new" "$ENV_DST"
}

# ---------------------------------------------------------------- do it

did=0

pg_reachable || die "cannot connect to PostgreSQL as the postgres user"
if need_database; then migrate_database; did=1; fi
if need_env; then config_started=1; migrate_env; did=1; fi

if [[ $did == 0 ]]; then
    echo "Nothing to migrate: this is not a Tracker 0.1 installation (any more)."
    exit 0
fi

if [[ -z "$PHONES_ADDR" ]]; then
    PHONES_ADDR=$(env_get "$ENV_DST" TRACKER_ADDR)
    PHONES_ADDR=${PHONES_ADDR:-$NEW_ADDR}
fi

echo
echo "Tracker's move behind Burrow is prepared; deploy/install.sh now installs and starts 0.2. Afterwards:"
if [[ -z "$NEW_ID" ]]; then
    echo "  - Nothing changes for the phones, and nothing needs doing on them: they report to the same"
    echo "    port ($PHONES_ADDR), with the same API, and the server keeps its id${SERVER_ID:+ ($SERVER_ID)},"
    echo "    which they are pinned to."
elif [[ $NEW_ID == none ]]; then
    echo "  - Nothing changes for the phones, and nothing needs doing on them: they report to the same"
    echo "    port ($PHONES_ADDR), with the same API. The server now has an id, which Tracker 0.0 had not."
else
    echo "  - The phones report to the same port ($PHONES_ADDR), with the same API. But the file's server"
    echo "    id was not a valid one, so the server has a new id: a phone that remembers the old value"
    echo "    has to be set up again (see the warning above)."
fi
echo "  - New: the web UI (the map, the history, deleting it) is at https://<the portal's name>/tracker/"
echo "    and on the portal's launcher. Everyone logs in at the portal, with Burrow's users."
if is_sqlite "$LEGACY_FILE" && [[ -e "$MARKER" ]]; then
    olds=("$LEGACY_FILE")
    # (0.1 kept a copy of the file beside it, .bak-..., before each of its
    # own schema upgrades: those hold positions too.)
    for f in "$LEGACY_FILE-wal" "$LEGACY_FILE-shm" "$LEGACY_FILE".bak-*; do
        if [[ -e "$f" ]]; then olds+=("$f"); fi
    done
    echo "  - $LEGACY_FILE, Tracker 0.1's SQLite file, is left where it was, untouched: it is the way"
    echo "    back (README, \"Upgrading from 0.1\"). But it still holds every position reported until now,"
    echo "    INCLUDING ANY THAT ARE DELETED IN THE WEB UI from now on: deleting there does not reach the"
    echo "    file, nor its copy in $BACKUP_DIR. Once the move is known to be good (the phones' new"
    echo "    positions arrive, the history is all there), delete them:"
    echo "        sudo rm -f ${olds[*]} $MARKER"
    # In quotes, for root's shell: only root can list the directory.
    echo "        sudo sh -c 'rm -f $BACKUP_DIR/tracker-pre-burrow-*'"
fi
