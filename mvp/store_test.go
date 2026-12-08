package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// testDB gives a clean database from TEST_DATABASE_URL, or skips: CI starts a Postgres service for it.
func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `drop table if exists messages, chats, key_epochs, users, settings cascade`); err != nil {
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

	// A row moved to another message does not open.
	if _, err := db.Exec(ctx, `update messages set body = (select body from messages where event_id = '1') where event_id = '3'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Messages(ctx, "tg:-1", nil, 10); err == nil {
		t.Fatal("a moved ciphertext opened")
	}
}

// The whole path: a Telegram webhook update is stored sealed, and an MCP client reads it back with the token.
func TestWebhookToMCP(t *testing.T) {
	db, ctx := testDB(t), context.Background()
	store, err := OpenStore(ctx, db, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	const token = "an-access-token-of-enough-length"
	// A stand-in for the Bot API, recording the calls the bot makes.
	var calls []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]+" "+string(body))
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer fake.Close()
	tg := NewTelegram("123:abc", token, store, "https://example.test", testSecret)
	tg.apiBase = fake.URL

	srv := httptest.NewServer(routes(store, tg, token, "", 100))
	defer srv.Close()
	for path, want := range map[string]int{"/": 200, "/healthz": 200, "/nope": 404} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		page, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("GET %s: %d", path, resp.StatusCode)
		}
		if path == "/" && !strings.Contains(string(page), srv.URL+"/mcp") {
			t.Fatalf("status page has no MCP URL: %s", page)
		}
	}

	post := func(secret, update string) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/telegram/webhook", strings.NewReader(update))
		req.Header.Set("X-Telegram-Bot-Api-Secret-Token", secret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	send := func(update string) {
		t.Helper()
		if code := post(tg.hookSecret, update); code != http.StatusOK {
			t.Fatalf("webhook: %d", code)
		}
	}
	stored := func() int {
		var n int
		if err := db.QueryRow(ctx, `select count(*) from messages`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	groupText := `{"update_id":1,"message":{"message_id":7,"date":1765000000,"chat":{"id":-100123,"type":"supergroup","title":"Trip"},"from":{"id":42,"first_name":"Sophie"},"text":"Café Lumen, by the window"}}`
	start := func(from int, text string) string {
		return fmt.Sprintf(`{"update_id":2,"message":{"message_id":1,"date":1765000000,"chat":{"id":%d,"type":"private","first_name":"U"},"from":{"id":%d,"first_name":"U"},"text":%q}}`, from, from, text)
	}
	added := func(chat, by int) string {
		return fmt.Sprintf(`{"update_id":3,"my_chat_member":{"chat":{"id":%d,"type":"supergroup","title":"G"},"from":{"id":%d},"new_chat_member":{"status":"member"}}}`, chat, by)
	}

	if code := post("wrong", groupText); code != http.StatusForbidden {
		t.Fatalf("wrong secret: %d", code)
	}
	// Before anyone claims the bot, nothing is stored.
	send(groupText)
	send(start(7, "/start not-the-token"))
	if stored() != 0 {
		t.Fatal("stored before the bot was claimed")
	}
	send(start(7, "/start "+token))
	if owner, _ := tg.Owner(ctx); owner != "7" {
		t.Fatalf("owner %q", owner)
	}
	send(start(8, "/start "+token))
	if owner, _ := tg.Owner(ctx); owner != "7" {
		t.Fatal("a second /start took the bot over")
	}
	// A chat the owner did not add the bot to is not stored, and the bot leaves one a stranger adds it to.
	send(groupText)
	send(added(-555, 8))
	if stored() != 0 || !strings.HasPrefix(calls[len(calls)-1], "leaveChat") {
		t.Fatalf("stored %d, last call %q", stored(), calls[len(calls)-1])
	}
	send(added(-100123, 7))
	send(groupText)
	send(start(7, "a note to self"))
	if stored() != 2 {
		t.Fatalf("stored %d, want the group message and the owner's own", stored())
	}

	call := func(url, auth, tool string, args any) (int, string) {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", "2025-06-18")
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(out)
	}
	if code, _ := call(srv.URL+"/mcp", "", "list_chats", map[string]any{}); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := call(srv.URL+"/mcp", "wrong-token-of-enough-length!!", "list_chats", map[string]any{}); code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", code)
	}
	code, out := call(srv.URL+"/mcp", token, "list_chats", map[string]any{})
	if code != http.StatusOK || !strings.Contains(out, `tg:-100123`) || !strings.Contains(out, "Trip") {
		t.Fatalf("list_chats %d %s", code, out)
	}
	code, out = call(srv.URL+"/mcp/"+token, "", "search_messages", map[string]any{"query": "lumen"})
	if code != http.StatusOK || !strings.Contains(out, "Café Lumen, by the window") {
		t.Fatalf("search_messages %d %s", code, out)
	}
}
