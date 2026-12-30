package database

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTheSigningKeyMigrationCreatesOneKeyForAFreshDatabase(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	require.NoError(t, err)

	key, err := db.SigningKey()
	require.NoError(t, err)
	assert.Len(t, key, 32)
	assert.NotEqual(t, make([]byte, 32), key)
	var rows int
	require.NoError(t, db.db.QueryRow(`SELECT COUNT(*) FROM signing_keys`).Scan(&rows))
	assert.Equal(t, 1, rows)
	_, err = db.db.Exec(`INSERT INTO signing_keys (signing_key_id, signing_key) VALUES (2, randomblob(32))`)
	assert.Error(t, err, "the table holds one row")

	require.NoError(t, db.Close())
	reopened, err := Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = reopened.Close() })
	kept, err := reopened.SigningKey()
	require.NoError(t, err)
	assert.Equal(t, key, kept, "the key is read from the database and stays across reopening")
}

func TestTheSigningKeyMigrationRunsOnAnExistingDatabaseAndKeepsItsData(t *testing.T) {
	dir := t.TempDir()
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(dir, fileName))
	require.NoError(t, err)
	earlier := fstest.MapFS{}
	for _, name := range []string{"00001_create_episodes.sql", "00002_episode_listened.sql"} {
		content, err := fs.ReadFile(migrationsFS, "migrations/"+name)
		require.NoError(t, err)
		earlier[name] = &fstest.MapFile{Data: content}
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, raw, earlier)
	require.NoError(t, err)
	_, err = provider.Up(context.Background())
	require.NoError(t, err)
	_, err = raw.Exec(`INSERT INTO episodes (user_id, cast_profile_id, created_at, title) VALUES ('alex', 'morning', 1, 'Old episode')`)
	require.NoError(t, err)
	require.NoError(t, raw.Close())

	db, err := Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	key, err := db.SigningKey()
	require.NoError(t, err)
	assert.Len(t, key, 32)
	var signingKeys, episodes int
	require.NoError(t, db.db.QueryRow(`SELECT COUNT(*) FROM signing_keys`).Scan(&signingKeys))
	require.NoError(t, db.db.QueryRow(`SELECT COUNT(*) FROM episodes WHERE title = 'Old episode'`).Scan(&episodes))
	assert.Equal(t, 1, signingKeys)
	assert.Equal(t, 1, episodes, "existing data stays")
}
