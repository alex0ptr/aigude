package database

import "fmt"

// SigningKey returns the 32-byte key that signs the Sign-in Cookie.
func (d *Database) SigningKey() ([]byte, error) {
	var key []byte
	if err := d.db.QueryRow(`SELECT signing_key FROM signing_keys WHERE signing_key_id = 1`).Scan(&key); err != nil {
		return nil, fmt.Errorf("read signing key: %w", err)
	}
	return key, nil
}
