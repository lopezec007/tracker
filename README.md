# Tracker

A private location tracker: an Android app reports each phone's position to
this small server, which keeps the full history and serves every entity's
latest fix back to the phones for display in OsmAnd. A web UI, an app in the
[Burrow](https://github.com/lopezec007/burrow) portal, shows where everyone
is and has been on an OpenStreetMap map and is where recorded positions are
deleted. The phones come in through the portal too: the app gets its address
and who it reports as from the Burrow app on the phone. The data is a schema
of Burrow's PostgreSQL database. See
[spec.md](spec.md) for the full requirements. This directory is the server;
the app lives in [android/](android/).

## Build and run

Requires Go 1.26+ and a PostgreSQL database laid out as Burrow's is (on a
server, Burrow's own; for development a scratch one, see
[Development](#development)). The web UI is plain files built into the
binary (no front-end toolchain).

    make build
    ./tracker -addr :8081 -web-addr unix:/run/tracker/tracker.sock

| Flag | Environment | Default | |
|---|---|---|---|
| `-addr` | `TRACKER_ADDR` | `:8081` | The phones' own port: plain HTTP with no login, on the private network. `off` closes it: the phones then come in through the portal alone. |
| `-web-addr` | `TRACKER_WEB_ADDR` | (none) | Behind the portal, the web UI and the phones signed in through the Burrow app: `unix:PATH` for the socket Burrow reaches it on, or `host:port` in development. Empty: neither. |
| `-db` | `TRACKER_DATABASE_URL` | `postgres:///burrow?host=/var/run/postgresql` | PostgreSQL connection: Burrow's database, over the local socket. |
| `-schema` | `TRACKER_SCHEMA` | `tracker` | The schema holding the tracker's tables (the portal's users are in schema `core`). |
| `-backup-dir` | `TRACKER_BACKUP_DIR` | `$STATE_DIRECTORY/backups`, else `./backups` | Where the schema is dumped before an upgrade changes it; `off` migrates without a dump. |
| `-tile-url` | `TRACKER_TILE_URL` | `https://tile.openstreetmap.org/{z}/{x}/{y}.png` | The map's tiles. |
| `-dev-user` | `TRACKER_DEV_USER` | (none) | Development and tests only: take every request to the web UI to be from this user (a name in the Core schema), with no login. |
| `-static` | `TRACKER_STATIC_DIR` | (none) | Development: serve the web UI from this directory instead of the copy in the binary. |

Two subcommands are the installer's, with the same `-db`, `-schema` and
`-backup-dir`:

    tracker migrate                     bring the schema up to date and exit (a start does the same)
    tracker import-sqlite -from FILE    copy a tracker 0.1.x SQLite file into the migrated, empty schema

`tracker -version` prints the semantic version, its release date and the git
build id (`GET /api/version` reports the same). The version and date live at
the top of `main.go`; a release bumps them, adds its entry to
[CHANGELOG.md](CHANGELOG.md) (Burrow's Updates page shows it) and is tagged
`vX.Y.Z`.

To look at the web UI without a portal: `make demo && make run`, then open
<http://127.0.0.1:8082/> (see [Development](#development)).

## How it works

- An **entity** is anything with a position: a phone running the app, or in
  future an APRS station or an aircraft. It has a stable id (generated once
  by the phone), a display name, and a `source` (`phone` for the app). The
  app sends `PUT /api/entities/{id}` with its name on start-up and whenever
  the name changes; the server creates or renames, so a rename reaches every
  other phone on its next poll and never creates a second entity.
- A **fix** is one position report. The server stamps each fix with its own
  receive time (`received_at`), which is authoritative: the entity's
  **latest** fix is the one with the greatest `received_at`, and among fixes
  received in the same batch the one posted last. The device's own clock
  (`device_time`) is kept for information, e.g. to see when a fix queued
  offline was really taken.
- Nothing is pruned by the server on its own. History is available per
  entity with a time range, and goes only when someone deletes it in the web
  UI.
- Nothing is phone-specific. New sources (APRS, ADS-B, ...) are meant to be
  added as ingesters inside this binary that write through the same store
  with their own `source` and `metadata`; the HTTP API does not care where a
  fix came from.

## Web UI

Three pages, in the title bar every Burrow app has:

- **Map**: every entity's latest position on an OpenStreetMap map and in a
  list beside it (how long ago, accuracy, speed, battery), asked for again
  every half minute. An entity that has been quiet for over an hour is
  faded. Clicking one shows everything its latest fix holds.
- **History**: one entity's fixes for a range of days (today, yesterday, the
  last 7, 30 or 365 days, all time, or two dates), drawn as a track on the
  map and listed in a table, newest first. Clicking a row shows the fix on
  the map and the other way round. Rows are ticked singly, in runs
  (Shift+click) or all at once, and "Select area" (or Shift+drag on the map)
  ticks every fix inside a box; "Delete selected" deletes the ticked ones.
- **Data**: whose each entity is (its owner, one of the portal's users,
  chosen here), how many fixes the server holds of it and from when to
  when, and deleting in bulk: an entity's fixes before a day or between two
  days, all of its fixes, or the entity itself; and "Delete by date…" for
  every entity at once. The dialog says how many fixes a choice comes to
  before anything is deleted.

**Two listeners.** The tracker listens twice over the one database:

- `-web-addr` is behind the Burrow portal: the web UI's pages, and an API
  that has everything the phones need plus deleting. In production it is a
  unix socket that only the portal can reach. The portal does the HTTPS and
  the logging in, serves the tracker under `/tracker/`, and tells it which
  user each request is from; a request the portal did not vouch for is
  refused. Since 0.3 this is the phones' way in too: the Android app is
  signed in through the Burrow app on the phone (Burrow 0.6.0 or later),
  and the portal takes its requests as that user's.
- `-addr` is the port the phones had before that: plain HTTP with no login
  on the private network. It reads and adds; it cannot delete and serves no
  pages. It is still open by default, so that a phone goes on reporting
  until its app is updated and connected with Burrow; `TRACKER_ADDR=off`
  closes it once every phone is (see [Configuration](#configuration)).

The tracker has no users of its own: the users are the portal's. An entity
can have one of them as its owner, which says whose phone it is and nothing
more: everyone who can log in to the portal sees every entity and can delete
any of it, as in Burrow's other apps. A phone connected through Burrow
makes its entity its user's when it connects, where the entity is still
nobody's; on the phones' own port nobody is logged in, and an entity made
there is nobody's until someone says on the Data page whose it is. The Data
page goes on deciding either way.
Like those apps the tracker keeps its data in a schema of
its own in Burrow's PostgreSQL database, so one dump of that database covers
it (see [Backup](#backup)). The title bar, tables,
buttons, menus and dialogs are Burrow's shared front end (the `ui` package of
the Burrow module, served under `_ui/`); the map is
[Leaflet](https://leafletjs.com), vendored in `static/vendor/leaflet`.

**Map tiles and privacy.** The map's tiles are fetched by the browser
straight from the tile server, by default OpenStreetMap's
(`tile.openstreetmap.org`, under its
[tile usage policy](https://operations.osmfoundation.org/policies/tiles/)).
That server therefore sees the browser's address and which areas of the map
are looked at, though never a position, a name or anything else the tracker
holds, and only the site's address as the referrer, not the page's. The
tracker server itself contacts nothing. `TRACKER_TILE_URL` points the map at
another tile server (one of your own, for instance) with the same
`{z}/{x}/{y}` scheme.

**What deleting does.** A deleted fix or entity is removed from the database
for good; there is no undo. It is gone from the tracker and from every dump
of the database made from then on. It is not scrubbed from the disk:
PostgreSQL reuses the space a deleted row took in its own time, and keeps a
log of recent changes, so for a while the bytes could still be found by
someone with the database's files and the tools to dig in them. Copies made
earlier still hold it in the ordinary way: backups of the database, the dump
a schema upgrade leaves in `/var/lib/tracker/backups`, and, on a server that
ran 0.1.x, the SQLite file the data was moved from and its copy (see
[Upgrading from 0.1](#upgrading-from-01)). So does a history track a
phone has already loaded into OsmAnd (the app's *History…*), until it is
loaded again or removed there. Deleting an entity whose
phone is still reporting does not stop the phone: at its next report the app
finds the entity gone, creates it again under the same id and carries on,
without the old history, icon or colour. To stop a phone, pause or uninstall
the app. Every delete is logged in the journal with the portal user's id and
what was selected (never the positions themselves).

## API

All JSON; errors are `{"error": "message"}` with 400 (bad input), 404
(unknown entity or path) or 405 (wrong method). Timestamps are RFC 3339 in
UTC; clients may send any offset and any sub-second precision, and the
server keeps and returns whole seconds (`2026-12-03T18:30:00Z`).

### The phones' API

On the phones' own port (`-addr`) as it is, and behind the portal under
`/tracker/api/...`, where the Burrow app's token says who is asking (sent as
`Authorization: Bearer ...`; without one the portal answers 401).

    GET  /api/version                  {"app": "tracker", "server_id", "version", "date", "build"}
    PUT  /api/entities/{id}            {"name"?, "source"?, "icon"?, "color"?}  create or update; 200 with the entity
    GET  /api/entities                 every entity with its latest fix, ordered by name then id
    GET  /api/entities/{id}            one entity with its latest fix, or 404
    POST /api/entities/{id}/fixes      [fix, ...] 1 to 500 fixes; 201 {"accepted": n, "latest": fix}
    GET  /api/entities/{id}/fixes      history, oldest first; ?from=&to=&limit=

`GET /api/version`: `server_id` is a UUID made when the tracker's schema is
first created and never changed. The app records it when it is set up and refuses
to send anything to, or read anything from, an address where a different id
(or no tracker at all) answers, so a phone that roams onto another network
where the same IP belongs to some other machine stays quiet and keeps its
queue. Restoring the database from a backup keeps the id, and so does moving
a 0.1.x installation into Burrow's database; starting with a fresh schema
makes a new one, and each phone must then "forget" the old one in its
Settings.

`PUT /api/entities/{id}`: `id` is 1 to 64 characters of `A-Za-z0-9._-`. Every
body field is optional and an absent field is left unchanged, so a client
that only knows the name does not wipe what another set. `name` is trimmed
and must be 1 to 64 characters, and is required to create an entity.
`source` is 1 to 32 characters of `a-z0-9_-`, defaults to `phone` when
creating, and cannot be changed afterwards (400). `icon` is the name of an
OsmAnd built-in icon (up to 64 characters of `a-z0-9_`) and `color` a
`#rrggbb` string; an empty string clears either and `""` is the client's
default. `updated_at` moves when name, icon, colour or owner actually
change, not on fixes and not on a PUT that changes nothing. `owner_id` in
the body is passed over here like any unknown field: whose an entity is can
only be said through the web UI's API.

`POST /api/entities/{id}/fixes`: the body is a JSON array of fixes. All of
them are validated first and inserted in one transaction, so on a 400 nothing
is stored. 404 if the entity does not exist (the app always PUTs its entity
first). A fix is:

    {"device_time": "2026-10-22T18:00:00Z", "lat": 45.5, "lon": -73.6,
     "accuracy_m": 12.5, "altitude_m": 40.0, "speed_mps": 1.2, "heading_deg": 270.0,
     "battery_pct": 83, "metadata": {"provider": "gps"}}

`lat` (-90..90) and `lon` (-180..180) are required; everything else may be
null or absent. `accuracy_m` and `speed_mps` must not be negative,
`heading_deg` is 0..360, `battery_pct` an integer 0..100, `metadata` a JSON
object, `device_time` RFC 3339. Unknown fields are ignored.

What is stored is what the columns hold, and comes back so: `lat` and `lon`
rounded to seven decimal places (about a centimetre), `accuracy_m`,
`altitude_m`, `speed_mps` and `heading_deg` to two, `device_time` cut to the
second. `metadata` comes back as the same JSON object, though not
necessarily with its keys in the order they were sent. A value too large for
its column is refused with 400 like any other invalid one: `accuracy_m` and
`altitude_m` beyond 9 999 999 m, `speed_mps` beyond 99 999, and `metadata`
PostgreSQL cannot hold (a NUL character in a string).

`GET /api/entities/{id}/fixes`: `from` (inclusive) and `to` (exclusive) filter
on `received_at`; `limit` defaults to 1000 and may be at most 10000. The
result is ordered by `received_at` then id.

Entity JSON: `id`, `name`, `source`, `icon`, `color`, `owner_id` (the id of
the portal user whose it is, or null), `created_at`,
`updated_at`, `latest` (a fix, or null). Fix JSON: `id`, `entity_id`, `received_at`, `device_time`,
`lat`, `lon`, `accuracy_m`, `altitude_m`, `speed_mps`, `heading_deg`,
`battery_pct`, `metadata`. Nullable fields are always present, as `null` when
unset.

### The web UI's API (`-web-addr`)

Everything above, and what only a logged-in person gets. Behind the portal
these are under `/tracker/api/...`; a request without the portal's word on
who it is from gets 401, and one made with a Burrow API token 403 (the web
API is for people; a phone signed in through the Burrow app is one, since
someone typed a password there, and the portal presents its requests as
that user's session).

    GET    /api/me                {"user": {"id", "name", "color", "is_admin"}}
    GET    /api/users             [{"id", "name", "color", "is_virtual"}] the portal's users, by name
    PUT    /api/entities/{id}     as the phones', and {"owner_id": 3} or {"owner_id": null}
    GET    /api/config            {"tile_url", "tile_max_zoom"}
    GET    /api/stats             {"entities": [{"id", "fixes", "first_received_at", "last_received_at"}]}
    DELETE /api/entities/{id}     the entity and all of its fixes; 200 {"deleted": n}, or 404
    POST   /api/fixes/delete      delete (or count) fixes; 200 {"deleted": n}

`GET /api/me`: the portal tells the tracker a user id; the name, colour
(null when the user has none) and admin flag are the portal's, read from its
Core schema. In development it is the user `-dev-user` names.

`PUT /api/entities/{id}` with `owner_id`: the id of one of the users `GET
/api/users` lists (a virtual user, an owner that is not a person, will do),
or null for nobody's; absent, the owner is left as it is. An id that is no
user's is a 400. Anyone logged in can set any entity's owner. While an
entity has an owner, the portal refuses to delete that user (as with the
owners in Burrow's other apps): give the entity to someone else or to
nobody first.

`POST /api/fixes/delete`: the body says which fixes, and every condition
given must hold:

    {"entity_id": "phone-1", "ids": [17, 18], "from": "...", "to": "...", "all": false, "dry_run": false}

`entity_id` limits it to one entity (404 if there is no such entity); without
it, to none. `ids` (at most 100000) are fix ids; one that does not exist, or
belongs to another entity than `entity_id`, is passed over. `from`
(inclusive) and `to` (exclusive) are on `received_at`, as in the history
query. A body that selects nothing in particular (no `ids`, no `from`, no
`to`) is refused with 400 unless it says `"all": true`, which means every fix
of the entity, or without `entity_id` every fix there is; the entities
themselves stay. With `"dry_run": true` nothing is deleted and `deleted` is
how many fixes would be. `n` in `DELETE /api/entities/{id}` is the number of
fixes that went with the entity.

## Data model

A schema of its own, `tracker`, in Burrow's PostgreSQL database (`burrow`),
owned by the database role `tracker`. The naming and types are the ones the
portal and its other apps use: `Capitalized_Snake_Case` written unquoted (so
psql shows `tracker.entities`, `received_utc`), `PK_`/`UN_`/`FK_`/`CK_`/`IX_`
constraint names, `*_UTC` columns of `timestamp(0)` holding UTC wall time,
`numeric` with explicit places for what is measured, `jsonb` for JSON.

    Entities  ID serial PK, Key varchar(64) UNIQUE (the id the API uses), Name varchar(64),
              Source varchar(32), Icon varchar(64) NULL, Color char(7) NULL ('#rrggbb'),
              Owner_ID smallint NULL -> Core's Users, Created_UTC, Updated_UTC
              index IX_Entities_Owner_ID (Owner_ID) where it is not null
    Fixes     ID bigserial PK, Entity_ID -> Entities, Received_UTC, Device_UTC NULL,
              Latitude numeric(9,7), Longitude numeric(10,7), Accuracy_Meters numeric(9,2) NULL,
              Altitude_Meters numeric(9,2) NULL, Speed_MPS numeric(7,2) NULL, Heading_Degrees numeric(5,2) NULL,
              Battery_Percent smallint NULL, Metadata jsonb NULL (an object)
              index IX_Fixes_Entity_ID (Entity_ID, Received_UTC, ID)
    Settings  ID smallserial PK, Name varchar(63) UNIQUE, Value text   (server_id)

The schema is
[internal/db/migrations/0001_schema.sql](internal/db/migrations/0001_schema.sql),
where every column and constraint is explained. The service applies every
migration not yet recorded in the schema's own `Schema_Migrations` when it
starts (Burrow's `db` package is the runner); schema changes are always new
numbered files, never edits. The search path is `tracker, core`, as for
every app: `Entities.Owner_ID` is a foreign key to the portal's `Users`
(`FK_Entities_Owner_ID`, named and typed as the owners in Planner and
Squirrel are, with no `ON DELETE` action), nullable because a phone, an APRS
station or an aircraft reports without a login and so starts as nobody's.

In psql: `sudo -u tracker psql burrow` has the search path already; as
`postgres`, write `tracker.fixes` or `SET search_path = tracker, core;`.

## Android app

The phone client lives in [android/](android/): Kotlin and Jetpack Compose,
built for GrapheneOS first, queueing fixes offline and showing every entity
in OsmAnd. It signs in through the Burrow app on the phone (Burrow's
`android/`), which gives it the tracker's address behind the portal and a
token; the tracker's own port, where still open, can be typed in by hand
instead. See [android/README.md](android/README.md) for the design and
[android/SETUP.md](android/SETUP.md) for the toolchain; `make android`,
`make android-test`, `make android-release` and `make android-install` wrap
the Gradle build.

## Deploying on Debian

The server runs as a systemd service on a Debian 13 host, behind the
[Burrow](https://github.com/lopezec007/burrow) portal; see `deploy/`. Burrow
(0.5.0 or later) has to be installed first, from its own checkout (`sudo
deploy/install.sh` there): it holds the PostgreSQL database the tracker's
tables are a schema of, and does the HTTPS and the logging in for the web
UI and for the phones (those need Burrow 0.6.0 or later, and the Burrow app
on each phone). The tracker also still listens on a port of its own, plain
HTTP with no authentication, for phones whose app has not been connected
with Burrow yet: keep that port on a private network (a WireGuard VPN), and
close it with `TRACKER_ADDR=off` once no phone uses it.

### Install

On a machine with Go, build a static linux/amd64 binary (no cgo, so it runs
on any x86-64 Debian regardless of installed libraries):

    make dist            # -> dist/tracker, versioned from `git describe`

Then, on the target host as root, from a checkout of this repo:

    sudo deploy/install.sh dist/tracker      # or: sudo make install BIN=dist/tracker

If Go is installed on the host you can omit the argument and the script builds
the binary itself, as the checkout's owner (that user needs git access to
the private Burrow module). Without Burrow on the machine the script stops
before changing anything and says so. It is idempotent and:

- creates the `tracker` system user, and in Burrow's database (`burrow`) the
  role and the schema of the same name; the service logs in over
  PostgreSQL's local socket by peer authentication, so there is no database
  password anywhere
- on a machine that runs tracker 0.1.x, moves its data and configuration
  over, once (see [Upgrading from 0.1](#upgrading-from-01))
- installs the binary to `/usr/local/bin/tracker` (keeping the previous one
  as `tracker.prev`, put back if the new one does not start) and
  `deploy/tracker.service` to `/etc/systemd/system/`
- creates `/etc/tracker/tracker.env` from `deploy/tracker.env.example` if it
  does not already exist (an existing file is never touched)
- registers Tracker with the portal (`/etc/burrow/apps.d/tracker.conf` and
  `tracker.svg`, with `REPO` set to this checkout), which puts it on the
  launcher, makes the web UI available at `https://<portal>/tracker/`, and
  puts the portal's user `burrow` in the group `tracker`, so that the
  portal, and nothing else on the machine, can reach the web UI's socket
  (`/run/tracker/tracker.sock`)
- enables and (re)starts the service, which creates or upgrades its schema
  itself, and prints the phones' URL and where the web UI is

Tracker is then also on the portal's Updates page, which can install new
release tags itself (it runs `deploy/install.sh` in the checkout).

Users and login are the portal's: everyone who can log in there sees every
entity and can delete. Whose a phone is is said on the web UI's Data page.

### Configuration

`/etc/tracker/tracker.env` holds `KEY=VALUE` lines read by systemd:

    TRACKER_ADDR=:8081                   # the phones' own port (no login); default reaches the whole LAN. "off" closes it
    TRACKER_WEB_ADDR=unix:/run/tracker/tracker.sock   # the web UI, for the portal; empty = no web UI
    TRACKER_DATABASE_URL=postgres:///burrow?host=/var/run/postgresql
    TRACKER_SCHEMA=tracker
    TRACKER_BACKUP_DIR=/var/lib/tracker/backups
    TRACKER_TILE_URL=https://tile.openstreetmap.org/{z}/{x}/{y}.png

All are optional; the defaults above are built into the unit (and the
binary). After editing run `systemctl restart tracker`. Logs go to the
journal, one line per API request and one per delete:
`journalctl -u tracker -f`.

`TRACKER_WEB_ADDR` must be the socket the registry entry names (`SOCKET=` in
`/etc/burrow/apps.d/tracker.conf`); change both or neither. Never make it a
TCP address on a server: the web UI believes whatever is on the other end of
it about who is logged in, which is only safe when that can only be the
portal. A web UI address or tile URL the tracker cannot use, or a database
it cannot reach, stops the whole service at start-up, the phones' API
included, so a mistake there shows at once (the installer reports it and
puts the previous binary back); the phones queue their fixes meanwhile.

The unit runs with `ProtectSystem=strict` and related hardening, so the only
writable locations are the state directory `/var/lib/tracker` and the runtime
directory `/run/tracker` (created and owned by systemd via `StateDirectory=`
and `RuntimeDirectory=`). To listen on a port below 1024, see the capability
note in `deploy/tracker.service`.

### Where the data lives

In PostgreSQL: schema `tracker` of the database `burrow`, beside the
portal's own schema (`core`) and the other apps' (see [Data
model](#data-model)). `sudo -u tracker psql burrow` opens it.

On disk the service keeps only `/var/lib/tracker/backups`: a dump of its
schema from before each upgrade that changed it (the last five). A machine
that ran 0.1.x also has the SQLite file there that the data was moved from
(next section).

### Upgrade

Build a new binary and re-run the installer; it replaces the binary and unit
and restarts the service, leaving the env file and the data alone:

    make dist && sudo deploy/install.sh dist/tracker

The portal's Updates page does the same for a new release tag. When a
release changes the schema, the service applies the new migrations as it
starts, after dumping the schema as it was to
`/var/lib/tracker/backups/tracker-pre-migration-*.dump` (`pg_dump -Fc` of
the one schema; the path is in the journal). If the dump cannot be written
the upgrade stops with the schema untouched.

### Upgrading from 0.1

Tracker 0.1.x kept everything in a SQLite file
(`/var/lib/tracker/tracker.db`) and knew nothing of Burrow. Install Burrow
first, then run this version's installer as above. It finds the old
installation and runs `deploy/migrate-to-burrow.sh`, which, with the service
stopped:

1. copies the SQLite file, with its write-ahead log, to
   `/var/lib/tracker/backups/tracker-pre-burrow-<UTC time>.db`;
2. creates the tables in schema `tracker` (`tracker migrate`) and copies the
   file's data into them in one transaction (`tracker import-sqlite`): every
   entity, every fix under the id it had, and the server id;
3. checks that what arrived is what the file holds, and leaves a note beside
   the file (`tracker.db.moved-to-burrow`) so that it is never moved twice;
4. writes a new `/etc/tracker/tracker.env`, keeping the old one as
   `tracker.env.pre-burrow` and carrying the phones' address over.

Nothing changes for the phones: same port, same API, and the same server
id, so they recognise the tracker and send what they queued meanwhile. No
new app is needed. If any step fails, the schema is emptied again and 0.1 is
started as it was; the installer says so. The entities arrive as nobody's
(0.1 knew no users): say whose each is on the Data page afterwards.

What does change in the data, because of the column types the database
uses: times are kept to the second (0.1 kept nanoseconds), positions to
seven decimal places of a degree and the other measurements to two. An
optional value 0.1 accepted that the new columns cannot hold (an accuracy
beyond 9 999 999 m, say) is left out of its fix, and the import says how
many there were.

The script does not choose between two sets of data: if the SQLite file was
never moved and the schema already holds entities or fixes, it changes
nothing, says how to pick one, and exits.

**The old file.** The SQLite file itself is never changed or deleted. It
stays in `/var/lib/tracker`, unused, and still holds every position up to
the move, including any deleted in the web UI since. Once the move is known
to be good, delete it and its copy; the installer prints the commands, which
come to:

    sudo rm -f /var/lib/tracker/tracker.db /var/lib/tracker/tracker.db-wal /var/lib/tracker/tracker.db-shm \
               /var/lib/tracker/tracker.db.bak-* /var/lib/tracker/tracker.db.moved-to-burrow
    sudo sh -c 'rm -f /var/lib/tracker/backups/tracker-pre-burrow-*'

**Importing again.** To throw away what is in the schema and import the
file a second time: stop the service, empty the schema, remove the note and
run the installer:

    sudo systemctl stop tracker
    sudo -u postgres psql burrow -c 'DROP SCHEMA tracker CASCADE' -c 'CREATE SCHEMA tracker AUTHORIZATION tracker'
    sudo rm -f /var/lib/tracker/tracker.db.moved-to-burrow
    sudo deploy/install.sh dist/tracker

**Going back to 0.1.** The SQLite file is as it was at the moment of the
move; fixes received since are in PostgreSQL only and do not come back with
it.

    sudo deploy/uninstall.sh                      # keeps the data, both kinds
    sudo cp /etc/tracker/tracker.env.pre-burrow /etc/tracker/tracker.env
    git checkout v0.1.0 && make dist && sudo deploy/install.sh dist/tracker

### Backup

The tracker's data is part of Burrow's database, so the one dump that backs
up the portal backs up the tracker (and every other app):

    sudo -u postgres pg_dump -Fc burrow > burrow-$(date +%F).dump

See Burrow's README ("Backup") for running that nightly and for restoring.
Just the tracker's part:

    sudo -u postgres pg_dump -Fc -n tracker burrow > tracker-$(date +%F).dump

and to put it back (the service stopped; this replaces the whole schema):

    sudo systemctl stop tracker
    sudo -u postgres psql burrow -c 'DROP SCHEMA IF EXISTS tracker CASCADE'
    sudo -u postgres pg_restore -d burrow tracker-2026-12-03.dump
    sudo systemctl start tracker

A restored schema has the server id it had, so the phones still recognise
the tracker. Its entities' owners are ids of the portal's users, so a dump
of the tracker alone only restores into a database that has those users (the
one it came from, or one restored from the whole database's dump).

A backup holds whatever had not been deleted when it was made: positions
deleted in the web UI since are still in older backups, and restoring one
brings them back. If deleting something for good matters, prune the backups
that hold it too, the dumps in `/var/lib/tracker/backups` and a 0.1 SQLite
file included.

### Uninstall

    sudo deploy/uninstall.sh

This stops and disables the service, removes the unit and binary, and takes
Tracker off the Burrow portal (its registry entry and what the Updates page
knew of it). It deliberately leaves the data (the schema in Burrow's
database), `/var/lib/tracker`, `/etc/tracker` and the `tracker` user in
place.

    sudo deploy/uninstall.sh --purge

also deletes those: the schema with every entity's whole history, the
database role, the dumps in `/var/lib/tracker/backups`, the configuration,
and the user and group. It asks you to type `tracker` first. A 0.1 SQLite
file is the one thing it does not delete: it is left in `/var/lib/tracker`,
owned by root, and the script says so. Burrow, its database and PostgreSQL
stay installed either way.

## Development

Needs Go 1.26+, a local PostgreSQL, and Node.js for the browser tests.
Scratch databases, once (the devtool only touches one whose name ends in
`_dev`, `_test` or `_e2e`):

    sudo -u postgres createuser --createdb $USER
    createdb tracker_dev && createdb tracker_test && createdb tracker_e2e

Layout:

    main.go               flags, the two listeners, request logging; `tracker migrate` and `tracker import-sqlite`
    internal/db           the schema's migrations, and the connection pool, over Burrow's db package
    internal/store        PostgreSQL persistence and validation (entities, fixes, deleting)
    internal/api          JSON API handlers: api.go the phones', web.go what the web UI adds
    internal/importer     a 0.1.x SQLite file into the schema (`tracker import-sqlite`)
    internal/testdb       throwaway schemas for tests
    static/               the web UI: index.html, js/ (app.js, api.js, map.js, fmt.js, pages/), css/, vendor/leaflet
    cmd/devtool           scratch databases: an empty schema, or one with demo data (`devtool reset|demo DSN [SCHEMA]`)
    e2e/                  browser tests (Playwright)
    deploy/               systemd unit, env example, Burrow registry entry and icon; install, migrate-to-burrow
                          and uninstall scripts; their rehearsal
    android/              the Android app (see its README)

Commands:

    make demo             # wipe the dev database's tracker schema and load demo data (four entities, a month of made-up history)
    make run              # dev server: phones' API on 127.0.0.1:8081, web UI on http://127.0.0.1:8082/

    export TRACKER_TEST_DATABASE_URL='postgres:///tracker_test?host=/var/run/postgresql'
    make test             # go vet + go test; the database tests skip without the variable

    export TRACKER_E2E_DATABASE_URL='postgres:///tracker_e2e?host=/var/run/postgresql'
    make e2e              # the browser tests, in Chromium and Firefox

    make dist             # static linux/amd64 binary in dist/ (CGO_ENABLED=0)
    make install          # install behind Burrow on this host (root; see Deploying)
    make rehearse         # run deploy/ end to end as root in a throwaway namespace (no root needed)
    make android          # debug APK; android-test, android-release, android-install likewise

A scratch database is laid out as the real one: schema `core` with the
portal's tables, made by Burrow's own migrations, and schema `tracker`.
`make demo` puts two users into Core, Alex (an admin) and Jordan. `make run`
serves the web UI from `static/` as it is on disk (edit and reload) with no
portal in front: every request is taken to be from Alex (`make run
DEV_USER=Jordan` for the other).

The Burrow module pinned in `go.mod` (`github.com/lopezec007/burrow`, a
private repository: `GOPRIVATE` must cover it) supplies the app's side of the
portal (`app`), the database pool, migration runner and pre-migration dump
(`db`, `core`, `testdb`), static file serving (`web`) and the shared front
end (`ui`; see its `ui/README.md`). To build against a checkout of it
instead of the pinned release: `go work init . ../burrow` (ignored by git).

The database tests each work in a throwaway pair of schemas of
`tracker_test`, so they run in parallel and leave nothing behind. The
browser tests need, once, `cd e2e && npm install && npx playwright install
chromium firefox`. Each browser gets a tracker of its own with a schema of
its own in `tracker_e2e` (`tracker`, `tracker_firefox`), filled with the
demo data; map tiles are answered by the tests themselves, so nothing is
fetched from the internet. One spec runs the web UI under `/tracker/` behind
a stand-in for the portal, to catch any address that is not relative.

`make rehearse` (`deploy/rehearse.sh`) does everything `deploy/` does to a
machine that runs tracker 0.1.0, as root in a throwaway namespace (Burrow's
rehearsal harness), checking each step: 0.1.0 installed and filled through
its API; the installer refusing without Burrow; a file that cannot be
imported (0.1.0 serves again, nothing changed); the move, with every answer
of the phones' API compared before and after; a second run; the way back to
0.1.0 and forward again; the purge. It touches nothing on this machine: it
needs the burrow checkout beside this one (`../burrow` or `BURROW_REPO`),
unprivileged user namespaces, PostgreSQL's binaries and the `v0.1.0` tag,
and uses ports 28447 and 28182 on 127.0.0.1.

A quick manual check against a dev server:

    curl -X PUT localhost:8081/api/entities/phone-1 -d '{"name":"Evan"}'
    curl -X POST localhost:8081/api/entities/phone-1/fixes -d '[{"lat":45.5,"lon":-73.6}]'
    curl localhost:8081/api/entities
