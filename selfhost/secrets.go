package main

// Connector credentials (the Telegram session, the Slack token) are stored sealed with a key derived from
// ENCRYPTION_SECRET, bound to their setting's name. WhatsApp's keys live in whatsmeow's own tables, unsealed:
// see README.md, "How the messages are kept".

import (
	"context"
	"crypto/rand"
	"errors"
)

func (s *Store) SetSecret(ctx context.Context, key string, value []byte) error {
	if value == nil {
		return s.SetSetting(ctx, "secret:"+key, "")
	}
	nonce := make([]byte, 12, 12+len(value)+s.aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	return s.SetSetting(ctx, "secret:"+key, b64.EncodeToString(s.aead.Seal(nonce, nonce, value, []byte("setting:"+key))))
}

// Secret gives a stored secret, or nil when there is none.
func (s *Store) Secret(ctx context.Context, key string) ([]byte, error) {
	stored, err := s.Setting(ctx, "secret:"+key)
	if err != nil || stored == "" {
		return nil, err
	}
	blob, err := b64.DecodeString(stored)
	if err != nil {
		return nil, err
	}
	if len(blob) < 12+s.aead.Overhead() {
		return nil, errors.New("stored secret is too short")
	}
	return s.aead.Open(nil, blob[:12], blob[12:], []byte("setting:"+key))
}
