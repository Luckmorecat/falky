-- The browser a session signed in from, for the owner's list of sessions.
-- Existing sessions predate it and show an unknown device.
ALTER TABLE sessions ADD COLUMN user_agent TEXT NOT NULL DEFAULT '' CHECK (length(user_agent) <= 256);
-- Unix seconds of the latest request, written at most every few minutes.
ALTER TABLE sessions ADD COLUMN last_active_at INTEGER;
