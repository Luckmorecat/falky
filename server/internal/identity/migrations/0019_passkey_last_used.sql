-- Unix seconds of the latest sign-in or verification with the passkey.
ALTER TABLE passkeys ADD COLUMN last_used_at INTEGER;
UPDATE passkeys SET last_used_at = (
    SELECT max(authenticated_at) FROM session_authentications
    WHERE passkey_credential_id = passkeys.credential_id);
