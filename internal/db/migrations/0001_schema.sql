-- Tracker schema, version 1 (Tracker 0.2.0).
--
-- Until 0.2 the tracker kept its data in a SQLite file; this is the same
-- data in PostgreSQL, in a schema of its own ("tracker") of the database it
-- shares with the Burrow portal and the other apps. `tracker import-sqlite`
-- copies a 0.1.x file into it.
--
-- Naming is the suite's (Title_Case tables and columns; PK_/UN_/FK_/CK_/IX_
-- names). The identifiers are deliberately NOT double-quoted, so PostgreSQL
-- folds them to lower case in the catalogue: `SELECT Name FROM Entities` and
-- `select name from entities` are the same query, and psql's \d shows the
-- lower-case names. (Quoting them would make every query need the quotes.)
--
-- Nothing here names its schema: the file is applied with the schema first
-- in the search path (tracker for the service, a throwaway one in tests),
-- and everything lands there.
--
-- Column types: *_UTC columns are `timestamp(0)` holding UTC wall time, so
-- whole seconds; the API writes them as "2026-12-03T18:30:00Z". What is
-- measured is `numeric` with the places it is worth keeping: seven decimal
-- places of a degree for a position (about a centimetre), two for metres,
-- metres per second and degrees of heading. A value with more is rounded
-- when it is stored.
--
-- The users are the portal's (schema core, second in the search path, as
-- for every app): Entities.Owner_ID points at Core's Users. Whose an entity
-- is is information only: everyone who can log in to the portal sees every
-- entity and can delete any of it.


-- ---------------------------------------------------------------------------
-- Helper functions
-- ---------------------------------------------------------------------------

-- Current UTC wall time as timestamp(0) (the T-SQL GETUTCDATE()). It is the
-- time the transaction began, so every row one transaction stamps gets the
-- same value: the fixes of one batch share their Received_UTC.
CREATE FUNCTION UTC_Now() RETURNS timestamp(0)
    LANGUAGE sql STABLE
    RETURN (now() AT TIME ZONE 'UTC')::timestamp(0);


-- ---------------------------------------------------------------------------
-- Settings: facts about this installation
-- ---------------------------------------------------------------------------
-- One row per fact, by the name the application knows it by. The one there
-- is (0002_seed.sql): server_id, a UUID made once, which GET /api/version
-- reports so that a phone can tell this tracker from another machine at the
-- same address. It never changes; an installation moved here from a SQLite
-- file keeps the one it had.
CREATE TABLE Settings (
    ID    smallserial NOT NULL,
    Name  varchar(63) NOT NULL,
    Value text        NOT NULL,
    CONSTRAINT PK_Settings PRIMARY KEY (ID),
    CONSTRAINT UN_Settings UNIQUE (Name)
);


