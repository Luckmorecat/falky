-- A private room is a row of rooms like any room, so its messages,
-- attachments and voice reference it as theirs do, plus its row here.
-- rooms.name is UNIQUE as written, while private room names need not be
-- unique, and rebuilding rooms would rewrite the parent of messages and
-- attachments; so a private room's rooms.name is 'private ' followed by its
-- ID, longer than any name may be and so never an ordinary room's name, and
-- its name is private_rooms.name.
--
-- The room link's secret is kept as is so its room creator can read the link
-- again; link_hash, its SHA-256, is what entry looks it up by. Times are Unix
-- seconds; last_used_at is when the room was last used.
CREATE TABLE private_rooms (
	room_id      TEXT    NOT NULL PRIMARY KEY REFERENCES rooms (id),
	name         TEXT    NOT NULL,
	creator_id   TEXT    NOT NULL,
	link_secret  TEXT    NOT NULL,
	link_hash    BLOB    NOT NULL UNIQUE CHECK (length(link_hash) = 32),
	created_at   INTEGER NOT NULL,
	last_used_at INTEGER NOT NULL CHECK (last_used_at >= created_at)
) STRICT;

CREATE INDEX private_rooms_by_creator ON private_rooms (creator_id);

-- Room access: an identity's lasting permission to see and enter one private
-- room. Identities are not referenced, as messages do not reference their
-- authors, so removing an identity does not depend on rooms.
CREATE TABLE room_access (
	identity_id TEXT    NOT NULL,
	room_id     TEXT    NOT NULL REFERENCES private_rooms (room_id),
	granted_at  INTEGER NOT NULL,
	PRIMARY KEY (identity_id, room_id)
) STRICT, WITHOUT ROWID;

CREATE INDEX room_access_by_room ON room_access (room_id);
