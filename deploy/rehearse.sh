#!/usr/bin/env bash
# Rehearsal of Tracker's move behind Burrow: everything deploy/ does to a
# machine that runs Tracker 0.1.0, done as root in a throwaway namespace
# (burrow's deploy/rehearse/rehearse.sh: scratch /etc, /usr/local, /var/lib
# and /run, a PostgreSQL of its own, stand-ins for systemd and apt), with a
# check after each step. Nothing of this machine is touched.
#
# Usage:
#   deploy/rehearse.sh        (or: make rehearse)
#
# Needs the burrow checkout beside this one (../burrow, or BURROW_REPO), the
# tag v0.1.0 in this repository, and what burrow's harness needs
# (unprivileged user namespaces with a subuid range, PostgreSQL's binaries).
# The binaries (Tracker 0.1.0 from `git archive v0.1.0`, this working tree,
# the portal) are built once, outside, into a scratch directory, from the
# modules in this machine's Go module cache, and handed to the installers:
# nothing is built into either checkout's dist/, and this checkout is not
# changed. REHEARSE_BUILD_DIR keeps that directory (and reuses the 0.1.0 and
# the portal already built in it); REHEARSE_HARNESS is another copy of
# burrow's deploy/rehearse/rehearse.sh; REHEARSE_VERBOSE=1 shows what every
# run of deploy/install.sh printed.
#
# What it does, in the namespace:
#    1. Tracker 0.1.0 with its own installer (a SQLite file, the phones' API
#       on a port set in its tracker.env, as an admin would), filled through
#       its API: entities (one with an icon and a colour, one with no fixes,
#       one with a name that needs care), fixes with every field, with
#       metadata, with fractions of seconds and decimals to round. Its
#       server_id is noted;
#    2. deploy/install.sh without Burrow: it refuses, having touched
#       nothing, 0.1.0 still serving; nor with half a Burrow (its library);
#    3. Burrow with its installer, its first user;
#    4. deploy/install.sh with a file that cannot be imported (a fix whose
#       latitude is not a number): it fails, 0.1.0 serves again, the schema
#       is empty, nothing changed;
#    5. the fix put right, deploy/install.sh again: the move. Then every
#       answer of the phones' API compared before and after (entities, each
#       entity's fixes with their ids, the server_id; time stamps to the
#       second, decimals as rounded), the phones' port the same, the web UI
#       through the portal and not without a login, a delete through the
#       portal, the SQLite file byte for byte as before (and still holding
#       what was deleted), tracker.env converted with the port carried over,
#       the 0.1.0 binary kept but not as the fallback;
#    6. deploy/install.sh a second time: nothing moves, nothing is lost;
#       then a phone signed in as the Burrow app does it (a device token and
#       a token for Tracker from the portal): it reports through the portal
#       as its user, and goes on doing so with the phones' own port closed
#       (TRACKER_ADDR=off);
#    7. a file never moved, and a schema with data: the installer will not
#       choose;
#    8. the way back to 0.1.0 (uninstall.sh, the old tracker.env, the 0.1.0
#       installer) and forward again, first with a 0.2 that does not start:
#       0.1.0 is not what it falls back on;
#    9. deploy/uninstall.sh --purge: not confirmed, then done (the 0.1 file
#       kept); a new installation beside that file (not imported); and one
#       on a machine with no 0.1 at all; purged again. Last, a Tracker 0.0.1
#       machine (its file has no server id) moved in the same way.
#
# Each check prints "ok" or "FAIL"; the exit status is the number of
# failures (at most 250). Ports, all on 127.0.0.1: 28447 the portal, 28182
# Tracker's phones' API (REHEARSE_PORTAL_PORT, REHEARSE_TRACKER_PORT change
# them).
set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO=$(cd "$HERE/.." && pwd)
BURROW_REPO=$(cd "${BURROW_REPO:-$REPO/../burrow}" 2>/dev/null && pwd) \
    || { echo "rehearse.sh: no burrow checkout beside this one (set BURROW_REPO)" >&2; exit 2; }
OLD_TAG=v0.1.0
OLDEST_TAG=v0.0.1            # a machine that never had 0.1 (step 9d)

if [[ -z "${REHEARSAL:-}" ]]; then
    # ------------------------------------------------------------ outside
    HARNESS=${REHEARSE_HARNESS:-$BURROW_REPO/deploy/rehearse/rehearse.sh}
    [[ -x "$HARNESS" ]] || { echo "rehearse.sh: no rehearsal harness at $HARNESS (burrow's deploy/rehearse/rehearse.sh)" >&2; exit 2; }
    go=$(command -v go || echo /usr/local/go/bin/go)
    if [[ -n "${REHEARSE_BUILD_DIR:-}" ]]; then
        out=$REHEARSE_BUILD_DIR; mkdir -p "$out"
    else
        out=$(mktemp -d); trap 'rm -rf "${out:?}"' EXIT
    fi
    chmod 0755 "$out"
    # The modules come from this machine's cache; the private one is never
    # looked for on the network.
    export GOWORK=off GOFLAGS=-mod=readonly CGO_ENABLED=0 GOPRIVATE='github.com/lopezec007/*'
    echo "### building into $out: Tracker ${OLD_TAG#v} and ${OLDEST_TAG#v}, this working tree, the portal"
    for tag in "$OLD_TAG" "$OLDEST_TAG"; do
        [[ ! -x "$out/tracker-$tag" ]] || continue
        rm -rf "${out:?}/${tag:?}" && mkdir -p "$out/$tag"
        git -C "$REPO" archive "$tag" | tar -x -C "$out/$tag" || exit 1
        (cd "$out/$tag" && "$go" build -ldflags "-X main.build=$tag" -o "$out/tracker-$tag" .) || exit 1
    done
    (cd "$REPO" && "$go" build -ldflags "-X main.build=rehearsal" -o "$out/tracker" .) || exit 1
    [[ -x "$out/burrow" ]] || (cd "$BURROW_REPO" && "$go" build -ldflags "-X main.build=rehearsal" -o "$out/burrow" .) || exit 1
    # Nothing of a Tracker installed on this machine comes into the namespace.
    REHEARSE_FORGET="tracker ${REHEARSE_FORGET:-}" "$HARNESS" "${BASH_SOURCE[0]}" "$out"; rc=$?
    echo "======================================================== $([[ $rc == 0 ]] && echo "all checks passed" || echo "FAILED ($rc)")"
    exit $((rc > 250 ? 250 : rc))
fi

