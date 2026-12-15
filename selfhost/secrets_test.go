package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestCheckSecrets(t *testing.T) {
	const good = "a-long-random-value-0123456789"
	for _, c := range []struct {
		secret, token string
		ok            bool
	}{
		{good, good + "x", true},
		{"short", good, false},
		{good, "short", false},
		{"replace-with-a-long-random-secret", good, false},
		{good, "replace-with-a-long-random-token", false},
		{"REPLACE-WITH-A-LONG-RANDOM-SECRET", good, false},
		{"replace-with-a-long-random-token", good, false},
		{good, "replace-with-a-long-random-secret", false},
	} {
		if err := checkSecrets(c.secret, c.token); (err == nil) != c.ok {
			t.Errorf("checkSecrets(%q, %q) = %v", c.secret, c.token, err)
		}
	}
}

// Changing ENCRYPTION_SECRET with PREVIOUS_ENCRYPTION_SECRET set keeps the messages and connector credentials.
func TestRotateSecret(t *testing.T) {
	db, ctx := testDB(t), context.Background()
	const next = "the-next-secret-of-enough-length"
	store, err := OpenStore(ctx, db, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	if err := store.Save(ctx, Incoming{Network: "telegram", ChatID: "tg:-1", ChatTitle: "Trip", ChatKind: "group", EventID: "1", Sender: "Sophie", SentAt: at, Text: "see you"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSecret(ctx, "k", []byte("xoxp-1")); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSecret(ctx, "cleared", nil); err != nil {
		t.Fatal(err)
	}

	// The new secret alone does not open, and a wrong previous one moves nothing.
	if _, err := openStoreRotating(ctx, db, next, ""); !errors.Is(err, errWrongSecret) {
		t.Fatalf("opened with the new secret alone: %v", err)
	}
	if _, err := openStoreRotating(ctx, db, next, "not-the-secret-of-enough-length"); err == nil {
		t.Fatal("rotated from a wrong previous secret")
	}
	if _, err := OpenStore(ctx, db, testSecret); err != nil {
		t.Fatalf("a failed rotation changed what is stored: %v", err)
	}

	// With the previous secret, everything moves to the new one.
	if store, err = openStoreRotating(ctx, db, next, testSecret); err != nil {
		t.Fatal(err)
	}
	if msgs, err := store.Messages(ctx, "tg:-1", nil, 10); err != nil || len(msgs) != 1 || msgs[0].Text != "see you" {
		t.Fatalf("messages %+v, %v", msgs, err)
	}
	if got, err := store.Secret(ctx, "k"); err != nil || string(got) != "xoxp-1" {
		t.Fatalf("secret %q, %v", got, err)
	}
	if _, err := OpenStore(ctx, db, testSecret); !errors.Is(err, errWrongSecret) {
		t.Fatalf("the old secret still opens: %v", err)
	}
	if _, err := OpenStore(ctx, db, next); err != nil {
		t.Fatal(err)
	}
	// Leaving PREVIOUS_ENCRYPTION_SECRET set changes nothing on the next start.
	if store, err = openStoreRotating(ctx, db, next, testSecret); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Secret(ctx, "k"); err != nil || string(got) != "xoxp-1" {
		t.Fatalf("secret after a second start %q, %v", got, err)
	}
}
