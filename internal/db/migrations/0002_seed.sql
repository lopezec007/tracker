-- Seed data: what a new installation starts with.
--
-- server_id: the UUID that identifies this tracker to the phones (see
-- Settings in 0001_schema.sql). Made here, once; `tracker import-sqlite`
-- replaces it with the one the SQLite file had, so that the phones set up
-- with that installation still know their server.

INSERT INTO Settings (Name, Value) VALUES ('server_id', gen_random_uuid()::text);