# ---------------------------------------------------------------- inside
OUT=${1:?rehearse.sh: the directory with the binaries}
OV=${OLD_TAG#v}
OLD=$OUT/$OLD_TAG            # the old release's tree
OLD_BIN=$OUT/tracker-$OLD_TAG
NEW_BIN=$OUT/tracker
BURROW_BIN=$OUT/burrow
# This tree's version, as its binary says it ("tracker 0.2.0 (...)"), and the same for a pattern.
NV=$("$NEW_BIN" -version | awk '{print $2}')
NVRE=${NV//./\\.}
PORT=${REHEARSE_PORTAL_PORT:-28447}
TPORT=${REHEARSE_TRACKER_PORT:-28182}
P=https://127.0.0.1:$PORT
T=http://127.0.0.1:$TPORT
JAR=$(mktemp)
LOG=$(mktemp)
SAVE=$(mktemp -d)            # what the two releases answered
# (/tmp is this machine's: the namespace does not replace it.)
trap 'rm -rf "$JAR" "$LOG" "$SAVE"' EXIT
PASSWORD='rehearsal-password'
ENVF=/etc/tracker/tracker.env
SOCK=/run/tracker/tracker.sock
DBF=/var/lib/tracker/tracker.db
BAK=$DBF.bak-20261028-120000-v1   # a copy 0.1.0 would have kept, upgrading a 0.0 file
MARKER=$DBF.moved-to-burrow
BACKUPS=/var/lib/tracker/backups
FAILS=0
CHECKS=0

step() { echo; echo "################ $*"; }
pass() { CHECKS=$((CHECKS + 1)); echo "ok    $1"; }
fail() { CHECKS=$((CHECKS + 1)); FAILS=$((FAILS + 1)); echo "FAIL  $1"; }
# ck LABEL CMD...: the command must succeed.
ck() {
    local label=$1 out; shift
    if out=$("$@" 2>&1); then pass "$label"; else fail "$label${out:+: $(tail -n 3 <<<"$out")}"; fi
}
# is LABEL GOT WANT
is() { if [[ "$2" == "$3" ]]; then pass "$1"; else fail "$1: got '$(head -c 400 <<<"$2")', wanted '$(head -c 400 <<<"$3")'"; fi; }
# has LABEL TEXT PATTERN (grep -E)
has() { if grep -Eq -- "$3" <<<"$2"; then pass "$1"; else fail "$1: no '$3' in: $(tail -n 3 <<<"$2")"; fi; }
# hasnt LABEL TEXT PATTERN
hasnt() { if grep -Eq -- "$3" <<<"$2"; then fail "$1: '$3' in: $(grep -E -- "$3" <<<"$2" | head -n 3)"; else pass "$1"; fi; }
pg() { runuser -u postgres -- psql -XtA "$@"; }
J() { python3 -c 'import sys, json; d = json.load(sys.stdin); print(eval(sys.argv[1]))' "$1" 2>/dev/null; }
api() { # api METHOD PATH [JSON]: as the logged-in browser (the portal's first user)
    local method=$1 path=$2 body=${3:-}
    curl -sk -b "$JAR" -c "$JAR" -X "$method" "$P$path" -H "Origin: $P" \
        ${body:+-H 'Content-Type: application/json' -d "$body"}
}
# phone METHOD PATH [JSON]: as a phone, on the tracker's own port
phone() { curl -s -X "$1" "$T$2" ${3:+-H 'Content-Type: application/json' -d "$3"}; }
code() { curl -sk -o /dev/null -w '%{http_code}' "$@"; }
mode() { stat -c '%U:%G %a' "$1" 2>/dev/null; }
sha() { sha256sum | cut -d' ' -f1; }
wait_for() { local _; for _ in $(seq 60); do curl -sk -m 2 "$1" >/dev/null && return 0; sleep 0.25; done; return 1; }
# The phones' port answers nothing: the connection is refused (curl's exit status 7).
closed() { curl -s -m 2 -o /dev/null "$T/api/version"; [[ $? == 7 ]]; }
ids() { J "[e['id'] for e in d]"; }
# Rows in Tracker's tables of database burrow: "entities|fixes", or "none".
rows() {
    [[ $(pg -d burrow -c "SELECT to_regclass('tracker.entities') IS NOT NULL") == t ]] || { echo none; return; }
    pg -d burrow -c "SELECT (SELECT count(*) FROM tracker.entities) || '|' || (SELECT count(*) FROM tracker.fixes)"
}
tables() { pg -d burrow -c "SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'tracker'"; }
# The same of the SQLite file, read with python3 (and its write-ahead log with it).
file_rows() {
    python3 - "$DBF" <<'PY'
import sqlite3, sys, urllib.parse
con = sqlite3.connect("file:" + urllib.parse.quote(sys.argv[1]) + "?mode=ro", uri=True)
print("|".join(str(con.execute("SELECT COUNT(*) FROM " + t).fetchone()[0]) for t in ("entities", "fixes")))
PY
}
# sqlite SQL...: change the SQLite file (with 0.1.0 stopped), as the
# service's user, so that what SQLite makes beside the file stays its.
sqlite() {
    (cd / && runuser -u tracker -- python3 - "$DBF" "$@") <<'PY'
import sqlite3, sys
con = sqlite3.connect(sys.argv[1])
for q in sys.argv[2:]:
    for r in con.execute(q):
        print("|".join(str(v) for v in r))
con.commit(); con.close()
PY
}
# Everything of the SQLite file as it is on disk: the file and its log.
file_sum() { cat "$DBF" "$DBF-wal" 2>/dev/null | sha; }
# Tracker is on the launcher and answers (the portal looks again by itself).
on_launcher() {
    local up="" _
    for _ in $(seq 40); do up=$(api GET /api/session | J "[(a['title'], a['href'], a['up']) for a in d['apps'] if a['name'] == 'tracker']"); [[ $up == "[('Tracker', '/tracker/', True)]" ]] && break; sleep 0.3; done
    echo "$up"
}
show_log() { echo "---- $1"; tail -n "${2:-40}" "$LOG"; echo "----"; }
# REHEARSE_VERBOSE=1 shows what each run of Tracker's installer printed.
said() { [[ -z "${REHEARSE_VERBOSE:-}" ]] || show_log "$1" 400; }
login() { api POST /api/auth/login "{\"user_id\":$ADMIN_ID,\"password\":\"$PASSWORD\"}" >/dev/null; }
install_new() { (cd "$REPO" && deploy/install.sh "${1:-$NEW_BIN}") >"$LOG" 2>&1; }
# fresh_env: tracker.env as an admin writes it before a first install: the
# example, and the phones' port (8081 on every address is not the
# rehearsal's to take).
fresh_env() {
    install -D -m 0640 "$REPO/deploy/tracker.env.example" "$ENVF"
    printf 'TRACKER_ADDR=127.0.0.1:%s\n' "$TPORT" >>"$ENVF"
}

# same.py OLD NEW: the two JSON answers of the phones' API say the same.
# 0.2 keeps time stamps to the second (truncated or rounded) and rounds
# latitude and longitude to 7 places, the metre, speed and heading values to
# 2; metadata is compared exactly. What 0.2 has and 0.1 had not is whose an
# entity is (owner_id), which a move leaves null: nobody's. Prints the number
# of values compared; a difference is printed and makes it fail.
cat >"$SAVE/same.py" <<'PY'
import json, re, sys
from datetime import datetime, timedelta
STAMP = re.compile(r'^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(\.\d+)?(Z|[+-]\d\d:\d\d)$')
PLACES = {'lat': 7, 'lon': 7, 'accuracy_m': 2, 'altitude_m': 2, 'speed_mps': 2, 'heading_deg': 2}
NEW = {'owner_id': None}   # what only 0.2 has, and what it is for data that came from 0.1
def stamp(s):
    m = STAMP.match(s)
    if not m:
        return None
    t = datetime.strptime(m.group(1), '%Y-%m-%dT%H:%M:%S')
    z = m.group(3)
    if z != 'Z':
        t -= (1 if z[0] == '+' else -1) * timedelta(hours=int(z[1:3]), minutes=int(z[4:6]))
    return t, m.group(2) or ''
n, diffs = 0, []
def num(x):
    return isinstance(x, (int, float)) and not isinstance(x, bool)
def same(a, b, path, key=None, raw=False):
    global n
    if isinstance(a, dict) and isinstance(b, dict):
        for k in sorted(set(a) | set(b)):
            if k not in a and k in NEW and not raw:
                if b[k] != NEW[k]:
                    diffs.append('%s.%s: 0.2 %r, and a move leaves it %r' % (path, k, b[k], NEW[k]))
            elif k not in a or k not in b:
                diffs.append('%s.%s: only in %s' % (path, k, '0.1' if k in a else '0.2'))
            else:
                same(a[k], b[k], path + '.' + k, k, raw or k == 'metadata')
        return
    if isinstance(a, list) and isinstance(b, list):
        if len(a) != len(b):
            diffs.append('%s: %d entries in 0.1, %d in 0.2' % (path, len(a), len(b)))
        for i, (x, y) in enumerate(zip(a, b)):
            same(x, y, '%s[%d]' % (path, i), key, raw)
        return
    n += 1
    ok = a == b and type(a) is type(b) if (isinstance(a, bool) or isinstance(b, bool)) else a == b
    if not raw and isinstance(a, str) and isinstance(b, str) and stamp(a) and stamp(b):
        (ta, fa), (tb, fb) = stamp(a), stamp(b)
        # Truncated, or rounded (up only from half a second).
        ok = fb == '' and b.endswith('Z') and (tb == ta or (fa != '' and float(fa) >= 0.5 and tb == ta + timedelta(seconds=1)))
    elif not raw and key in PLACES and num(a) and num(b):
        k = PLACES[key]
        ok = abs(a - b) <= 0.5 * 10 ** -k + 1e-9 and abs(b - round(b, k)) < 1e-9
    if not ok:
        diffs.append('%s: 0.1 %r, 0.2 %r' % (path, a, b))
try:
    a, b = json.load(open(sys.argv[1])), json.load(open(sys.argv[2]))
except Exception as e:
    print('cannot read %s or %s: %s' % (sys.argv[1], sys.argv[2], e)); sys.exit(1)
same(a, b, '')
for d in diffs[:8]:
    print(d)
print(n)
sys.exit(1 if diffs else 0)
PY
VALUES=0
# eq LABEL OLDFILE NEWFILE
eq() {
    local label=$1 a=$2 b=$3 out
    if out=$(python3 "$SAVE/same.py" "$a" "$b" 2>&1); then
        VALUES=$((VALUES + $(tail -n 1 <<<"$out"))); pass "$label ($(tail -n 1 <<<"$out") values)"
    else
        fail "$label: $(head -n 8 <<<"$out" | tr '\n' ';')"
    fi
}

# save_phones DIR: every answer of the phones' API about everything it has.
save_phones() {
    local d=$1 id
    mkdir -p "$d"
    phone GET /api/version >"$d/version.json"
    phone GET /api/entities >"$d/entities.json"
    for id in $(J "' '.join(e['id'] for e in d)" <"$d/entities.json"); do
        phone GET "/api/entities/$id" >"$d/entity-$id.json"
        phone GET "/api/entities/$id/fixes?limit=10000" >"$d/fixes-$id.json"
        phone GET "/api/entities/$id/fixes?limit=2" >"$d/first2-$id.json"
    done
    phone GET /api/entities/no-such-entity >"$d/missing.json"
    code -X DELETE "$T/api/entities/x" >"$d/delete.code"
}
# same_phones OLDDIR NEWDIR: everything 0.1 answered, 0.2 answers.
same_phones() {
    local a=$1 b=$2 f id
    is "GET /api/version: the same server_id" "$(J "(d['app'], d['server_id'])" <"$b/version.json")" "$(J "(d['app'], d['server_id'])" <"$a/version.json")"
    eq "GET /api/entities: every entity, every field, its latest fix, the order" "$a/entities.json" "$b/entities.json"
    is "the same entities, one by one" "$(cd "$b" && ls entity-*.json)" "$(cd "$a" && ls entity-*.json)"
    for f in "$a"/entity-*.json; do
        id=${f##*/entity-}; id=${id%.json}
        eq "GET /api/entities/$id" "$f" "$b/entity-$id.json"
        eq "GET /api/entities/$id/fixes: every fix, with its id, in order" "$a/fixes-$id.json" "$b/fixes-$id.json"
        eq "GET /api/entities/$id/fixes?limit=2" "$a/first2-$id.json" "$b/first2-$id.json"
    done
    eq "an entity that is not there" "$a/missing.json" "$b/missing.json"
    is "the phones' port deletes nothing" "$(cat "$b/delete.code")" "$(cat "$a/delete.code")"
}

# ------------------------------------------------------------------ 1. Tracker 0.1.0
step "1. Tracker $OV, with its own installer, filled through its API"
# As an admin would have it: 0.1.0's example, with a port of the rehearsal's
# own (0644 root:root, as the 0.1.0 installer makes the file).
install -D -m 0644 "$OLD/deploy/tracker.env.example" "$ENVF"
printf 'TRACKER_ADDR=127.0.0.1:%s\n' "$TPORT" >>"$ENVF"
(cd "$OLD" && deploy/install.sh "$OLD_BIN") >"$LOG" 2>&1; rc=$?
is "the $OV installer exits 0" "$rc" 0
if [[ $rc != 0 ]]; then show_log "the $OV installer" 60; journalctl -u tracker -n 20; exit 1; fi
ck "Tracker $OV answers on its port" wait_for "$T/api/version"
is "what it says it is" "$(phone GET /api/version | J "(d['app'], d['version'])")" "('tracker', '$OV')"
is "its user's home is /var/lib/tracker" "$(getent passwd tracker | cut -d: -f6)" /var/lib/tracker
SID=$(phone GET /api/version | J "d['server_id']")
has "it has a server_id (the phones are pinned to it)" "$SID" '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'

is "an entity with an icon and a colour" "$(phone PUT /api/entities/phone-a '{"name":"Robin'"'"'s phone","source":"phone","icon":"directions_walk","color":"#C8324B"}' | J "(d['id'], d['icon'], d['color'])")" "('phone-a', 'directions_walk', '#c8324b')"
is "one with neither" "$(phone PUT /api/entities/phone-b '{"name":"Sam"}' | J "d['source']")" phone
is "one with a name that needs care" "$(phone PUT /api/entities/boat.1 '{"name":"Zoë — «Ångström» 日本 🙂","source":"ais","color":"#228833"}' | J "d['id']")" boat.1
is "one that never reports" "$(phone PUT /api/entities/idle_2 '{"name":"No fixes yet","source":"phone"}' | J "d['id']")" idle_2
is "fixes, with every field and metadata; decimals beyond 7 and 2 places; fractions of seconds" "$(phone POST /api/entities/phone-a/fixes '[
  {"lat":52.370216789123,"lon":4.895167912345,"device_time":"2026-11-30T08:00:00.123456Z","accuracy_m":12.3456,"altitude_m":-3.14159,"speed_mps":1.23456,"heading_deg":359.987,"battery_pct":87,
   "metadata":{"provider":"gps","satellites":9,"extras":{"mock":false,"note":"Zürich «x» 🙂"},"list":[1,2.5,null],"precise":1.234567891234}},
  {"lat":52.3703,"lon":4.8952,"device_time":"2026-11-30T09:00:00+01:00"},
  {"lat":-33.8688197,"lon":151.2092955,"metadata":null}]' | J "d['accepted']")" 3
is "another entity's" "$(phone POST /api/entities/phone-b/fixes '[{"lat":51.92,"lon":4.48,"device_time":"2026-12-01T09:30:00Z","accuracy_m":12,"metadata":{"activity":"walking","confidence":0.83}},{"lat":51.9201,"lon":4.4801,"battery_pct":100}]' | J "d['accepted']")" 2
is "and a boat's" "$(phone POST /api/entities/boat.1/fixes '[{"lat":59.3293,"lon":18.0686,"speed_mps":5.144,"heading_deg":90,"metadata":{"mmsi":"244123456","name":"Ångström"}},{"lat":59.33,"lon":18.07,"speed_mps":0,"heading_deg":0},{"lat":59.331,"lon":18.071,"altitude_m":0.004}]' | J "d['accepted']")" 3
# A copy 0.1.0 would have kept beside the file when it upgraded a 0.0 one.
install -m 0600 -o tracker -g tracker "$DBF" "$BAK"
is "rows in the SQLite file (entities|fixes)" "$(file_rows)" "4|8"
env_before=$(sha <"$ENVF")

# ------------------------------------------------------------------ 2. no Burrow
step "2. deploy/install.sh of this working tree ($NV) without Burrow: it refuses"
bin_before=$(sha </usr/local/bin/tracker)
install_new; rc=$?
said "deploy/install.sh (no Burrow)"
out=$(cat "$LOG")
is "install.sh refuses" "$rc" 1
has "it says Burrow is missing, and what to do" "$out" 'Burrow is not installed on this machine.*install-lib\.sh is missing'
has "and that the running 0.1 was not touched" "$out" 'has not been touched: the phones go on reporting to it'
is "the binary is $OV's still" "$(sha </usr/local/bin/tracker)" "$bin_before"
ck "tracker.service is running" systemctl is-active tracker
is "and answers the phones" "$(phone GET /api/version | J "d['version']")" "$OV"
is "tracker.env is untouched" "$(sha <"$ENVF")" "$env_before"
ck "nothing of the new release's was made" bash -c '! ls -d /etc/burrow /usr/local/bin/tracker.* /var/lib/tracker/backups /var/lib/tracker/*.moved-to-burrow 2>/dev/null | grep -q .'
echo "  -- a Burrow that is half-installed (its library, nothing else)"
install -D -m 0644 "$BURROW_REPO/deploy/install-lib.sh" /usr/local/lib/burrow/install-lib.sh
install_new; rc=$?
is "install.sh refuses" "$rc" 1
has "and says what is missing" "$(cat "$LOG")" 'not \(completely\) installed: missing .*burrow\.service'
is "the binary was not touched" "$(sha </usr/local/bin/tracker)" "$bin_before"
ck "tracker.service is still running" systemctl is-active tracker
rm -rf /usr/local/lib/burrow

# ------------------------------------------------------------------ 3. Burrow
step "3. Burrow, with its installer, and its first user"
install -D -m 0640 "$BURROW_REPO/deploy/burrow.env.example" /etc/burrow/burrow.env
printf 'BURROW_ADDR=127.0.0.1:%s\nBURROW_HTTP_ADDR=off\n' "$PORT" >>/etc/burrow/burrow.env
(cd "$BURROW_REPO" && deploy/install.sh "$BURROW_BIN") >"$LOG" 2>&1; rc=$?
is "Burrow's installer exits 0" "$rc" 0
if [[ $rc != 0 ]]; then show_log "Burrow's installer" 60; journalctl -u burrow -n 30; exit 1; fi
ck "the portal answers on its port" wait_for "$P/api/version"
is "first-user makes an admin" "$(api POST /api/auth/first-user "{\"name\":\"Robin\",\"password\":\"$PASSWORD\"}" | J "d['user']['is_admin']")" True
ADMIN_ID=$(api GET /api/session | J "d['user']['id']")
is "the launcher is empty" "$(api GET /api/session | J "len(d['apps'])")" 0
is "Tracker $OV is still serving the phones" "$(phone GET /api/entities | ids)" "['idle_2', 'phone-a', 'phone-b', 'boat.1']"

# ------------------------------------------------------------------ 4. a move that fails
step "4. deploy/install.sh, with a fix that cannot be imported: the move fails and is undone"
# Not one the phones' API would take: written into the file with 0.1.0
# stopped. (Fix 1 is not the latest of its entity, so 0.1.0's list of
# entities still answers.)
systemctl stop tracker
LAT1=$(sqlite "SELECT lat FROM fixes WHERE id = 1")
sqlite "UPDATE fixes SET lat = 'not a number' WHERE id = 1"
systemctl start tracker
ck "Tracker $OV serves again, with the broken fix" wait_for "$T/api/version"
saved_ids=$(phone GET /api/entities | ids)
install_new; rc=$?
said "deploy/install.sh (run 1)"
out=$(cat "$LOG")
is "install.sh fails" "$rc" 1
has "it found the old installation" "$out" 'this machine has a Tracker 0\.1 installation: moving it behind Burrow'
has "the import failed, and it says so" "$out" 'migrate-to-burrow\.sh: the import failed'
has "the script says it undid the move" "$out" "nothing has been moved: $DBF is as it was"
has "and that 0.1 serves again" "$out" 'tracker\.service \(0\.1\) has been started again and serves the phones as before'
hasnt "the installer does not claim the move was made" "$out" 'HAS been moved'
ck "tracker.service is running" systemctl is-active tracker
ck "and still starts at boot" systemctl is-enabled tracker
ck "it answers on its port" wait_for "$T/api/version"
is "as $OV" "$(phone GET /api/version | J "d['version']")" "$OV"
is "with everything it had" "$(phone GET /api/entities | ids)" "$saved_ids"
is "the schema is empty again (no tables)" "$(tables)" 0
is "and still role tracker's" "$(pg -d burrow -c "SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = 'tracker'")" tracker
ck "no note beside the SQLite file" test ! -e "$MARKER"
is "tracker.env is as it was" "$(sha <"$ENVF")" "$env_before"
has "the unit is still 0.1's" "$(cat /etc/systemd/system/tracker.service)" '^Environment=TRACKER_DB='
has "the binary is still $OV" "$(/usr/local/bin/tracker -version)" "^tracker $OV "
ck "no other binary is left" bash -c '! ls /usr/local/bin/tracker.* 2>/dev/null | grep -q .'
ck "Tracker is not registered with the portal" test ! -e /etc/burrow/apps.d/tracker.conf
is "the copy taken before the attempt is kept" "$(ls $BACKUPS/tracker-pre-burrow-*.db 2>/dev/null | wc -l)" 1
is "no scratch directory is left" "$(ls -d /var/tmp/tracker-move.* 2>/dev/null | wc -l)" 0
if [[ $rc == 0 ]]; then echo "the move did not fail: what follows assumes it did"; exit "$((FAILS > 0 ? FAILS : 1))"; fi

# ------------------------------------------------------------------ 5. the move
step "5. the fix put right, and deploy/install.sh again: Tracker $NV moves in behind Burrow"
systemctl stop tracker
sqlite "UPDATE fixes SET lat = $LAT1 WHERE id = 1"
systemctl start tracker
ck "Tracker $OV serves again" wait_for "$T/api/version"
# And more reports to 0.1.0, as the phones go on: a fix with a fraction of
# a second to round up, a zero latitude, empty metadata; a renamed entity.
is "a phone reports again" "$(phone POST /api/entities/phone-a/fixes '[{"lat":0,"lon":0,"device_time":"2026-12-01T00:00:00.999Z","battery_pct":0,"metadata":{}}]' | J "d['latest']['id']")" 9
is "an entity is renamed" "$(phone PUT /api/entities/phone-b '{"name":"Sam (work)"}' | J "d['name']")" "Sam (work)"
save_phones "$SAVE/old"
is "rows in the SQLite file (entities|fixes)" "$(file_rows)" "4|9"
ck "the file has a write-ahead log beside it" test -s "$DBF-wal"
file_before=$(file_sum)
# As a move cut short at its worst moment would leave the schema (the power
# gone between the tables' creation and the import): tables, no rows.
install -m 0755 "$NEW_BIN" /usr/local/bin/tracker.cut-short
(cd / && runuser -u tracker -- /usr/local/bin/tracker.cut-short migrate -backup-dir off) >/dev/null 2>&1
rm -f /usr/local/bin/tracker.cut-short
ck "the schema has tables and no rows, as an interrupted move leaves it" test "$(rows)" = "0|0"
install_new; rc=$?
said "deploy/install.sh (run 2)"
is "install.sh exits 0" "$rc" 0
if [[ $rc != 0 ]]; then show_log "install.sh" 80; journalctl -u tracker -n 30; exit 1; fi
out=$(cat "$LOG")
has "it found the old installation" "$out" 'this machine has a Tracker 0\.1 installation: moving it behind Burrow'
has "it starts from the empty schema again" "$out" 'schema tracker has tables but no entities or fixes: emptying it first'
has "it says everything arrived, the server id too" "$out" "everything arrived: 4 entities, 9 fixes, and the server id $SID, as the file has them"
has "it converts tracker.env" "$out" 'converting /etc/tracker/tracker\.env \(the old one is kept as /etc/tracker/tracker\.env\.pre-burrow\)'
has "carrying the phones' port over" "$out" "carried over: TRACKER_ADDR=127\\.0\\.0\\.1:$TPORT \\(the phones' address\\)"
has "it says nothing changes for the phones" "$out" "Nothing changes for the phones, and nothing needs doing on them"
has "same port, same server id" "$out" "port \\(127\\.0\\.0\\.1:$TPORT\\), with the same API, and the server keeps its id \\($SID\\)"
has "it says the file still holds what is deleted later" "$out" 'INCLUDING ANY THAT ARE DELETED IN THE WEB UI'
has "and how to delete it, 0.1's own copy too" "$out" "sudo rm -f $DBF $DBF-wal( $DBF-shm)? $BAK $MARKER\$"
has "and the copies in the backups" "$out" "sudo sh -c 'rm -f $BACKUPS/tracker-pre-burrow-\\*'"
has "it keeps the $OV binary aside" "$out" "kept the binary from before, tracker $OV, as /usr/local/bin/tracker\\.pre-burrow"
has "it reports the new version" "$out" "^tracker $NVRE .* is running, behind Burrow"
has "the phones' way in: the portal" "$out" "Phones: +through the portal: the Android app connects with the Burrow app"
has "and their own port, still open" "$out" "Their own port, http://127\\.0\\.0\\.1:$TPORT/ .*is still open"
has "the web UI's" "$out" "Web UI: +https://127\\.0\\.0\\.1:$PORT/tracker/"
has "and the old file, until it is deleted" "$out" "Old data: +$DBF, Tracker 0\\.1's SQLite file, is kept"
hasnt "the import's file names are the real file's, not the scratch copy's" "$out" '/var/tmp/tracker-move'
hasnt "no warnings from the scripts" "$out" '^[a-z.-]+: warning:'
ck "tracker.service is running" systemctl is-active tracker
ck "and starts at boot" systemctl is-enabled tracker
ck "the portal answers (it was restarted for its new group)" wait_for "$P/api/version"

echo "  -- the phones' API: the same port, the same answers"
ck "the phones' port answers" wait_for "$T/api/version"
is "it is $NV, with the server_id it had" "$(phone GET /api/version | J "(d['app'], d['version'], d['server_id'])")" "('tracker', '$NV', '$SID')"
save_phones "$SAVE/new"
same_phones "$SAVE/old" "$SAVE/new"
is "rows in the tables (entities|fixes)" "$(rows)" "4|9"
is "a phone reports to $NV: fix ids carry on where they stopped" "$(phone POST /api/entities/phone-a/fixes '[{"lat":52.1,"lon":4.3}]' | J "(d['accepted'], d['latest']['id'])")" "(1, 10)"
is "a new phone makes itself known" "$(phone PUT /api/entities/phone-c '{"name":"Alex"}' | J "d['id']")" phone-c

echo "  -- the SQLite file"
copy=$(ls $BACKUPS/tracker-pre-burrow-*.db 2>/dev/null | tail -n 1)
is "two copies in the backup directory now (the failed attempt's and this one's)" "$(ls $BACKUPS/tracker-pre-burrow-*.db 2>/dev/null | wc -l)" 2
is "the file and its log are byte for byte what they were before the move" "$(file_sum)" "$file_before"
ck "the file is the copy taken before the move" cmp "$DBF" "$copy"
ck "and so is its write-ahead log" cmp "$DBF-wal" "$copy-wal"
is "the copy is the service's alone" "$(mode "$copy")" "tracker:tracker 600"
has "a note beside the file says where its data went" "$(cat "$MARKER" 2>/dev/null)" 'was moved into PostgreSQL'
ck "0.1's own copy is still there" test -s "$BAK"

echo "  -- the service and its configuration"
is "the unit runs as" "$(ps -o user= -p "$(cat /run/fake-systemd/pid/tracker.service)" | tr -d ' ')" tracker
is "the socket's directory" "$(mode /run/tracker)" "tracker:tracker 750"
is "the socket" "$(mode $SOCK)" "tracker:tracker 660"
is "the state directory is the service's alone" "$(mode /var/lib/tracker)" "tracker:tracker 700"
has "user burrow is in group tracker" "$(id -nG burrow)" '(^| )tracker( |$)'
is "the user from $OV is kept as it was" "$(getent passwd tracker | cut -d: -f6)" /var/lib/tracker
is "the tables are in schema tracker, owned by role tracker" "$(pg -d burrow -c "SELECT DISTINCT schemaname || '/' || tableowner FROM pg_tables WHERE schemaname NOT IN ('core', 'pg_catalog', 'information_schema')")" "tracker/tracker"
is "nothing of Tracker's landed in public" "$(pg -d burrow -c "SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public'")" 0
has "the $OV binary is kept for the way back" "$(/usr/local/bin/tracker.pre-burrow -version 2>&1)" "^tracker $OV "
ck "and is not what a failed start would fall back on" test ! -e /usr/local/bin/tracker.prev
ck "the staged binary is gone" test ! -e /usr/local/bin/tracker.migrating
is "tracker.env is new: root's, readable by the service" "$(mode "$ENVF")" "root:tracker 640"
is "it sets the phones' port, and nothing else" "$(grep -E '^[[:space:]]*[A-Z_]+=' "$ENVF")" "TRACKER_ADDR=127.0.0.1:$TPORT"
hasnt "nothing of the SQLite file" "$(cat "$ENVF")" '^[[:space:]]*#?[[:space:]]*TRACKER_DB='
is "the old one is kept, root's alone" "$(mode "$ENVF.pre-burrow")" "root:root 600"
is "as it was" "$(sha <"$ENVF.pre-burrow")" "$env_before"
ck "the current example is beside it" cmp -s "$REPO/deploy/tracker.env.example" "$ENVF.example"
is "the registry entry" "$(grep -E '^(NAME|TITLE|SOCKET|UNIT|BINARY|REPO|ORDER)=' /etc/burrow/apps.d/tracker.conf | tr '\n' ' ')" \
    "NAME=tracker TITLE=Tracker SOCKET=/run/tracker/tracker.sock UNIT=tracker.service BINARY=/usr/local/bin/tracker REPO=\"$REPO\" ORDER=40 "
hasnt "it opens nothing to API tokens" "$(cat /etc/burrow/apps.d/tracker.conf)" '^TOKEN_PATHS='
is "the icon beside it" "$(cat /etc/burrow/apps.d/tracker.svg)" "$(cat "$REPO/deploy/tracker.svg")"
is "no scratch directory is left" "$(ls -d /var/tmp/tracker-move.* 2>/dev/null | wc -l)" 0

echo "  -- the web UI, through the portal"
login
is "Tracker is on the launcher and up" "$(on_launcher)" "[('Tracker', '/tracker/', True)]"
is "/tracker/api/version" "$(api GET /tracker/api/version | J "(d['app'], d['version'])")" "('tracker', '$NV')"
is "/tracker/api/me is the logged-in user" "$(api GET /tracker/api/me | J "d['user']['name']")" Robin
is "/tracker/api/entities: what the phones reported" "$(api GET /tracker/api/entities | ids)" "$(phone GET /api/entities | ids)"
is "the page" "$(code -b "$JAR" "$P/tracker/" -H 'Accept: text/html')" 200
is "the map's tiles: the default" "$(api GET /tracker/api/config | J "d['tile_url']")" 'https://tile.openstreetmap.org/{z}/{x}/{y}.png'
echo "  -- and nobody else"
is "the API without a session" "$(code "$P/tracker/api/entities")" 401
is "a page leads to the login" "$(code "$P/tracker/" -H 'Accept: text/html')" 303
is "a delete without a session" "$(code -X DELETE "$P/tracker/api/entities/phone-b" -H "Origin: $P")" 401
is "a delete from another site" "$(code -b "$JAR" -X DELETE "$P/tracker/api/entities/phone-b" -H 'Origin: https://elsewhere.example')" 403
is "the socket is closed to everyone else on the machine" "$(runuser -u postgres -- curl -s -o /dev/null -w '%{http_code}' --unix-socket $SOCK http://x/api/entities 2>/dev/null)" 000
is "the phones' port still needs no login" "$(code "$T/api/entities")" 200
echo "  -- a delete, through the portal"
is "DELETE /tracker/api/entities/phone-b, with the session" "$(code -b "$JAR" -X DELETE "$P/tracker/api/entities/phone-b" -H "Origin: $P")" 200
is "phone-b is gone, on the phones' port too" "$(code "$T/api/entities/phone-b")" 404
is "and only phone-b" "$(phone GET /api/entities | J "sorted(e['id'] for e in d)")" "['boat.1', 'idle_2', 'phone-a', 'phone-c']"
echo "  -- whose a phone is: the portal's users"
is "Entities.Owner_ID is a foreign key to Core's Users" "$(pg -d burrow -c "SELECT conrelid::regclass || ' -> ' || confrelid::regclass FROM pg_constraint WHERE conname = 'fk_entities_owner_id'")" "tracker.entities -> core.users"
is "/tracker/api/users: the portal's users" "$(api GET /tracker/api/users | J "[u['name'] for u in d]")" "['Robin']"
uid=$(api GET /tracker/api/me | J "d['user']['id']")
is "saying whose phone-a is, without a session" "$(code -X PUT "$P/tracker/api/entities/phone-a" -H "Origin: $P" -H 'Content-Type: application/json' -d "{\"owner_id\":$uid}")" 401
is "and with it" "$(api PUT /tracker/api/entities/phone-a "{\"owner_id\":$uid}" | J "d['owner_id']")" "$uid"
is "a user there is not is refused" "$(code -b "$JAR" -X PUT "$P/tracker/api/entities/phone-a" -H "Origin: $P" -H 'Content-Type: application/json' -d '{"owner_id":9999}')" 400
is "a phone cannot say it (its port takes anyone's word)" "$(phone PUT /api/entities/phone-a '{"owner_id":null}' | J "d['owner_id']")" "$uid"
is "the portal's database refuses to lose a user who owns an entity" "$(pg -d burrow -c "DELETE FROM core.users WHERE id = $uid" 2>&1 | grep -c fk_entities_owner_id)" 1
is "the SQLite file still has it, and every position it reported" "$(python3 - "$DBF" <<'PY'
import sqlite3, sys, urllib.parse
con = sqlite3.connect("file:" + urllib.parse.quote(sys.argv[1]) + "?mode=ro", uri=True)
print(con.execute("SELECT (SELECT COUNT(*) FROM entities WHERE id = 'phone-b'), (SELECT COUNT(*) FROM fixes WHERE entity_id = 'phone-b')").fetchone())
PY
)" "(1, 2)"
is "and is otherwise untouched" "$(file_sum)" "$file_before"
after_move=$(rows)

