package main

import (
	"context"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

var page = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
{{if .Refresh}}<meta http-equiv="refresh" content="3">{{end}}
<title>ConnectChats</title>
<style>
  :root { color-scheme: light dark; --muted: #6b7280; --line: #e5e7eb; --ok: #16a34a; --warn: #d97706; --bad: #dc2626; --accent: #2563eb; --card: #fff; }
  @media (prefers-color-scheme: dark) { :root { --muted: #9ca3af; --line: #2d3139; --card: #16181d; } }
  * { box-sizing: border-box; }
  body { font: 15px/1.55 system-ui, -apple-system, "Segoe UI", sans-serif; max-width: 52rem; margin: 2.5rem auto; padding: 0 1.25rem; }
  header { display: flex; align-items: baseline; justify-content: space-between; gap: 1rem; }
  h1 { font-size: 1.5rem; margin: 0; }
  h2 { font-size: 1.05rem; margin: 0 0 .25rem; }
  h3 { font-size: 1rem; margin: 2rem 0 .5rem; }
  .muted { color: var(--muted); }
  .stats { display: grid; grid-template-columns: repeat(3, 1fr); gap: .75rem; margin: 1.5rem 0; }
  .stat, .card { border: 1px solid var(--line); border-radius: 12px; background: var(--card); }
  .stat { padding: .75rem 1rem; }
  .stat b { display: block; font-size: 1.35rem; font-variant-numeric: tabular-nums; }
  .stat span { color: var(--muted); font-size: .85rem; }
  .cards { display: grid; gap: .75rem; }
  .card { padding: 1rem 1.15rem; }
  .row { display: flex; align-items: center; justify-content: space-between; gap: 1rem; flex-wrap: wrap; }
  .state { font-size: .85rem; color: var(--muted); }
  .dot { display: inline-block; width: .55rem; height: .55rem; border-radius: 50%; margin-right: .35rem; background: var(--line); vertical-align: middle; }
  .dot.connected { background: var(--ok); } .dot.waiting, .dot.connecting { background: var(--warn); } .dot.error { background: var(--bad); }
  form { margin: .75rem 0 0; display: flex; gap: .5rem; flex-wrap: wrap; align-items: center; }
  form.inline { margin: 0; }
  input[type=text], input[type=password], input[type=tel] { font: inherit; padding: .5rem .7rem; border: 1px solid var(--line); border-radius: 8px; min-width: 16rem; flex: 1; background: transparent; color: inherit; }
  button { font: inherit; padding: .5rem .95rem; border-radius: 8px; border: 1px solid var(--accent); background: var(--accent); color: #fff; cursor: pointer; }
  button.secondary { background: transparent; color: inherit; border-color: var(--line); }
  .qr { margin-top: .75rem; background: #fff; padding: .5rem; border-radius: 10px; width: 232px; height: 232px; }
  .error { border: 1px solid var(--bad); color: var(--bad); border-radius: 10px; padding: .6rem .9rem; margin: 1rem 0; }
  code, pre { font: 13px/1.5 ui-monospace, SFMono-Regular, Menlo, monospace; }
  pre { border: 1px solid var(--line); border-radius: 10px; padding: .75rem 1rem; overflow-x: auto; }
  ol { padding-left: 1.2rem; } ol li { margin: .25rem 0; }
  a { color: var(--accent); }
  footer { margin-top: 3rem; color: var(--muted); font-size: .85rem; }
  .login { max-width: 26rem; margin: 6rem auto; }
</style>
</head>
<body>
{{if not .SignedIn}}
<div class="login">
  <h1>ConnectChats</h1>
  <p class="muted">Sign in with the <code>ACCESS_TOKEN</code> from your hosting dashboard.</p>
  {{if .Error}}<div class="error">{{.Error}}</div>{{end}}
  <form method="post" action="/login">
    <input type="password" name="token" placeholder="ACCESS_TOKEN" autocomplete="current-password" required autofocus>
    <button>Sign in</button>
  </form>
</div>
{{else}}
<header>
  <h1>ConnectChats</h1>
  <form class="inline" method="post" action="/logout"><button class="secondary">Sign out</button></form>
</header>
<p class="muted">Your own instance. Messages are stored encrypted with the <a href="https://github.com/ConnectChats/ConnectChats">public encryption core</a>.</p>
{{if .Error}}<div class="error">{{.Error}}</div>{{end}}

<div class="stats">
  <div class="stat"><b>{{.Stats.Chats}}</b><span>chats</span></div>
  <div class="stat"><b>{{.Stats.Messages}}</b><span>messages</span></div>
  <div class="stat"><b>{{if .Stats.Last}}{{.Stats.Last.Format "Jan 2, 15:04"}}{{else}}–{{end}}</b><span>last message (UTC)</span></div>
</div>

<h3>Your chat apps</h3>
<div class="cards">

  <div class="card">
    <div class="row">
      <div><h2>WhatsApp</h2><div class="state"><span class="dot {{.WhatsApp.Class}}"></span>{{.WhatsApp.State}}{{if .WhatsApp.Account}} · {{.WhatsApp.Account}}{{end}}</div></div>
      {{if eq .WhatsApp.State "connected"}}<form class="inline" method="post" action="/whatsapp/unlink"><button class="secondary">Unlink</button></form>{{end}}
    </div>
    {{if .WhatsApp.Detail}}<p class="muted">{{.WhatsApp.Detail}}</p>{{end}}
    {{if .WhatsAppQR}}<img class="qr" src="/whatsapp/qr.png?t={{.Now}}" alt="WhatsApp pairing code" width="232" height="232">{{end}}
    {{if or (eq .WhatsApp.State "not connected") (eq .WhatsApp.State "error")}}
    <form method="post" action="/whatsapp/link"><button>Link WhatsApp</button></form>
    {{end}}
  </div>

  <div class="card">
    <div class="row">
      <div><h2>Telegram</h2><div class="state"><span class="dot {{.Telegram.Class}}"></span>{{.Telegram.State}}{{if .Telegram.Account}} · {{.Telegram.Account}}{{end}}</div></div>
      {{if eq .Telegram.State "connected"}}<form class="inline" method="post" action="/telegram/signout"><button class="secondary">Sign out</button></form>{{end}}
    </div>
    {{if not .TelegramConfigured}}
      <ol class="muted">
        <li>Sign in at <a href="https://my.telegram.org/apps">my.telegram.org</a> → API development tools, and create an app (any name).</li>
        <li>Set its <code>api_id</code> and <code>api_hash</code> as <code>TELEGRAM_API_ID</code> and <code>TELEGRAM_API_HASH</code> in your hosting dashboard, and redeploy.</li>
      </ol>
    {{else if eq .Telegram.Detail "code"}}
      <p class="muted">Telegram sent a login code to your Telegram app.</p>
      <form method="post" action="/telegram/code"><input type="text" name="code" inputmode="numeric" autocomplete="one-time-code" placeholder="Login code" required autofocus><button>Sign in</button></form>
    {{else if eq .Telegram.Detail "password"}}
      <p class="muted">Your account has two-step verification. Enter your cloud password.</p>
      <form method="post" action="/telegram/password"><input type="password" name="password" placeholder="Cloud password" required autofocus><button>Sign in</button></form>
    {{else if or (eq .Telegram.State "not connected") (eq .Telegram.State "error")}}
      {{if .Telegram.Detail}}<p class="muted">{{.Telegram.Detail}}</p>{{end}}
      <form method="post" action="/telegram/phone"><input type="tel" name="phone" placeholder="Phone number, e.g. +44 7700 900123" required><button>Send code</button></form>
    {{else if .Telegram.Detail}}<p class="muted">{{.Telegram.Detail}}</p>{{end}}
  </div>

  <div class="card">
    <div class="row">
      <div><h2>Slack</h2><div class="state"><span class="dot {{.Slack.Class}}"></span>{{.Slack.State}}{{if .Slack.Account}} · {{.Slack.Account}}{{end}}</div></div>
      {{if ne .Slack.State "not connected"}}<form class="inline" method="post" action="/slack/disconnect"><button class="secondary">Disconnect</button></form>{{end}}
    </div>
    {{if .Slack.Detail}}<p class="muted">{{.Slack.Detail}}</p>{{end}}
    {{if eq .Slack.State "not connected"}}
      <ol class="muted">
        <li><a href="{{.SlackAppURL}}" target="_blank" rel="noopener">Create the ConnectChats Slack app</a>: pick your workspace, then Next and Create.</li>
        <li>Click <b>Install to Workspace</b> and allow it.</li>
        <li>Copy the <b>User OAuth Token</b> (it starts with <code>xoxp-</code>) from OAuth &amp; Permissions and paste it here.</li>
      </ol>
      <form method="post" action="/slack/connect"><input type="password" name="token" placeholder="xoxp-…" required><button>Connect</button></form>
    {{end}}
  </div>
</div>

<h3>Connect your AI app</h3>
<p>The MCP endpoint is <code>{{.MCPURL}}</code>. It takes your <code>ACCESS_TOKEN</code> as a bearer token.</p>
<p class="muted">Claude Code:</p>
<pre>claude mcp add --transport http connectchats {{.MCPURL}} \
  --header "Authorization: Bearer $ACCESS_TOKEN"</pre>
<p class="muted">Apps that take only a URL (custom connectors in Claude, ChatGPT developer mode): use <code>{{.MCPURL}}/&lt;ACCESS_TOKEN&gt;</code>, and keep that URL private.</p>
{{end}}
<footer>ConnectChats self-hosted {{.Version}} · <a href="https://connectchats.com">connectchats.com</a> is the hosted service</footer>
</body>
</html>
`))

type connectorView struct {
	Status
	Class string
}

func view(s Status) connectorView {
	class := map[string]string{stateConnected: "connected", statePairing: "waiting", stateConnecting: "connecting", stateError: "error"}[s.State]
	return connectorView{Status: s, Class: class}
}

type pageData struct {
	SignedIn           bool
	Error              string
	Refresh            bool
	Stats              Stats
	WhatsApp           connectorView
	WhatsAppQR         bool
	Telegram           connectorView
	TelegramConfigured bool
	Slack              connectorView
	SlackAppURL        template.URL
	MCPURL             string
	Version            string
	Now                int64
}

// Dashboard serves the owner's page and the actions on it.
type Dashboard struct {
	auth      *Auth
	store     *Store
	whatsapp  *WhatsApp
	telegram  *Telegram // nil without TELEGRAM_API_ID and TELEGRAM_API_HASH
	slack     *Slack
	publicURL string
}

func (d *Dashboard) baseURL(r *http.Request) string {
	if d.publicURL != "" {
		return d.publicURL
	}
	scheme := "http"
	if secure(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (d *Dashboard) render(w http.ResponseWriter, data pageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; form-action 'self'; frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if err := page.Execute(w, data); err != nil {
		slog.Error("page", "err", err)
	}
}

func (d *Dashboard) Home(w http.ResponseWriter, r *http.Request) {
	data := pageData{Version: version, Error: r.URL.Query().Get("error"), Now: time.Now().UnixNano()}
	if !d.auth.SignedIn(r) {
		if data.Error == "token" {
			data.Error = "That is not the access token."
		}
		d.render(w, data)
		return
	}
	st, err := d.store.Stats(r.Context())
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	data.SignedIn, data.Stats, data.MCPURL = true, st, d.baseURL(r)+"/mcp"
	data.WhatsApp = view(d.whatsapp.Status())
	data.WhatsAppQR = d.whatsapp.QR() != ""
	data.Slack = view(d.slack.Status())
	data.SlackAppURL = template.URL(SlackAppURL())
	if d.telegram != nil {
		data.TelegramConfigured = true
		data.Telegram = view(d.telegram.Status())
	} else {
		data.Telegram = view(Status{State: stateOff})
	}
	for _, s := range []string{data.WhatsApp.State, data.Telegram.State, data.Slack.State} {
		if s == stateConnecting || (s == statePairing && data.WhatsAppQR) {
			data.Refresh = true
		}
	}
	d.render(w, data)
}

// act runs a dashboard action and returns to the page, with its error when it failed.
func (d *Dashboard) act(f func(ctx context.Context, r *http.Request) error) http.HandlerFunc {
	return d.auth.Require(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		target := "/"
		if err := f(ctx, r); err != nil {
			slog.Warn("dashboard action", "path", r.URL.Path, "err", err)
			target = "/?error=" + url.QueryEscape(err.Error())
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	})
}

func (d *Dashboard) QR(w http.ResponseWriter, r *http.Request) {
	code := d.whatsapp.QR()
	if code == "" {
		http.NotFound(w, r)
		return
	}
	png, err := qrcode.Encode(code, qrcode.Medium, 512)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(png)
}

func (d *Dashboard) Routes(mux *http.ServeMux) {
	telegram := func(f func(ctx context.Context, r *http.Request) error) http.HandlerFunc {
		return d.act(func(ctx context.Context, r *http.Request) error {
			if d.telegram == nil {
				return errNoTelegram
			}
			return f(ctx, r)
		})
	}
	mux.HandleFunc("GET /{$}", d.Home)
	mux.HandleFunc("POST /login", d.auth.Login)
	mux.HandleFunc("POST /logout", d.auth.Logout)
	mux.HandleFunc("GET /whatsapp/qr.png", d.auth.Require(d.QR))
	mux.HandleFunc("POST /whatsapp/link", d.act(func(ctx context.Context, r *http.Request) error { return d.whatsapp.Pair() }))
	mux.HandleFunc("POST /whatsapp/unlink", d.act(func(ctx context.Context, r *http.Request) error { return d.whatsapp.Unlink(ctx) }))
	mux.HandleFunc("POST /telegram/phone", telegram(func(ctx context.Context, r *http.Request) error {
		return d.telegram.SendCode(ctx, r.PostFormValue("phone"))
	}))
	mux.HandleFunc("POST /telegram/code", telegram(func(ctx context.Context, r *http.Request) error {
		return d.telegram.SignIn(ctx, r.PostFormValue("code"))
	}))
	mux.HandleFunc("POST /telegram/password", telegram(func(ctx context.Context, r *http.Request) error {
		return d.telegram.Password(ctx, r.PostFormValue("password"))
	}))
	mux.HandleFunc("POST /telegram/signout", telegram(func(ctx context.Context, r *http.Request) error { return d.telegram.SignOut(ctx) }))
	mux.HandleFunc("POST /slack/connect", d.act(func(ctx context.Context, r *http.Request) error {
		return d.slack.Connect(ctx, r.PostFormValue("token"))
	}))
	mux.HandleFunc("POST /slack/disconnect", d.act(func(ctx context.Context, r *http.Request) error { return d.slack.Disconnect(ctx) }))
}
