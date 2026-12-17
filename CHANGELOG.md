# Changelog

What each release changed and fixed, newest first. Burrow's Updates page
shows these entries when a release is installed, so every release adds its
own: a `## X.Y.Z (date)` line, then `### Changed` and `### Fixed` with one
plain line per bullet.

## 0.3.1 (2026-12-16)

### Changed
- Tracker is built on Burrow 0.7.1: its title bar is the fixed frame above the page that every app now has, and only the page under it scrolls.
- A page's controls sit beside the page links when they fit on one line, and otherwise get a line of their own; the Map and History pages take exactly the room that leaves.
- Page Up, Page Down, Home, End, Space and the arrow keys scroll the page wherever the focus is.

## 0.3.0 (2026-12-03)

### Changed
- The Android app signs in through the Burrow app on the phone: choose "Connect with Burrow" in its setup, and there is no address to type. This needs Burrow 0.6.0 or later, the Burrow app, and Tracker's Android app 0.2.0.
- A phone connected that way reports through the portal, over HTTPS, as its Burrow user. Its entity becomes that user's, unless the Data page already says whose it is.
- A phone that is signed out, in Burrow or from the portal's Devices page, stops sending and keeps its fixes until it is signed in again.
- The phones' own port (8081, no login) stays open for phones not yet connected. Once none is left, TRACKER_ADDR=off in /etc/tracker/tracker.env closes it.
- A phone set up with the old address goes on working as it is until its app is updated and connected with Burrow; fixes still queued on it are kept.

## 0.2.0 (2026-12-03)

### Changed
- Tracker has a web UI and is an app in Burrow: log in to the portal and open Tracker.
- The Map page shows where everyone is now on an OpenStreetMap map, updated every half minute.
- The History page shows where one entity has been, on the map and as a table, for any range of days or for all time.
- Fixes can be deleted: the ones ticked in the table or boxed on the map, everything before a day or between two days, all of an entity's history, or an entity itself.
- The data now lives in Burrow's PostgreSQL database, in a schema of its own, and is backed up with it. Burrow 0.5.0 or later must be installed first.
- An existing installation is moved once with deploy/migrate-to-burrow.sh: every entity and fix comes along, and the phones still recognise the server.
- An entity can have an owner, one of Burrow's users, chosen on the Data page; the Map page's details show it.
- Times are kept to the second, positions to seven decimal places of a degree and other measurements to two.
- The phones' API is otherwise unchanged and cannot delete anything; the Android app needs no update.
