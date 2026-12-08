package main

import (
	"html/template"
	"net/http"
)

var statusPage = template.Must(template.New("status").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>ConnectChats</title>
<style>
  :root { color-scheme: light dark; --muted: #6b7280; --line: #e5e7eb; --ok: #16a34a; --warn: #d97706; }
  @media (prefers-color-scheme: dark) { :root { --muted: #9ca3af; --line: #2d3139; } }
  body { font: 16px/1.55 system-ui, -apple-system, "Segoe UI", sans-serif; max-width: 44rem; margin: 3rem auto; padding: 0 1.25rem; }
  h1 { font-size: 1.6rem; margin: 0 0 .25rem; }
  h2 { font-size: 1.05rem; margin: 2rem 0 .5rem; }
  p.lead { color: var(--muted); margin-top: 0; }
  .grid { display: grid; grid-template-columns: repeat(3, 1fr); gap: .75rem; margin-top: 1.5rem; }
  .card { border: 1px solid var(--line); border-radius: 10px; padding: .85rem 1rem; }
  .card b { display: block; font-size: 1.4rem; font-variant-numeric: tabular-nums; }
  .card span { color: var(--muted); font-size: .85rem; }
  .dot { display: inline-block; width: .55rem; height: .55rem; border-radius: 50%; margin-right: .4rem; background: var(--warn); }
  .dot.ok { background: var(--ok); }
  code, pre { font: 13px/1.5 ui-monospace, SFMono-Regular, Menlo, monospace; }
  pre { border: 1px solid var(--line); border-radius: 10px; padding: .85rem 1rem; overflow-x: auto; }
  ol li { margin: .3rem 0; }
  footer { margin-top: 3rem; color: var(--muted); font-size: .85rem; }
  a { color: inherit; }
</style>
</head>
<body>
<h1>ConnectChats</h1>
<p class="lead">Your own instance. Messages are stored sealed with the <a href="https://github.com/ConnectChats/ConnectChats">public encryption core</a>.</p>

<p><span class="dot{{if .BotOK}} ok{{end}}"></span>Telegram: {{.BotStatus}}{{if .BotUser}} as <a href="https://t.me/{{.BotUser}}">@{{.BotUser}}</a>{{end}}</p>

<div class="grid">
  <div class="card"><b>{{.Stats.Chats}}</b><span>chats</span></div>
  <div class="card"><b>{{.Stats.Messages}}</b><span>messages</span></div>
  <div class="card"><b>{{if .Stats.Last}}{{.Stats.Last.Format "Jan 2, 15:04"}}{{else}}–{{end}}</b><span>last message (UTC)</span></div>
</div>

{{if not .BotConfigured}}
<h2>1. Connect Telegram</h2>
<ol>
  <li>In Telegram, open <a href="https://t.me/BotFather">@BotFather</a>, send <code>/newbot</code> and copy the token.</li>
  <li>Set it as <code>TELEGRAM_BOT_TOKEN</code> in your hosting dashboard and redeploy.</li>
</ol>
{{else if not .Claimed}}
<h2>1. Claim your bot</h2>
<ol>
  <li>In Telegram, open a private chat with {{if .BotUser}}<a href="https://t.me/{{.BotUser}}">@{{.BotUser}}</a>{{else}}your bot{{end}}.</li>
  <li>Send <code>/start</code> followed by a space and the <code>ACCESS_TOKEN</code> from your hosting dashboard. Until you do, the bot stores nothing.</li>
</ol>
{{else}}
<h2>1. Add the bot to your chats</h2>
<ol>
  <li>Add <b>{{if .BotUser}}@{{.BotUser}}{{else}}your bot{{end}}</b> to the groups and channels you want your AI to read. It leaves any chat someone else adds it to.</li>
  <li>To let it see every message in a group, not only commands, make it an admin, or send <code>/setprivacy</code> to @BotFather and choose Disable before adding it.</li>
</ol>
{{end}}

<h2>2. Connect your AI app</h2>
<p>The MCP endpoint is <code>{{.MCPURL}}</code>. It takes the <code>ACCESS_TOKEN</code> from your hosting dashboard as a bearer token.</p>
<p>Claude Code:</p>
<pre>claude mcp add --transport http connectchats {{.MCPURL}} \
  --header "Authorization: Bearer $ACCESS_TOKEN"</pre>
<p>Apps that take only a URL (custom connectors in Claude, ChatGPT developer mode): use <code>{{.MCPURL}}/&lt;ACCESS_TOKEN&gt;</code>, and keep that URL private.</p>

<footer>ConnectChats MVP {{.Version}} · <a href="https://connectchats.com">connectchats.com</a> for the hosted service with WhatsApp, Slack and more</footer>
</body>
</html>
`))

type statusData struct {
	Stats         Stats
	BotConfigured bool
	Claimed       bool
	BotOK         bool
	BotUser       string
	BotStatus     string
	MCPURL        string
	Version       string
}

func statusHandler(store *Store, tg *Telegram, publicURL string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := store.Stats(r.Context())
		if err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		base := publicURL
		if base == "" {
			// Render, Heroku and DigitalOcean end TLS in front of the app and say so in X-Forwarded-Proto.
			scheme := "http"
			if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
				scheme = "https"
			}
			base = scheme + "://" + r.Host
		}
		d := statusData{Stats: st, MCPURL: base + "/mcp", Version: version, BotStatus: "add TELEGRAM_BOT_TOKEN to connect"}
		if tg != nil {
			d.BotConfigured = true
			d.BotUser, d.BotStatus = tg.Status()
			d.BotOK = d.BotStatus == "receiving by webhook" || d.BotStatus == "receiving by polling"
			owner, err := tg.Owner(r.Context())
			if err != nil {
				http.Error(w, "database unavailable", http.StatusServiceUnavailable)
				return
			}
			d.Claimed = owner != ""
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
		_ = statusPage.Execute(w, d)
	}
}
