-- The browser that asked for each connection and when, so a person can tell
-- their connections apart. Older grants show an unknown device.
ALTER TABLE voice_grants ADD COLUMN user_agent TEXT NOT NULL DEFAULT '';
-- UTC Unix nanoseconds, like disconnected_since.
ALTER TABLE voice_grants ADD COLUMN created_at INTEGER;
