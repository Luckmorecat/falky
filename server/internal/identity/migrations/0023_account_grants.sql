-- What an account may do beyond its own rooms is a set of grants, one row per
-- account and grant name. The names are roles the server defines in code as
-- bundles of permissions; a name the code does not know gives nothing, so
-- the table does not restrict names. Only the operator grants or revokes admin
-- and overseer; admins also set private_rooms from the app.
CREATE TABLE account_grants (
    identity_id TEXT NOT NULL REFERENCES accounts(identity_id),
    name TEXT NOT NULL,
    granted_at INTEGER NOT NULL,
    PRIMARY KEY (identity_id, name)
) STRICT, WITHOUT ROWID;

-- Every admin flag and private room mark becomes a grant, disabled accounts'
-- included, so every account keeps exactly the powers it had. When they were
-- given is not known; the upgrade's time stands in.
INSERT INTO account_grants(identity_id, name, granted_at)
SELECT identity_id, 'admin', unixepoch() FROM accounts WHERE admin = 1;
INSERT INTO account_grants(identity_id, name, granted_at)
SELECT identity_id, 'private_rooms', unixepoch() FROM accounts WHERE private_rooms = 1;

ALTER TABLE accounts DROP COLUMN admin;
ALTER TABLE accounts DROP COLUMN private_rooms;
