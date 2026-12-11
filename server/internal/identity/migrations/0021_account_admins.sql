-- An admin account may manage the server from inside the app. Only the
-- operator grants or revokes the flag, so every existing account starts
-- without it.
ALTER TABLE accounts ADD COLUMN admin INTEGER NOT NULL DEFAULT 0 CHECK(admin IN (0,1));