# ------------------------------------------------------------------ 6. again
step "6. deploy/install.sh a second time"
env_now=$(sha <"$ENVF")
install_new; rc=$?
said "deploy/install.sh (run 3)"
is "install.sh exits 0" "$rc" 0
[[ $rc == 0 ]] || show_log "install.sh, second run" 60
out=$(cat "$LOG")
hasnt "nothing is moved a second time" "$out" 'moving it behind Burrow|importing the data|converting /etc'
has "it keeps tracker.env" "$out" "keeping existing $ENVF"
has "it still mentions the old file" "$out" "Old data: +$DBF"
is "migrate-to-burrow.sh --check finds nothing" "$(cd "$REPO" && deploy/migrate-to-burrow.sh --check >/dev/null 2>&1; echo $?)" 1
has "run by hand, it says so" "$(cd "$REPO" && deploy/migrate-to-burrow.sh 2>&1)" 'Nothing to migrate'
ck "tracker.service is running" systemctl is-active tracker
ck "the phones' port answers" wait_for "$T/api/version"
is "with the server_id" "$(phone GET /api/version | J "d['server_id']")" "$SID"
is "the rows are all there" "$(rows)" "$after_move"
is "the SQLite file is untouched" "$(file_sum)" "$file_before"
is "still two copies in the backup directory" "$(ls $BACKUPS/tracker-pre-burrow-*.db | wc -l)" 2
is "one tracker.env.pre-burrow" "$(ls "$ENVF".pre-burrow* | wc -l)" 1
is "tracker.env is untouched" "$(sha <"$ENVF")" "$env_now"
has "the $OV binary is still kept" "$(/usr/local/bin/tracker.pre-burrow -version 2>&1)" "^tracker $OV "
ck "the same binary again leaves no .prev" test ! -e /usr/local/bin/tracker.prev
is "Tracker is on the launcher" "$(on_launcher)" "[('Tracker', '/tracker/', True)]"

