package seal

// Cross-language vector: these fixed keys and the sealed blob are asserted in
// the TypeScript test (tests/crosslang.test.mts) to prove go/seal and crypto.ts
// derive the same epoch key and use the same wire format.

import (
	"crypto/ecdh"
	"encoding/base64"
	"encoding/hex"
	"testing"
)

func fixedKey(seed byte) []byte {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = seed + byte(i)
	}
	return raw
}

func TestCrossLangVector(t *testing.T) {
	b64 := base64.RawURLEncoding

	userRaw := fixedKey(1)
	userPriv, err := ecdh.X25519().NewPrivateKey(userRaw)
	if err != nil {
		t.Fatal(err)
	}
	userPub := userPriv.PublicKey().Bytes()

	ephRaw := fixedKey(101)
	ephPriv, err := ecdh.X25519().NewPrivateKey(ephRaw)
	if err != nil {
		t.Fatal(err)
	}
	ephPub := ephPriv.PublicKey().Bytes()

	key, err := OpenEpoch(userRaw, b64.EncodeToString(userPub), b64.EncodeToString(ephPub))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := key.Seal("msg:test:1", "hello bridge")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := key.Open("msg:test:1", sealed)
	if err != nil || plain != "hello bridge" {
		t.Fatalf("round trip failed: %v %q", err, plain)
	}

	t.Logf("USER_PRIV_HEX=%s", hex.EncodeToString(userRaw))
	t.Logf("USER_PUB_B64=%s", b64.EncodeToString(userPub))
	t.Logf("EPH_PUB_B64=%s", b64.EncodeToString(ephPub))
	t.Logf("SEALED_B64=%s", sealed)
}
