-- A guest session's server access is bound to the access link generation in
-- access_generation. NULL there marks a room guest's session: it gives no
-- server access, only room access, so replacing the access link leaves it
-- valid. Account sessions keep NULL. generation stays what the session was
-- issued under and never changes, so live and voice snapshots of a session
-- stay valid when a room guest opens the access link and gains server access.
-- Existing guest sessions keep exactly the access they have.
ALTER TABLE sessions ADD COLUMN access_generation INTEGER
	CHECK (access_generation IS NULL OR access_generation > 0 AND account_id IS NULL);
UPDATE sessions SET access_generation = generation WHERE account_id IS NULL;

-- The operator's mark on an account that may create private rooms.
ALTER TABLE accounts ADD COLUMN private_rooms INTEGER NOT NULL DEFAULT 0
	CHECK (private_rooms IN (0, 1));