# ------------------------------------------------------------------ 6b. the phones through the portal
step "6b. a phone signed in through the Burrow app; then the phones' own port closed"
login
# What the Burrow app does: signs the phone in, and asks for a token for Tracker.
dev=$(curl -sk -X POST "$P/api/auth/device" -H 'Content-Type: application/json' -d "{\"user_id\":$ADMIN_ID,\"password\":\"$PASSWORD\",\"name\":\"Rehearsal phone\"}" | J "d['token']")
has "the portal signs a phone in" "$dev" '^bd_'
tok=$(curl -sk -X POST "$P/api/device/tokens" -H "Authorization: Bearer $dev" -H 'Content-Type: application/json' -d '{"app":"tracker"}' | J "d['token']")
has "and gives it a token for Tracker" "$tok" '^ba_'
# through METHOD PATH [JSON]: as the Android app, through the portal
through() { curl -sk -X "$1" "$P/tracker$2" -H "Authorization: Bearer $tok" ${3:+-H 'Content-Type: application/json' -d "$3"}; }
is "the tracker behind the portal is the one on the phones' port" "$(through GET /api/version | J "(d['app'], d['version'], d['server_id'])")" "('tracker', '$NV', '$SID')"
is "the phone makes itself known: nobody's yet" "$(through PUT /api/entities/phone-d '{"name":"Robin","source":"phone"}' | J "(d['id'], d['owner_id'])")" "('phone-d', None)"
is "it says whose it is: the user it is signed in as" "$(through PUT /api/entities/phone-d "{\"owner_id\":$ADMIN_ID}" | J "(d['name'], d['owner_id'])")" "('Robin', $ADMIN_ID)"
is "it reports" "$(through POST /api/entities/phone-d/fixes '[{"lat":52.1,"lon":4.3}]' | J "d['accepted']")" 1
is "it sees what the phones' port shows" "$(through GET /api/entities | ids)" "$(phone GET /api/entities | ids)"
is "its history" "$(through GET '/api/entities/phone-d/fixes?limit=5' | J "len(d)")" 1
is "without a token" "$(code -X POST "$P/tracker/api/entities/phone-d/fixes" -H 'Content-Type: application/json' -d '[{"lat":1,"lon":2}]')" 401
is "with one the portal never gave" "$(code "$P/tracker/api/entities" -H 'Authorization: Bearer ba_0000000000000000000000000000000000000000000')" 401

