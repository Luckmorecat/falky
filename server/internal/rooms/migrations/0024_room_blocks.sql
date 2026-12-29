-- A block: an identity whose room access to a private room was removed, and
-- which the room's link no longer admits until it is allowed again. Blocks
-- belong to the room: they outlast a replaced room link and go with the room
-- when it is wiped. Identities are not referenced, as room_access does not
-- reference them; the block of an identity removed later is left unlisted
-- until its room is wiped. blocked_at is in Unix seconds.
CREATE TABLE room_blocks (
	room_id     TEXT    NOT NULL REFERENCES private_rooms (room_id),
	identity_id TEXT    NOT NULL,
	blocked_at  INTEGER NOT NULL,
	PRIMARY KEY (room_id, identity_id)
) STRICT, WITHOUT ROWID;
