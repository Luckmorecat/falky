-- When a request was denied or cancelled, so history can tell an expired
-- request from a withdrawn one. NULL for requests that ended before it.
ALTER TABLE account_signin_requests ADD COLUMN ended_at INTEGER;