echo "  -- TRACKER_ADDR=off"
cp -p "$ENVF" "$ENVF.rehearse"
sed -i 's/^TRACKER_ADDR=.*/TRACKER_ADDR=off/' "$ENVF"
install_new; rc=$?
said "deploy/install.sh (the phones' port closed)"
is "install.sh exits 0" "$rc" 0
[[ $rc == 0 ]] || { show_log "install.sh, TRACKER_ADDR=off" 60; journalctl -u tracker -n 30; }
out=$(cat "$LOG")
has "it says the phones come through the portal" "$out" "Phones: +through the portal"
has "and that their own port is closed" "$out" 'their own port is closed: TRACKER_ADDR=off'
hasnt "it names no address for it" "$out" 'Their own port, http'
hasnt "no warnings" "$out" '^[a-z.-]+: warning:'
ck "tracker.service is running" systemctl is-active tracker
ck "the phones' port is closed" closed
is "Tracker is on the launcher and up" "$(on_launcher)" "[('Tracker', '/tracker/', True)]"
is "the phone goes on reporting through the portal" "$(through POST /api/entities/phone-d/fixes '[{"lat":52.2,"lon":4.4}]' | J "d['accepted']")" 1
is "the web UI too" "$(api GET /tracker/api/me | J "d['user']['name']")" Robin
has "the service's log says the port is closed" "$(journalctl -u tracker -n 20 2>&1)" "the phones' own port is closed \(-addr off\)"
mv -f "$ENVF.rehearse" "$ENVF"
systemctl restart tracker
ck "with tracker.env as it was, the phones' port answers again" wait_for "$T/api/version"
is "Tracker is on the launcher and up" "$(on_launcher)" "[('Tracker', '/tracker/', True)]"
is "the rehearsal's phone is deleted again, in the web UI" "$(api DELETE /tracker/api/entities/phone-d | J "d['deleted']")" 2
is "the rows are what they were" "$(rows)" "$after_move"
is "tracker.env is what it was" "$(sha <"$ENVF")" "$env_now"

