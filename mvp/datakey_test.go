package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ConnectChats/ConnectChats/go/seal"
)

const testSecret = "a-test-secret-of-enough-length"

func TestDataKeyRoundTrip(t *testing.T) {
	pub, wrapped, err := newDataKey(testSecret, ownerID)
	if err != nil {
		t.Fatal(err)
	}
	priv, err := unwrapDataKey(testSecret, ownerID, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	eph, key, err := seal.NewEpoch(pub)
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := key.Seal(seal.MessageAAD("tg:1", "2"), "hello")
	again, err := seal.OpenEpoch(priv, pub, eph)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := again.Open(seal.MessageAAD("tg:1", "2"), sealed); err != nil || got != "hello" {
		t.Fatalf("opened %q, %v", got, err)
	}
	if _, err := unwrapDataKey("another-secret-of-enough-length", ownerID, wrapped); err == nil {
		t.Fatal("opened with another secret")
	}
	if _, err := unwrapDataKey(testSecret, "someone-else", wrapped); err == nil {
		t.Fatal("opened for another account")
	}
	if _, _, err := newDataKey("short", ownerID); err == nil {
		t.Fatal("took a short secret")
	}
}

// The wrapped key has the format of worker/server-key.ts: the Worker opens what this side wrapped.
func TestDataKeyAgainstWorker(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	script, _ := filepath.Abs("testdata/serverkey.mjs")
	pub, wrapped, err := newDataKey(testSecret, ownerID)
	if err != nil {
		t.Fatal(err)
	}
	in, _ := json.Marshal(map[string]string{"secret": testSecret, "userId": ownerID, "wrapped": wrapped})
	cmd := exec.Command(node, "--experimental-strip-types", "--no-warnings", script, string(in))
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	var res struct {
		PublicKey *string `json:"publicKey"`
	}
	if err := json.Unmarshal(out, &res); err != nil || res.PublicKey == nil || *res.PublicKey != pub {
		t.Fatalf("worker gave %s, want public key %s", out, pub)
	}
}
