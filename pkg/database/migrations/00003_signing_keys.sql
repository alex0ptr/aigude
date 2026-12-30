-- +goose Up
-- The one Signing Key of the service, which signs the Sign-in Cookie. The single row holds a 32-byte key. It is
-- generated when the migration runs and stays: replacing it invalidates every Sign-in Cookie.
CREATE TABLE signing_keys (
    signing_key_id INTEGER PRIMARY KEY CHECK (signing_key_id = 1),
    signing_key    BLOB    NOT NULL CHECK (length(signing_key) = 32)
);
INSERT INTO signing_keys (signing_key_id, signing_key) VALUES (1, randomblob(32));

-- +goose Down
DROP TABLE signing_keys;
