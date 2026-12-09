-- wiped_at is set, in Unix seconds, once a private room's wipe has begun: from
-- then on no identity has room access to it and its room link admits no one,
-- so it is gone for everyone. Its messages, attachments and rows are removed
-- after that, and a wipe that stopped part-way is finished by running it again.
ALTER TABLE private_rooms ADD COLUMN wiped_at INTEGER CHECK (wiped_at IS NULL OR wiped_at >= created_at);