# ------------------------------------------------------------------ 7. will not choose
step "7. a file never moved, and a schema with data: the installer will not choose"
mv "$MARKER" "$SAVE/marker"
install_new; rc=$?
said "deploy/install.sh (run 4)"
out=$(cat "$LOG")
is "install.sh stops" "$rc" 1
has "it says why" "$out" "$DBF is a Tracker 0\\.1 database that was never moved, and schema tracker of database burrow already holds"
has "and how to choose" "$out" "sudo touch $MARKER"
is "migrate-to-burrow.sh --check: 3" "$(cd "$REPO" && deploy/migrate-to-burrow.sh --check >/dev/null 2>&1; echo $?)" 3
ck "Tracker $NV goes on running" systemctl is-active tracker
is "with its rows" "$(rows)" "$after_move"
is "the SQLite file is untouched" "$(file_sum)" "$file_before"
mv "$SAVE/marker" "$MARKER"
install_new; rc=$?
said "deploy/install.sh (run 5)"
is "with the choice made (the note back), install.sh exits 0" "$rc" 0
is "and nothing was moved" "$(rows)" "$after_move"

# ------------------------------------------------------------------ 8. back and forth
step "8. the way back to $OV (uninstall.sh, the old tracker.env, the $OV installer), and forward again"
(cd "$REPO" && deploy/uninstall.sh) >"$LOG" 2>&1
is "uninstall.sh (without --purge) exits 0" "$?" 0
has "it says what it kept" "$(cat "$LOG")" 'Kept: Tracker.s data \(schema "tracker" of the PostgreSQL database "burrow"\)'
has "the 0.1 file among it" "$(cat "$LOG")" 'and the Tracker 0\.1 SQLite file'
ck "the phones' port is closed" closed
ck "the unit is gone" test ! -e /etc/systemd/system/tracker.service
ck "the binaries are gone" bash -c '! ls /usr/local/bin/tracker* 2>/dev/null | grep -q .'
ck "Tracker is off the portal's registry" bash -c '! ls /etc/burrow/apps.d/tracker.* 2>/dev/null | grep -q .'
is "the schema is kept, with its rows" "$(rows)" "$after_move"
ck "the configuration is kept" test -f "$ENVF"
ck "the system user is kept" getent passwd tracker
install -m 0644 "$ENVF.pre-burrow" "$ENVF"
(cd "$OLD" && deploy/install.sh "$OLD_BIN") >"$LOG" 2>&1; rc=$?
is "the $OV installer exits 0" "$rc" 0
[[ $rc == 0 ]] || { show_log "the $OV installer, on the way back" 40; journalctl -u tracker -n 20; }
ck "Tracker $OV answers on the phones' port" wait_for "$T/api/version"
is "it is $OV, with the server_id" "$(phone GET /api/version | J "(d['version'], d['server_id'])")" "('$OV', '$SID')"
is "it has what it had at the move (phone-b, deleted since, included)" "$(phone GET /api/entities | ids)" "$(J "[e['id'] for e in d]" <"$SAVE/old/entities.json")"
is "a phone reports to it" "$(phone POST /api/entities/phone-a/fixes '[{"lat":48.85,"lon":2.35}]' | J "d['accepted']")" 1

