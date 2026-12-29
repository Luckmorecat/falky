-- Person-level settings that follow an identity to every device. The body is
-- the contract's PreferenceValues as JSON, validated before it is stored.
CREATE TABLE preferences (
    identity_id TEXT NOT NULL PRIMARY KEY REFERENCES identities(id),
    body        TEXT NOT NULL CHECK (json_valid(body)),
    revision    INTEGER NOT NULL CHECK (revision > 0)
) STRICT;
