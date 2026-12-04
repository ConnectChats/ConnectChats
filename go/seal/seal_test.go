package seal

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	user, _ := ecdh.X25519().GenerateKey(rand.Reader)
	pub := b64.EncodeToString(user.PublicKey().Bytes())
	eph, key, err := NewEpoch(pub)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := key.Seal(MessageAAD("c", "e"), "привет 👋")
	if err != nil {
		t.Fatal(err)
	}
	again, err := OpenEpoch(user.Bytes(), pub, eph)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := again.Open(MessageAAD("c", "e"), sealed); err != nil || got != "привет 👋" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := again.Open(MessageAAD("c", "other"), sealed); err == nil {
		t.Fatal("opened under another row's aad")
	}
}

// What Go seals, core/crypto.ts opens, and the other way round. Needs node; skipped without it.
func TestAgainstCore(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	script, _ := filepath.Abs("testdata/cross.mjs")
	if _, err := os.Stat(script); err != nil {
		t.Skip("testdata/cross.mjs not found")
	}
	run := func(in any) map[string]string {
		t.Helper()
		body, _ := json.Marshal(in)
		cmd := exec.Command(node, "--experimental-strip-types", "--no-warnings", script, string(body))
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("node: %v", err)
		}
		var res map[string]string
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatalf("node said %q", out)
		}
		return res
	}

	keys := run(map[string]string{"op": "keys"})
	aad, text := MessageAAD("chat-1", "$evt:cc"), "Go → TS: «héllo» 🙂"

	// Go seals, TypeScript opens.
	eph, key, err := NewEpoch(keys["publicKey"])
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := key.Seal(aad, text)
	opened := run(map[string]string{"op": "open", "dataKey": keys["dataKey"], "publicKey": keys["publicKey"], "ephPublic": eph, "aad": aad, "d": sealed})
	if opened["text"] != text {
		t.Fatalf("core opened %q", opened["text"])
	}

	// TypeScript seals, Go opens.
	made := run(map[string]string{"op": "seal", "publicKey": keys["publicKey"], "aad": aad, "text": text})
	raw, _ := b64.DecodeString(keys["privateRaw"])
	back, err := OpenEpoch(raw, keys["publicKey"], made["ephPublic"])
	if err != nil {
		t.Fatal(err)
	}
	if got, err := back.Open(aad, made["d"]); err != nil || got != text {
		t.Fatalf("got %q, %v", got, err)
	}
}