-- ---------------------------------------------------------------------------
-- Entities: whatever has a position
-- ---------------------------------------------------------------------------
-- A phone, or later an APRS station or an aircraft. Key is the identifier
-- its source gave it (a phone makes one up when it is set up) and is what
-- the API calls "id"; ID is only this database's, for Fixes to point at.
-- Source says what kind of thing reports it ('phone', 'aprs', 'adsb', ...:
-- whatever the client says, so it is no vocabulary table) and never changes.
-- Icon is the name of one of OsmAnd's icons and Color a "#rrggbb"; null is
-- the client's default for either.
--
-- Owner_ID is the user of the portal whose it is (Core's Users; a virtual
-- user, a household's "Joint", will do as well as a person). Null is
-- nobody's: a phone reports without logging in, so an entity belongs to
-- nobody until someone says in the web UI whose it is, and an APRS station
-- or an aircraft never does. As with the other apps' owners, the portal will
-- not delete a user who still owns an entity.
CREATE TABLE Entities (
    ID          serial       NOT NULL,
    Key         varchar(64)  NOT NULL,
    Name        varchar(64)  NOT NULL,
    Source      varchar(32)  NOT NULL,
    Icon        varchar(64),
    Color       char(7),
    Owner_ID    smallint,
    Created_UTC timestamp(0) NOT NULL DEFAULT UTC_Now(),
    Updated_UTC timestamp(0) NOT NULL DEFAULT UTC_Now(),     -- when the name, icon, colour or owner last changed
    CONSTRAINT PK_Entities PRIMARY KEY (ID),
    CONSTRAINT UN_Entities_Key UNIQUE (Key),
    CONSTRAINT FK_Entities_Owner_ID FOREIGN KEY (Owner_ID) REFERENCES Users (ID),
    CONSTRAINT CK_Entities_Key CHECK (Key ~ '^[A-Za-z0-9._-]{1,64}$'),
    CONSTRAINT CK_Entities_Name CHECK (Name <> ''),
    CONSTRAINT CK_Entities_Source CHECK (Source ~ '^[a-z0-9_-]{1,32}$'),
    CONSTRAINT CK_Entities_Icon CHECK (Icon ~ '^[a-z0-9_]{1,64}$'),
    CONSTRAINT CK_Entities_Color CHECK (Color ~ '^#[0-9a-f]{6}$')
);

-- A user's entities (and the portal's check, when a user is to be deleted).
CREATE INDEX IX_Entities_Owner_ID ON Entities (Owner_ID) WHERE Owner_ID IS NOT NULL;


-- ---------------------------------------------------------------------------
-- Fixes: one position report each
-- ---------------------------------------------------------------------------
-- The same columns for every source; what a source cannot provide is null
-- and its extras go in Metadata (a JSON object). Received_UTC is when the
-- server got the fix and is what history is ordered and filtered by (then
-- ID: a batch shares one receive time, and IDs grow in the order fixes
-- arrive); Device_UTC is when the device says it took it, by its own clock.
--
-- Nothing is ever pruned: a fix goes only when someone deletes it, or its
-- entity, in the web UI.
--
-- ID is a bigint: a phone on the move reports every few seconds, and other
-- sources will report more.
CREATE TABLE Fixes (
    ID              bigserial     NOT NULL,
    Entity_ID       int           NOT NULL,
    Received_UTC    timestamp(0)  NOT NULL DEFAULT UTC_Now(),
    Device_UTC      timestamp(0),
    Latitude        numeric(9,7)  NOT NULL,                 -- degrees, north positive
    Longitude       numeric(10,7) NOT NULL,                 -- degrees, east positive
    Accuracy_Meters numeric(9,2),                           -- how far off the device thinks it may be
    Altitude_Meters numeric(9,2),                           -- above the WGS 84 ellipsoid, as devices give it
    Speed_MPS       numeric(7,2),                           -- metres per second over the ground
    Heading_Degrees numeric(5,2),                           -- direction of travel, clockwise from true north
    Battery_Percent smallint,
    Metadata        jsonb,
    CONSTRAINT PK_Fixes PRIMARY KEY (ID),
    CONSTRAINT FK_Fixes_Entity_ID FOREIGN KEY (Entity_ID) REFERENCES Entities (ID),
    CONSTRAINT CK_Fixes_Latitude CHECK (Latitude BETWEEN -90 AND 90),
    CONSTRAINT CK_Fixes_Longitude CHECK (Longitude BETWEEN -180 AND 180),
    CONSTRAINT CK_Fixes_Accuracy_Meters CHECK (Accuracy_Meters >= 0),
    CONSTRAINT CK_Fixes_Speed_MPS CHECK (Speed_MPS >= 0),
    CONSTRAINT CK_Fixes_Heading_Degrees CHECK (Heading_Degrees BETWEEN 0 AND 360),
    CONSTRAINT CK_Fixes_Battery_Percent CHECK (Battery_Percent BETWEEN 0 AND 100),
    CONSTRAINT CK_Fixes_Metadata CHECK (jsonb_typeof(Metadata) = 'object')
);

-- An entity's history in order, its latest fix (the end of it), and the
-- foreign key's own lookups.
CREATE INDEX IX_Fixes_Entity_ID ON Fixes (Entity_ID, Received_UTC, ID);
