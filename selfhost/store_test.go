package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// testDB gives a clean database from TEST_DATABASE_URL, or skips: CI starts a Postgres service for it.
func testDatabaseURL() string { return os.Getenv("TEST_DATABASE_URL") }

func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := testDatabaseURL()
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `do $$ declare s text; begin
		for s in select schema_name from information_schema.schemata where schema_name like 'bridge\_%' loop execute 'drop schema ' || s || ' cascade'; end loop;
	end $$; drop schema public cascade; create schema public`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func TestStoreSealsAndOpens(t *testing.T) {
	db, ctx := testDB(t), context.Background()
	store, err := OpenStore(ctx, db, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	for i, text := range []string{"Meet at Café Lumen", "by the window", "see you"} {
		m := Incoming{Network: "telegram", ChatID: "tg:-1", ChatTitle: "Trip", ChatKind: "group", EventID: string(rune('1' + i)), Sender: "Sophie", SentAt: at.Add(time.Duration(i) * time.Minute), Text: text}
		if err := store.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	// Nothing in the database is the text.
	var leaked bool
	if err := db.QueryRow(ctx, `select exists (select 1 from messages where body like '%Lumen%')`).Scan(&leaked); err != nil || leaked {
		t.Fatalf("plain text stored: %v %v", leaked, err)
	}
	// An edit replaces the text.
	edited := at.Add(time.Hour)
	if err := store.Save(ctx, Incoming{Network: "telegram", ChatID: "tg:-1", ChatTitle: "Trip", ChatKind: "group", EventID: "2", Sender: "Sophie", SentAt: at.Add(time.Minute), EditedAt: &edited, Text: "by the door"}); err != nil {
		t.Fatal(err)
	}

	// A restart opens with the stored data key.
	store, err = OpenStore(ctx, db, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := store.Messages(ctx, "tg:-1", nil, 10)
	if err != nil || len(msgs) != 3 || msgs[0].Text != "see you" || msgs[1].Text != "by the door" || msgs[1].EditedAt == nil {
		t.Fatalf("messages %+v, %v", msgs, err)
	}
	found, err := store.Search(ctx, "lumen CAFÉ", "", 10, 100)
	if err != nil || len(found) != 1 || found[0].ID != "1" {
		t.Fatalf("search %+v, %v", found, err)
	}
	if _, err := OpenStore(ctx, db, "another-secret-of-enough-length"); err == nil {
		t.Fatal("opened with another secret")
	}

	// Secrets are sealed, and bound to their name.
	if err := store.SetSecret(ctx, "k", []byte("xoxp-1")); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Secret(ctx, "k"); err != nil || string(got) != "xoxp-1" {
		t.Fatalf("secret %q, %v", got, err)
	}
	if _, err := db.Exec(ctx, `insert into settings values ('secret:other', (select value from settings where key = 'secret:k'))`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Secret(ctx, "other"); err == nil {
		t.Fatal("a secret moved to another name opened")
	}
	// A chat keeps its title when a connector does not know it.
	if err := store.Save(ctx, Incoming{Network: "telegram", ChatID: "tg:-1", ChatKind: "group", EventID: "9", Sender: "Sophie", SentAt: at, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if chats, _ := store.Chats(ctx, "", 10); len(chats) != 1 || chats[0].Title != "Trip" {
		t.Fatalf("chats %+v", chats)
	}
	if err := store.Save(ctx, Incoming{Network: "telegram", ChatID: "tg:u5", ChatKind: "private", EventID: "41", Sender: "Ann", SentAt: at, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if last, err := store.LastEventID(ctx, "tg:-1"); err != nil || last != 9 {
		t.Fatalf("last event %d, %v", last, err)
	}

	// A row moved to another message does not open.
	if _, err := db.Exec(ctx, `update messages set body = (select body from messages where event_id = '1') where event_id = '3'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Messages(ctx, "tg:-1", nil, 10); err == nil {
		t.Fatal("a moved ciphertext opened")
	}
}