echo "  -- forward, with a $NV that does not start"
cat >"$OUT/tracker-broken" <<EOF
#!/bin/sh
# A Tracker $NV that does not start.
if [ "\$1" = -version ]; then exec "$NEW_BIN" -version; fi
echo "rehearsal: this tracker does not start" >&2
exit 1
EOF
chmod 0755 "$OUT/tracker-broken"
install_new "$OUT/tracker-broken"; rc=$?
said "deploy/install.sh (run 6, a binary that does not start)"
out=$(cat "$LOG")
is "install.sh fails" "$rc" 1
hasnt "no data is moved (the file's note says it was)" "$out" 'importing the data'
has "tracker.env is converted again, the first copy kept" "$out" 'the old one is kept as /etc/tracker/tracker\.env\.pre-burrow\.[0-9TZ]+\)'
has "the $OV binary is kept aside" "$out" "kept the binary from before, tracker $OV, as /usr/local/bin/tracker\\.pre-burrow"
has "the service did not start" "$out" 'tracker\.service is not running'
hasnt "and $OV is NOT put back" "$out" 'putting the previous binary back'
ck "tracker.service is not running" bash -c '! systemctl is-active tracker'
ck "the phones' port is closed (nothing takes their reports into a new file)" closed
has "the $OV binary is kept, as tracker.pre-burrow" "$(/usr/local/bin/tracker.pre-burrow -version 2>&1)" "^tracker $OV "
ck "and there is no .prev" test ! -e /usr/local/bin/tracker.prev
is "no new SQLite file in the state directory, nor in the unit's working directory" \
    "$(ls /var/lib/tracker | grep -Ev '^(backups|tracker\.db(-wal|-shm|\.moved-to-burrow|\.bak-.*)?)$'; ls /tracker.db* 2>/dev/null)" ""
is "the rows are as they were" "$(rows)" "$after_move"
echo "  -- and with one that does"
install_new; rc=$?
said "deploy/install.sh (run 7)"
is "install.sh exits 0" "$rc" 0
[[ $rc == 0 ]] || { show_log "install.sh, forward again" 60; journalctl -u tracker -n 30; }
ck "tracker.service is running" systemctl is-active tracker
ck "the phones' port answers" wait_for "$T/api/version"
is "it is $NV, with the server_id" "$(phone GET /api/version | J "(d['version'], d['server_id'])")" "('$NV', '$SID')"
is "with what Burrow's database has (not what $OV was given since)" "$(rows)" "$after_move"
is "phone-b stays deleted" "$(code "$T/api/entities/phone-b")" 404
is "two kept tracker.env now" "$(ls "$ENVF".pre-burrow* | wc -l)" 2
is "tracker.env sets the phones' port again" "$(grep -E '^[[:space:]]*[A-Z_]+=' "$ENVF")" "TRACKER_ADDR=127.0.0.1:$TPORT"
has "the $OV binary is still kept" "$(/usr/local/bin/tracker.pre-burrow -version 2>&1)" "^tracker $OV "
login
is "Tracker is back on the launcher" "$(on_launcher)" "[('Tracker', '/tracker/', True)]"

# ------------------------------------------------------------------ 9. purge
step "9. deploy/uninstall.sh --purge"
out=$(cd "$REPO" && echo no | deploy/uninstall.sh --purge 2>&1); rc=$?
is "not confirmed: it stops" "$rc" 1
has "and says so" "$out" 'not confirmed; nothing more was deleted'
has "having said what it would delete, and what not" "$out" "The Tracker 0\\.1 SQLite file in /var/lib/tracker is NOT deleted"
is "the schema is still there, with its rows" "$(rows)" "$after_move"
ck "and /etc/tracker" test -d /etc/tracker
out=$(cd "$REPO" && echo tracker | deploy/uninstall.sh --purge 2>&1); rc=$?
is "confirmed: it exits 0" "$rc" 0
[[ $rc == 0 ]] || echo "$out" | tail -n 20
is "the schema is gone" "$(pg -d burrow -c "SELECT count(*) FROM pg_namespace WHERE nspname = 'tracker'")" 0
is "the database role is gone" "$(pg -c "SELECT count(*) FROM pg_roles WHERE rolname = 'tracker'")" 0
ck "/etc/tracker is gone" test ! -e /etc/tracker
ck "the system user is gone" bash -c '! getent passwd tracker'
ck "and its group" bash -c '! getent group tracker'
hasnt "user burrow is in no group tracker" "$(id -nG burrow)" '(^| )tracker( |$)'
ck "the unit and the binaries are gone" bash -c '! ls /etc/systemd/system/tracker.service /usr/local/bin/tracker* 2>/dev/null | grep -q .'
is "the 0.1 SQLite file is kept, root's" "$(mode "$DBF")" "root:root 600"
is "with what it has" "$(file_rows | cut -d'|' -f1)" 4
ck "and 0.1's own copy, and the note" test -f "$BAK" -a -f "$MARKER"
ck "the backups are gone" test ! -e $BACKUPS
is "the state directory is root's alone" "$(mode /var/lib/tracker)" "root:root 700"
ck "the portal is still running" systemctl is-active burrow
login
ck "Tracker is off the portal's registry" bash -c '! ls /etc/burrow/apps.d/tracker.* 2>/dev/null | grep -q .'
# (The portal reads its registry again by itself, a moment later.)
apps=""; for _ in $(seq 40); do apps=$(api GET /api/session | J "[a['name'] for a in d['apps']]"); [[ $apps == "[]" ]] && break; sleep 0.3; done
is "with an empty launcher" "$apps" "[]"

