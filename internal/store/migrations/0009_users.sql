-- Users: every token belongs to one; items, collections
-- and uploads belong to their token's user. Everything there was so far
-- goes to the initial user, whose tokens keep working as they are.
CREATE TABLE users (
    id          INTEGER PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    quota_bytes INTEGER,                 -- NULL = unlimited
    created_at  INTEGER NOT NULL,
    disabled_at INTEGER                  -- set: none of its tokens work
);
INSERT INTO users (id, name, created_at)
  VALUES (1, 'owner', COALESCE((SELECT MIN(created_at) FROM tokens), CAST(strftime('%s', 'now') AS INTEGER)));
-- Nullable because SQLite cannot add a NOT NULL foreign key to a table with
-- rows; a token without a user does not authenticate.
ALTER TABLE tokens ADD COLUMN user_id INTEGER REFERENCES users(id);
UPDATE tokens SET user_id = 1;
CREATE INDEX tokens_user_id ON tokens(user_id);
