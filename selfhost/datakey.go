package main

// The instance's data key: an X25519 private key that opens what go/seal sealed. An instance you deploy
// yourself has no passkey, so it keeps the data key the way the service keeps it for accounts without one
// (worker/server-key.ts): wrapped with AES-256-GCM under a key derived from ENCRYPTION_SECRET, bound to the
// account id. The format is the same byte for byte: nonce(12) || ciphertext, base64url, of the key's PKCS#8.
//
// What this means: whoever holds both ENCRYPTION_SECRET and the database can read the stored messages.
// A copied database or a lost backup alone opens nothing.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
)

const serverKeyInfo = "connectchats/server-key/v1"

var b64 = base64.RawURLEncoding

var errWrongSecret = errors.New("the data key does not open with this ENCRYPTION_SECRET: if you changed it, set PREVIOUS_ENCRYPTION_SECRET to the one before")

func serverAEAD(secret string) (cipher.AEAD, error) {
	if len(secret) < 16 {
		return nil, errors.New("ENCRYPTION_SECRET must be at least 16 characters")
	}
	raw, err := hkdf.Key(sha256.New, []byte(secret), nil, serverKeyInfo, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func serverKeyAAD(userID string) []byte { return []byte("server-key:" + userID) }

// newDataKey makes a data key and gives its public half (base64url raw) and the wrapped private half.
func newDataKey(secret, userID string) (publicKey, wrapped string, err error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	if wrapped, err = wrapDataKey(secret, userID, priv); err != nil {
		return "", "", err
	}
	return b64.EncodeToString(priv.PublicKey().Bytes()), wrapped, nil
}

// wrapDataKey wraps a data key's private half under a key derived from secret.
func wrapDataKey(secret, userID string, priv *ecdh.PrivateKey) (string, error) {
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", err
	}
	aead, err := serverAEAD(secret)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, 12, 12+len(pkcs8)+aead.Overhead())
	if _, err = rand.Read(nonce); err != nil {
		return "", err
	}
	return b64.EncodeToString(aead.Seal(nonce, nonce, pkcs8, serverKeyAAD(userID))), nil
}

// unwrapDataKey opens what newDataKey wrapped, giving the raw 32-byte private key that seal.OpenEpoch takes.
func unwrapDataKey(secret, userID, wrapped string) ([]byte, error) {
	blob, err := b64.DecodeString(wrapped)
	if err != nil {
		return nil, err
	}
	aead, err := serverAEAD(secret)
	if err != nil {
		return nil, err
	}
	if len(blob) < 12+aead.Overhead() {
		return nil, errors.New("wrapped data key is too short")
	}
	pkcs8, err := aead.Open(nil, blob[:12], blob[12:], serverKeyAAD(userID))
	if err != nil {
		return nil, errWrongSecret
	}
	parsed, err := x509.ParsePKCS8PrivateKey(pkcs8)
	if err != nil {
		return nil, err
	}
	priv, ok := parsed.(*ecdh.PrivateKey)
	if !ok || priv.Curve() != ecdh.X25519() {
		return nil, fmt.Errorf("data key is %T, not X25519", parsed)
	}
	return priv.Bytes(), nil
}
