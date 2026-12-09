package main

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ConnectChats/ConnectChats/go/seal"
)

// Whatever is stored in place of a wrapped data key, unwrapping fails cleanly and never panics.
func FuzzUnwrapDataKey(f *testing.F) {
	// Seeds shaped like a wrapped key. The key itself differs in every fuzzing process, so none is a valid one.
	_, wrapped, _ := newDataKey(testSecret, ownerID)
	f.Add(wrapped[:len(wrapped)-4] + "AAAA")
	f.Add(wrapped[:30])
	f.Add("")
	f.Add("not base64!")
	f.Fuzz(func(t *testing.T, s string) {
		if _, err := unwrapDataKey(testSecret, ownerID, s); err == nil {
			t.Fatalf("unwrapped %q", s)
		}
	})
}

// A stored ciphertext that was tampered with does not open.
func FuzzOpenSealed(f *testing.F) {
	pub, wrapped, _ := newDataKey(testSecret, ownerID)
	priv, _ := unwrapDataKey(testSecret, ownerID, wrapped)
	eph, key, _ := seal.NewEpoch(pub)
	again, _ := seal.OpenEpoch(priv, pub, eph)
	sealed, _ := key.Seal(seal.MessageAAD("tg:1", "2"), "hello")
	f.Add(sealed)
	f.Add("")
	f.Fuzz(func(t *testing.T, s string) {
		got, err := again.Open(seal.MessageAAD("tg:1", "2"), s)
		if err == nil && s != sealed && got != "hello" {
			t.Fatalf("%q opened to %q", s, got)
		}
	})
}

// Slack's markup and timestamps come from the network: turning them into text never panics.
func FuzzSlackText(f *testing.F) {
	s := NewSlack(nil)
	s.users = map[string]string{"U1": "Anna"}
	for _, seed := range []string{"hi <@U1>", "<https://x.io|x>", "<!here> &amp; <", "1765000000.000123", ".", "<@|>"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out := s.slackText(in)
		if utf8.ValidString(in) && !utf8.ValidString(out) {
			t.Fatalf("invalid text from %q", in)
		}
		if strings.ContainsAny(out, "<>") && !strings.ContainsAny(in, "&") {
			t.Fatalf("markup left in %q", out)
		}
		_ = tsTime(in)
		_ = tsAfter(in, "1765000000.000001")
	})
}
