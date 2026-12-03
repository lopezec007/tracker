# Changelog

What each release changed and fixed, newest first. Burrow's Updates page
shows these entries when a release is installed, so every release adds its
own: a `## X.Y.Z (date)` line, then `### Changed
- Tracker has a web UI and is an app in Burrow: log in to the portal and open Tracker.
- The Map page shows where everyone is now on an OpenStreetMap map, updated every half minute.
- The History page shows where one entity has been, on the map and as a table, for any range of days or for all time.
- Fixes can be deleted: the ones ticked in the table or boxed on the map, everything before a day or between two days, all of an entity's history, or an entity itself.
- The data now lives in Burrow's PostgreSQL database, in a schema of its own, and is backed up with it. Burrow 0.5.0 or later must be installed first.
- An existing installation is moved once with deploy/migrate-to-burrow.sh: every entity and fix comes along, and the phones still recognise the server.
- An entity can have an owner, one of Burrow's users, chosen on the Data page; the Map page's details show it.
- Times are kept to the second, positions to seven decimal places of a degree and other measurements to two.
- The phones' API is otherwise unchanged and cannot delete anything; the Android app needs no update.
