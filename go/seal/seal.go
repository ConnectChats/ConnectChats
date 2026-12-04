// Package seal encrypts what ConnectChats stores for a user: message text, drafts, file names, transcripts
// and files. It is the Go half of crypto.ts in this repository: what this package seals, the Worker opens
// with the user's data key (worker/opener.ts), so every byte of the format must match.
//
// An epoch is an ephemeral X25519 pair. Its shared secret with the user's public key gives an AES-256-GCM
// key through HKDF-SHA256. The ephemeral public key is stored, the private half is dropped.
package seal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

const (
	epochInfo  = "connectchats/epoch/v1"
	nonceBytes = 12
)

var b64 = base64.RawURLEncoding

// Key seals text for one epoch of one user.
type Key struct {
	aead cipher.AEAD
}

// NewEpoch starts an epoch for a user. Store ephPublic; keep the key in memory only.
func NewEpoch(userPublicKey string) (ephPublic string, key *Key, err error) {
	userRaw, err := b64.DecodeString(userPublicKey)
	if err != nil {
		return "", nil, fmt.Errorf("user public key is not base64url: %w", err)
	}
	userPub, err := ecdh.X25519().NewPublicKey(userRaw)
	if err != nil {
		return "", nil, fmt.Errorf("user public key: %w", err)
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, err
	}
	secret, err := eph.ECDH(userPub)
	if err != nil {
		return "", nil, err
	}
	ephRaw := eph.PublicKey().Bytes()
	key, err = deriveKey(secret, ephRaw, userRaw)
	if err != nil {
		return "", nil, err
	}
	return b64.EncodeToString(ephRaw), key, nil
}

// OpenEpoch derives an epoch's key again from the user's private key (raw 32 bytes). Tests only: the
// backend never holds a data key.
func OpenEpoch(userPrivate []byte, userPublicKey, ephPublic string) (*Key, error) {
	priv, err := ecdh.X25519().NewPrivateKey(userPrivate)
	if err != nil {
		return nil, err
	}
	ephRaw, err := b64.DecodeString(ephPublic)
	if err != nil {
		return nil, err
	}
	ephPub, err := ecdh.X25519().NewPublicKey(ephRaw)
	if err != nil {
		return nil, err
	}
	userRaw, err := b64.DecodeString(userPublicKey)
	if err != nil {
		return nil, err
	}
	secret, err := priv.ECDH(ephPub)
	if err != nil {
		return nil, err
	}
	return deriveKey(secret, ephRaw, userRaw)
}

func deriveKey(secret, ephRaw, userRaw []byte) (*Key, error) {
	salt := make([]byte, 0, len(ephRaw)+len(userRaw))
	salt = append(salt, ephRaw...)
	salt = append(salt, userRaw...)
	raw, err := hkdf.Key(sha256.New, secret, salt, epochInfo, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Key{aead: aead}, nil
}

// Seal gives base64url(nonce || ciphertext || tag), the `d` of core/crypto.ts's Sealed.
func (k *Key) Seal(aad, text string) (string, error) {
	nonce := make([]byte, nonceBytes, nonceBytes+len(text)+k.aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return b64.EncodeToString(k.aead.Seal(nonce, nonce, []byte(text), []byte(aad))), nil
}

// Open is Seal's inverse. Tests only.
func (k *Key) Open(aad, sealed string) (string, error) {
	raw, err := b64.DecodeString(sealed)
	if err != nil {
		return "", err
	}
	if len(raw) < nonceBytes+k.aead.Overhead() {
		return "", fmt.Errorf("sealed text is too short")
	}
	plain, err := k.aead.Open(nil, raw[:nonceBytes], raw[nonceBytes:], []byte(aad))
	return string(plain), err
}

// MessageAAD binds a message's ciphertext to its row.
func MessageAAD(chatID, eventID string) string { return "msg:" + chatID + ":" + eventID }

// AttachmentAAD binds a file's ciphertext to its message and to which copy of it this is.
func AttachmentAAD(chatID, eventID, variant string) string {
	return "att:" + chatID + ":" + eventID + ":" + variant
}

// DraftAAD binds a draft's sealed text to its row.
func DraftAAD(draftID string) string { return "draft:" + draftID }

// TranscriptAAD binds a voice message's transcript to its message.
func TranscriptAAD(chatID, eventID string) string { return "vtx:" + chatID + ":" + eventID }
