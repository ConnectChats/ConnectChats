package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// fakeSlack answers the Web API methods the connector calls, with one channel holding a thread.
func fakeSlack(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer xoxp-test" {
			_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_auth"}`))
			return
		}
		_ = r.ParseForm()
		var body string
		switch strings.TrimPrefix(r.URL.Path, "/") {
		case "auth.test":
			body = `{"ok":true,"team":"Acme","user":"anna"}`
		case "users.list":
			body = `{"ok":true,"members":[{"id":"U1","name":"anna","profile":{"real_name":"Anna Lee"}},{"id":"U2","name":"ben","profile":{"real_name":""}}]}`
		case "users.conversations":
			body = `{"ok":true,"channels":[{"id":"C1","name":"launch"},{"id":"D1","is_im":true,"user":"U2"}]}`
		case "conversations.history":
			if r.Form.Get("channel") == "C1" {
				body = `{"ok":true,"messages":[
					{"type":"message","ts":"1765000000.000100","user":"U1","text":"Ship it Friday, <@U2>?","reply_count":1,"thread_ts":"1765000000.000100"},
					{"type":"message","subtype":"channel_join","ts":"1765000000.000050","user":"U2","text":"joined"}]}`
			} else {
				body = `{"ok":true,"messages":[{"type":"message","ts":"1765000001.000001","user":"U2","text":"see <https://example.com|the doc>"}]}`
			}
		case "conversations.replies":
			body = `{"ok":true,"messages":[
				{"type":"message","ts":"1765000000.000100","user":"U1","text":"Ship it Friday, <@U2>?"},
				{"type":"message","ts":"1765000005.000000","thread_ts":"1765000000.000100","user":"U2","text":"Friday works"}]}`
		case "auth.revoke":
			body = `{"ok":true}`
		default:
			t.Errorf("unexpected Slack method %s", r.URL.Path)
			body = `{"ok":false,"error":"unknown_method"}`
		}
		_, _ = w.Write([]byte(body))
	}))
}

// The whole path: sign in to the dashboard, connect Slack, let it sync, and read the messages over MCP.
func TestDashboardSlackMCP(t *testing.T) {
	db, ctx := testDB(t), context.Background()
	store, err := OpenStore(ctx, db, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	const token = "an-access-token-of-enough-length"
	auth, _ := NewAuth(token, testSecret)
	wa, err := NewWhatsApp(ctx, store, testDatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	api := fakeSlack(t)
	defer api.Close()
	slack := NewSlack(store)
	slack.apiBase = api.URL
	srv := httptest.NewServer(routes(store, &Dashboard{auth: auth, passkeys: NewPasskeys(store, auth, ""), store: store, whatsapp: wa, slack: slack}, token, 100))
	defer srv.Close()
	srv.URL = strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) // WebAuthn takes a domain, not an IP address

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	get := func(path string) (int, string) {
		resp, err := client.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	post := func(path string, form url.Values) (int, string) {
		resp, err := client.PostForm(srv.URL+path, form)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// Signed out: only the passkey page, and actions are refused.
	if code, body := get("/"); code != 200 || !strings.Contains(body, `data-passkey="register"`) || strings.Contains(body, "WhatsApp") {
		t.Fatalf("signed-out page %d", code)
	}
	if code, _ := post("/slack/connect", url.Values{"token": {"xoxp-test"}}); code != http.StatusUnauthorized {
		t.Fatalf("action while signed out: %d", code)
	}
	b := &browser{t: t, base: srv.URL, client: client}
	if code := b.register(newAuthenticator(t), token); code != 200 {
		t.Fatalf("passkey: %d", code)
	}
	if code, body := get("/"); code != 200 || !strings.Contains(body, `action="/whatsapp/link"`) || !strings.Contains(body, srv.URL+"/mcp") {
		t.Fatalf("dashboard %d", code)
	}

	for _, asset := range []string{"/assets/style.css", "/assets/logo.svg", "/assets/whatsapp.webp", "/assets/fonts/google-sans-flex.woff2"} {
		if code, _ := get(asset); code != 200 {
			t.Fatalf("GET %s: %d", asset, code)
		}
	}

	// A cross-site post is refused even with the cookie.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/slack/connect", strings.NewReader("token=xoxp-test"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site post: %d", resp.StatusCode)
	}

	if _, body := post("/slack/connect", url.Values{"token": {"xoxp-wrong"}}); !strings.Contains(body, "invalid_auth") {
		t.Fatal("a wrong Slack token was accepted")
	}
	if _, body := post("/slack/connect", url.Values{"token": {"xoxp-test"}}); !strings.Contains(body, "Acme · anna") {
		t.Fatalf("slack not connected: %s", body)
	}
	if stored, _ := store.Secret(ctx, slackTokenKey); string(stored) != "xoxp-test" {
		t.Fatal("token not stored")
	}
	n, err := slack.sync(ctx, "xoxp-test")
	if err != nil || n != 3 {
		t.Fatalf("synced %d, %v", n, err)
	}

	call := func(path, auth, tool string, args any) (int, string) {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, bytes.NewReader(body))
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
	if code, _ := call("/mcp", "", "list_chats", map[string]any{}); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
	code, out := call("/mcp", token, "list_chats", map[string]any{"network": "slack"})
	if code != 200 || !strings.Contains(out, "#launch") || !strings.Contains(out, `slack:D1`) || strings.Contains(out, "Unknown") {
		t.Fatalf("list_chats %d %s", code, out)
	}
	code, out = call("/mcp/"+token, "", "search_messages", map[string]any{"query": "friday"})
	if code != 200 || !strings.Contains(out, "Ship it Friday, @ben?") || !strings.Contains(out, "↳ Friday works") || strings.Contains(out, "joined") {
		t.Fatalf("search_messages %d %s", code, out)
	}
	code, out = call("/mcp", token, "read_chat", map[string]any{"chat_id": "slack:D1"})
	if code != 200 || !strings.Contains(out, "see the doc (https://example.com)") {
		t.Fatalf("read_chat %d %s", code, out)
	}

	if _, body := post("/slack/disconnect", nil); !strings.Contains(body, "Create the ConnectChats Slack app") {
		t.Fatal("slack still connected")
	}
	if stored, _ := store.Secret(ctx, slackTokenKey); stored != nil {
		t.Fatal("token kept after disconnecting")
	}
}