step "9b. a new installation, beside the 0.1 file the purge left"
fresh_env
install_new; rc=$?
said "deploy/install.sh (run 8)"
is "install.sh exits 0" "$rc" 0
[[ $rc == 0 ]] || { show_log "install.sh, new installation" 60; journalctl -u tracker -n 30; }
out=$(cat "$LOG")
hasnt "the file left behind is not imported (its note says it was moved)" "$out" 'moving it behind Burrow'
ck "tracker.service is running" systemctl is-active tracker
ck "the phones' port answers" wait_for "$T/api/version"
ck "the service made its tables itself" test "$(tables)" -gt 0
SID2=$(phone GET /api/version | J "d['server_id']")
has "with a server_id of its own" "$SID2" '^[0-9a-f-]{36}$'
ck "not the old one" test "$SID2" != "$SID"
is "and no entities" "$(phone GET /api/entities)" "[]"
out=$(cd "$REPO" && echo tracker | deploy/uninstall.sh --purge 2>&1)
is "and purged again" "$?" 0
ck "the 0.1 file is still kept" test -f "$DBF"

step "9c. a new installation, on a machine that never had Tracker 0.1"
rm -rf /var/lib/tracker
fresh_env
is "migrate-to-burrow.sh --check finds nothing" "$(cd "$REPO" && deploy/migrate-to-burrow.sh --check >/dev/null 2>&1; echo $?)" 1
install_new; rc=$?
said "deploy/install.sh (run 9)"
is "install.sh exits 0" "$rc" 0
[[ $rc == 0 ]] || { show_log "install.sh, new installation" 60; journalctl -u tracker -n 30; }
out=$(cat "$LOG")
hasnt "nothing is moved" "$out" 'moving it behind Burrow|converting /etc'
hasnt "nothing is said of an old file" "$out" 'Old data:'
has "tracker.env is the admin's" "$out" "keeping existing $ENVF"
ck "tracker.service is running" systemctl is-active tracker
ck "the phones' port answers" wait_for "$T/api/version"
is "the state directory is the service's alone" "$(mode /var/lib/tracker)" "tracker:tracker 700"
is "a phone makes itself known" "$(phone PUT /api/entities/phone-a '{"name":"First phone"}' | J "d['id']")" phone-a
is "and reports" "$(phone POST /api/entities/phone-a/fixes '[{"lat":52.37,"lon":4.89}]' | J "(d['accepted'], d['latest']['id'])")" "(1, 1)"
login
is "Tracker is on the launcher" "$(on_launcher)" "[('Tracker', '/tracker/', True)]"
is "the web UI sees it" "$(api GET /tracker/api/entities | ids)" "['phone-a']"
out=$(cd "$REPO" && echo tracker | deploy/uninstall.sh --purge 2>&1)
is "and purged" "$?" 0
ck "nothing of Tracker's is left" bash -c '! ls -d /var/lib/tracker /etc/tracker /etc/systemd/system/tracker.service /usr/local/bin/tracker* 2>/dev/null | grep -q .'

step "9d. a Tracker ${OLDEST_TAG#v} machine (a SQLite file with no server id), moved in"
install -D -m 0644 "$OUT/$OLDEST_TAG/deploy/tracker.env.example" "$ENVF"
printf 'TRACKER_ADDR=127.0.0.1:%s\n' "$TPORT" >>"$ENVF"
(cd "$OUT/$OLDEST_TAG" && deploy/install.sh "$OUT/tracker-$OLDEST_TAG") >"$LOG" 2>&1; rc=$?
is "the ${OLDEST_TAG#v} installer exits 0" "$rc" 0
[[ $rc == 0 ]] || { show_log "the ${OLDEST_TAG#v} installer" 40; journalctl -u tracker -n 20; }
ck "Tracker ${OLDEST_TAG#v} answers on its port" wait_for "$T/api/version"
is "it has no server_id" "$(phone GET /api/version | J "(d['version'], 'server_id' in d)")" "('${OLDEST_TAG#v}', False)"
phone PUT /api/entities/old-phone '{"name":"Old phone"}' >/dev/null
is "a phone reports to it" "$(phone POST /api/entities/old-phone/fixes '[{"lat":52.37,"lon":4.89,"device_time":"2026-10-01T08:00:00.5Z","accuracy_m":7.125,"metadata":{"b":1,"aa":[true]}},{"lat":52.371,"lon":4.891}]' | J "d['accepted']")" 2
phone GET /api/entities >"$SAVE/oldest-entities.json"
phone GET "/api/entities/old-phone/fixes?limit=10000" >"$SAVE/oldest-fixes.json"
install_new; rc=$?
said "deploy/install.sh (run 10, from ${OLDEST_TAG#v})"
is "install.sh exits 0" "$rc" 0
[[ $rc == 0 ]] || { show_log "install.sh, from ${OLDEST_TAG#v}" 80; journalctl -u tracker -n 30; }
out=$(cat "$LOG")
has "it moved the file" "$out" 'everything arrived: 1 entities and 2 fixes, as the file has them \(it had no server id, as Tracker 0\.0.s had not: the server has a new one\)'
has "and says the server now has an id" "$out" 'The server now has an id, which Tracker 0\.0 had not'
hasnt "and does not claim it kept one" "$out" 'the server keeps its id'
has "it carried the port over" "$out" "carried over: TRACKER_ADDR=127\\.0\\.0\\.1:$TPORT"
has "it keeps the ${OLDEST_TAG#v} binary aside" "$out" "kept the binary from before, tracker ${OLDEST_TAG#v}, as /usr/local/bin/tracker\\.pre-burrow"
hasnt "no warnings from the scripts" "$out" '^[a-z.-]+: warning:'
ck "tracker.service is running" systemctl is-active tracker
ck "on the same port" wait_for "$T/api/version"
has "with a server_id now" "$(phone GET /api/version | J "d['server_id']")" '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
is "the entity, as ${OLDEST_TAG#v} had it (and no icon or colour)" "$(phone GET /api/entities | J "[(e['id'], e['name'], e['source'], e['created_at'], e['icon'], e['color'], e['latest']['id']) for e in d]")" \
    "$(J "[(e['id'], e['name'], e['source'], e['created_at'][:19] + 'Z', '', '', e['latest']['id']) for e in d]" <"$SAVE/oldest-entities.json")"
phone GET "/api/entities/old-phone/fixes?limit=10000" >"$SAVE/oldest-fixes.new.json"
eq "its fixes, every field" "$SAVE/oldest-fixes.json" "$SAVE/oldest-fixes.new.json"
has "the 0.0 binary is kept for the way back" "$(/usr/local/bin/tracker.pre-burrow -version 2>&1)" "^tracker ${OLDEST_TAG#v} "
out=$(cd "$REPO" && echo tracker | deploy/uninstall.sh --purge 2>&1)
is "and purged" "$?" 0
ck "the ${OLDEST_TAG#v} file is kept" test -f "$DBF" -a -f "$MARKER"

echo
echo "$CHECKS checks, $VALUES values compared between $OV and $NV; $FAILS failed"
exit $((FAILS > 250 ? 250 : FAILS))
