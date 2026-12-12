-- A removed room: gone for everyone until it is restored or, once the
-- operator's restore period has passed since removed_at, wiped. Everything of
-- it stays meanwhile: messages, attachments, and for a private room its room
-- access, room link, blocks and room guests.
--
-- A removed ordinary room gives its name up, so another room may take it at
-- once: its rooms.name becomes 'removed ' followed by its ID, longer than any
-- name may be, and name keeps the name it had, to restore it under. A private
-- room keeps its name in private_rooms, so name is NULL for one.
--
-- wiped_at is set once the wipe of a removed ordinary room has begun, as
-- private_rooms.wiped_at is for a private room. Times are Unix seconds.
CREATE TABLE removed_rooms (
	room_id    TEXT    NOT NULL PRIMARY KEY REFERENCES rooms (id),
	name       TEXT,
	removed_at INTEGER NOT NULL,
	wiped_at   INTEGER CHECK (wiped_at IS NULL OR wiped_at >= removed_at)
) STRICT, WITHOUT ROWID;
