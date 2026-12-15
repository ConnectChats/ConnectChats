package main

// Connector credentials (the Telegram session, the Slack token) are stored sealed with a key derived from
// ENCRYPTION_SECRET, bound to their setting's name. WhatsApp's keys live in whatsmeow's own tables, unsealed:
// see README.md, "How the messages are kept".

import (
	"context"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

func (s *Store) SetSecret(ctx context.Context, key string, value []byte) error {
	if value == nil {
		return s.SetSetting(ctx, "secret:"+key, "")
	}
	sealed, err := sealSecret(s.aead, key, value)
	if err != nil {
		return err
	}
	return s.SetSetting(ctx, "secret:"+key, sealed)
}

// Secret gives a stored secret, or nil when there is none.
func (s *Store) Secret(ctx context.Context, key string) ([]byte, error) {
	stored, err := s.Setting(ctx, "secret:"+key)
	if err != nil || stored == "" {
		return nil, err
	}
	return openSecret(s.aead, key, stored)
}

func sealSecret(aead cipher.AEAD, key string, value []byte) (string, error) {
	nonce := make([]byte, 12, 12+len(value)+aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return b64.EncodeToString(aead.Seal(nonce, nonce, value, []byte("setting:"+key))), nil
}

func openSecret(aead cipher.AEAD, key, stored string) ([]byte, error) {
	blob, err := b64.DecodeString(stored)
	if err != nil {
		return nil, err
	}
	if len(blob) < 12+aead.Overhead() {
		return nil, errors.New("stored secret is too short")
	}
	return aead.Open(nil, blob[:12], blob[12:], []byte("setting:"+key))
}

// openStoreRotating opens the store. When the data key is still wrapped under previous (PREVIOUS_ENCRYPTION_SECRET),
// it first moves everything sealed under previous to secret.
func openStoreRotating(ctx context.Context, db *pgxpool.Pool, secret, previous string) (*Store, error) {
	store, err := OpenStore(ctx, db, secret)
	if previous == "" || !errors.Is(err, errWrongSecret) {
		if err == nil && previous != "" {
			slog.Info("PREVIOUS_ENCRYPTION_SECRET is not needed: everything opens with ENCRYPTION_SECRET; remove it")
		}
		return store, err
	}
	if err := rotateSecret(ctx, db, previous, secret); err != nil {
		return nil, err
	}
	slog.Info("moved the stored keys to the new ENCRYPTION_SECRET; PREVIOUS_ENCRYPTION_SECRET can be removed")
	return OpenStore(ctx, db, secret)
}

// rotateSecret moves what is sealed under the previous ENCRYPTION_SECRET to the current one: the wrapped data
// key and the connector credentials. The messages themselves are sealed to the data key, which stays the same,
// so they are not touched. It runs in one transaction: if anything fails, everything stays under previous.
func rotateSecret(ctx context.Context, db *pgxpool.Pool, previous, secret string) error {
	if len(previous) < 16 {
		return errors.New("PREVIOUS_ENCRYPTION_SECRET must be at least 16 characters")
	}
	oldAEAD, err := serverAEAD(previous)
	if err != nil {
		return err
	}
	newAEAD, err := serverAEAD(secret)
	if err != nil {
		return err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var wrapped string
	if err := tx.QueryRow(ctx, `select wrapped_data_key from users where user_id = $1 for update`, ownerID).Scan(&wrapped); err != nil {
		return err
	}
	if _, err := unwrapDataKey(secret, ownerID, wrapped); err == nil {
		return nil // another instance moved it first
	}
	raw, err := unwrapDataKey(previous, ownerID, wrapped)
	if err != nil {
		return errors.New("the data key opens with neither ENCRYPTION_SECRET nor PREVIOUS_ENCRYPTION_SECRET")
	}
	priv, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return err
	}
	if wrapped, err = wrapDataKey(secret, ownerID, priv); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `update users set wrapped_data_key = $2 where user_id = $1`, ownerID, wrapped); err != nil {
		return err
	}

	rows, err := tx.Query(ctx, `select key, value from settings where key like 'secret:%' and value <> ''`)
	if err != nil {
		return err
	}
	resealed := map[string]string{}
	for rows.Next() {
		var setting, stored string
		if err := rows.Scan(&setting, &stored); err != nil {
			rows.Close()
			return err
		}
		key := strings.TrimPrefix(setting, "secret:")
		value, err := openSecret(oldAEAD, key, stored)
		if err != nil {
			rows.Close()
			return errors.New("stored secret " + key + " does not open with PREVIOUS_ENCRYPTION_SECRET")
		}
		if resealed[setting], err = sealSecret(newAEAD, key, value); err != nil {
			rows.Close()
			return err
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for setting, sealed := range resealed {
		if _, err := tx.Exec(ctx, `update settings set value = $2 where key = $1`, setting, sealed); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
