package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

//go:embed templates/page.html
var pageHTML string

// assets are the stylesheet, fonts and logos the page uses, served from the binary.
//
//go:embed assets
var assets embed.FS

var page = template.Must(template.New("page").Parse(pageHTML))

// styleVersion changes with the stylesheet and the script, so a browser that cached older ones fetches them again.
var styleVersion = func() string {
	h := sha256.New()
	for _, name := range []string{"assets/style.css", "assets/passkey.js"} {
		b, err := assets.ReadFile(name)
		if err != nil {
			panic(err)
		}
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil)[:4])
}()

type connectorView struct {
	Status
	Class string
	Label string
	Open  bool // whether the row shows its body: a next step, a form or a message
}

var stateLabels = map[string]string{stateConnected: "Connected", statePairing: "Waiting for you", stateConnecting: "Connecting", stateError: "Error", stateOff: "Not linked"}

func view(s Status) connectorView {
	class := map[string]string{stateConnected: "connected", statePairing: "waiting", stateConnecting: "connecting", stateError: "error"}[s.State]
	return connectorView{Status: s, Class: class, Label: stateLabels[s.State], Open: s.Detail != "" || s.State != stateConnected && s.State != stateConnecting}
}

type pageData struct {
	SignedIn           bool
	HasPasskey         bool // a passkey exists: the signed-out page signs in, instead of making the first one
	Recover            bool // the signed-out page adds a passkey with the access token
	Passkeys           []Passkey
	Error              string
	Refresh            bool
	Stats              Stats
	WhatsApp           connectorView
	WhatsAppQR         bool
	Telegram           connectorView
	TelegramConfigured bool
	Slack              connectorView
	Bridges            []bridgeView
	SlackAppURL        template.URL
	MCPURL             string
	Version            string
	StyleVersion       string
	Now                int64
}

// Dashboard serves the owner's page and the actions on it.
type Dashboard struct {
	bridges   *Bridges
	auth      *Auth
	passkeys  *Passkeys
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
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'; font-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if err := page.Execute(w, data); err != nil {
		slog.Error("page", "err", err)
	}
}

func (d *Dashboard) Home(w http.ResponseWriter, r *http.Request) {
	data := pageData{Version: version, StyleVersion: styleVersion, Error: r.URL.Query().Get("error"), Now: time.Now().UnixNano()}
	keys, err := d.store.Passkeys(r.Context())
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	data.HasPasskey, data.Recover = len(keys) > 0, r.URL.Query().Has("recover")
	if !d.auth.SignedIn(r) {
		d.render(w, data)
		return
	}
	data.Passkeys = keys
	st, err := d.store.Stats(r.Context())
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	data.SignedIn, data.Stats, data.MCPURL = true, st, d.baseURL(r)+"/mcp"
	data.WhatsApp = view(d.whatsapp.Status())
	data.WhatsAppQR = d.whatsapp.QR() != ""
	data.WhatsApp.Open = data.WhatsApp.Detail != "" || data.WhatsAppQR
	data.Slack = view(d.slack.Status())
	data.SlackAppURL = template.URL(SlackAppURL())
	if d.telegram != nil {
		data.TelegramConfigured = true
		data.Telegram = view(d.telegram.Status())
	} else {
		data.Telegram = view(Status{State: stateOff})
		data.Telegram.Label = "Needs setup"
	}
	data.Bridges = d.bridgeViews(r)
	for _, b := range data.Bridges {
		if b.Waiting {
			data.Refresh = true
		}
	}
	// Reload while something is on its way: a WhatsApp code, or a connection being made. Not while Telegram
	// waits for a code or password, which the reload would wipe from the field.
	data.Refresh = data.Refresh || data.WhatsApp.State == statePairing
	for _, s := range []string{data.WhatsApp.State, data.Telegram.State, data.Slack.State} {
		if s == stateConnecting {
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
	mux.Handle("GET /assets/", cacheFor(24*time.Hour, http.FileServerFS(assets)))
	mux.HandleFunc("POST /passkey/register/begin", d.passkeys.RegisterBegin)
	mux.HandleFunc("POST /passkey/register/finish", d.passkeys.RegisterFinish)
	mux.HandleFunc("POST /passkey/login/begin", d.passkeys.LoginBegin)
	mux.HandleFunc("POST /passkey/login/finish", d.passkeys.LoginFinish)
	mux.HandleFunc("POST /passkey/delete", d.act(func(ctx context.Context, r *http.Request) error {
		return d.store.DeletePasskey(ctx, r.PostFormValue("id"))
	}))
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
	d.bridgeRoutes(mux)
	mux.HandleFunc("POST /slack/connect", d.act(func(ctx context.Context, r *http.Request) error {
		return d.slack.Connect(ctx, r.PostFormValue("token"))
	}))
	mux.HandleFunc("POST /slack/disconnect", d.act(func(ctx context.Context, r *http.Request) error { return d.slack.Disconnect(ctx) }))
}

func cacheFor(d time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age="+strconv.Itoa(int(d.Seconds())))
		next.ServeHTTP(w, r)
	})
}
