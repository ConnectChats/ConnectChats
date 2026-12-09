package main

// Signing in to the dashboard with a passkey. The instance has one owner. The first passkey is made with the
// ACCESS_TOKEN, which proves that whoever makes it deployed the instance: until then the dashboard is open to
// anyone who finds its address. The token also adds a passkey when every passkey is lost. After that, signing in
// takes a passkey only.

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5"
)

type Passkey struct {
	ID       string
	Name     string
	Created  time.Time
	LastUsed *time.Time
	cred     webauthn.Credential
}

// owner is the WebAuthn user: the instance's one account.
type owner struct {
	id    []byte
	creds []webauthn.Credential
}

func (o owner) WebAuthnID() []byte                         { return o.id }
func (o owner) WebAuthnName() string                       { return "owner" }
func (o owner) WebAuthnDisplayName() string                { return "ConnectChats owner" }
func (o owner) WebAuthnCredentials() []webauthn.Credential { return o.creds }

func (s *Store) ownerHandle(ctx context.Context) ([]byte, error) {
	stored, err := s.Setting(ctx, "passkey_user_handle")
	if err != nil {
		return nil, err
	}
	if stored != "" {
		return b64.DecodeString(stored)
	}
	handle := make([]byte, 32)
	if _, err := rand.Read(handle); err != nil {
		return nil, err
	}
	return handle, s.SetSetting(ctx, "passkey_user_handle", b64.EncodeToString(handle))
}

func (s *Store) Passkeys(ctx context.Context) ([]Passkey, error) {
	rows, err := s.db.Query(ctx, `select id, name, credential, created_at, last_used_at from passkeys order by created_at`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Passkey, error) {
		var p Passkey
		var raw []byte
		if err := r.Scan(&p.ID, &p.Name, &raw, &p.Created, &p.LastUsed); err != nil {
			return p, err
		}
		return p, json.Unmarshal(raw, &p.cred)
	})
}

func (s *Store) owner(ctx context.Context) (owner, error) {
	handle, err := s.ownerHandle(ctx)
	if err != nil {
		return owner{}, err
	}
	keys, err := s.Passkeys(ctx)
	if err != nil {
		return owner{}, err
	}
	o := owner{id: handle}
	for _, k := range keys {
		o.creds = append(o.creds, k.cred)
	}
	return o, nil
}

func (s *Store) savePasskey(ctx context.Context, name string, c *webauthn.Credential, used bool) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	id := b64.EncodeToString(c.ID)
	if used {
		_, err = s.db.Exec(ctx, `update passkeys set credential = $2, last_used_at = now() where id = $1`, id, raw)
		return err
	}
	_, err = s.db.Exec(ctx, `insert into passkeys (id, name, credential) values ($1, $2, $3)`, id, name, raw)
	return err
}

// DeletePasskey removes a passkey, but never the last one: the dashboard would be left with no way in but the
// recovery with the access token.
func (s *Store) DeletePasskey(ctx context.Context, id string) error {
	tag, err := s.db.Exec(ctx, `delete from passkeys where id = $1 and (select count(*) from passkeys) > 1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("keep at least one passkey")
	}
	return nil
}

type ceremony struct {
	session webauthn.SessionData
	kind    string // "register" or "login"
	expires time.Time
}

// Passkeys runs the WebAuthn ceremonies of the dashboard.
type Passkeys struct {
	store     *Store
	auth      *Auth
	publicURL string

	mu      sync.Mutex
	pending map[string]ceremony
}

func NewPasskeys(store *Store, auth *Auth, publicURL string) *Passkeys {
	return &Passkeys{store: store, auth: auth, publicURL: publicURL, pending: map[string]ceremony{}}
}

// relyingParty is this instance as WebAuthn sees it: its host, and the origin pages are served from.
func (p *Passkeys) relyingParty(r *http.Request) (*webauthn.WebAuthn, error) {
	base := p.publicURL
	if base == "" {
		scheme := "http"
		if secure(r) {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	host := u.Hostname()
	local := host == "localhost" || strings.HasSuffix(host, ".localhost")
	if net.ParseIP(host) != nil || (u.Scheme != "https" && !local) {
		return nil, errors.New("Passkeys work only when this instance is opened by its domain name over https, or on localhost. Open it that way, or set PUBLIC_URL to its https address.")
	}
	return webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: "ConnectChats", RPOrigins: []string{u.Scheme + "://" + u.Host}})
}

func (p *Passkeys) keep(kind string, s *webauthn.SessionData) string {
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	key := b64.EncodeToString(id)
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, c := range p.pending {
		if time.Now().After(c.expires) {
			delete(p.pending, k)
		}
	}
	p.pending[key] = ceremony{session: *s, kind: kind, expires: time.Now().Add(5 * time.Minute)}
	return key
}

func (p *Passkeys) take(kind, key string) (webauthn.SessionData, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.pending[key]
	delete(p.pending, key)
	if !ok || c.kind != kind || time.Now().After(c.expires) {
		return webauthn.SessionData{}, false
	}
	return c.session, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// RegisterBegin starts making a passkey. A signed-in owner adds one; anyone else must give the access token.
func (p *Passkeys) RegisterBegin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in)
	if !p.auth.SignedIn(r) {
		given := strings.TrimSpace(in.Token)
		if given == "" || subtle.ConstantTimeCompare([]byte(given), []byte(p.auth.token)) != 1 {
			fail(w, http.StatusForbidden, "That is not the access token.")
			return
		}
	}
	rp, err := p.relyingParty(r)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	o, err := p.store.owner(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	var exclude []protocol.CredentialDescriptor
	for _, c := range o.creds {
		exclude = append(exclude, c.Descriptor())
	}
	options, session, err := rp.BeginRegistration(o,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithExclusions(exclude),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification: protocol.VerificationRequired,
		}))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ceremony": p.keep("register", session), "options": options})
}

// RegisterFinish stores the new passkey and signs its maker in.
func (p *Passkeys) RegisterFinish(w http.ResponseWriter, r *http.Request) {
	session, ok := p.take("register", r.URL.Query().Get("ceremony"))
	if !ok {
		fail(w, http.StatusBadRequest, "That took too long. Try again.")
		return
	}
	rp, err := p.relyingParty(r)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	o, err := p.store.owner(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	cred, err := rp.FinishRegistration(o, session, r)
	if err != nil {
		slog.Warn("passkey registration", "err", err)
		fail(w, http.StatusBadRequest, "The passkey was not accepted. Try again.")
		return
	}
	if err := p.store.savePasskey(r.Context(), passkeyName(r.UserAgent()), cred, false); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	p.auth.Start(w, r)
	writeJSON(w, http.StatusOK, map[string]string{"ok": "registered"})
}

// LoginBegin asks the browser for any passkey of this instance.
func (p *Passkeys) LoginBegin(w http.ResponseWriter, r *http.Request) {
	rp, err := p.relyingParty(r)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	options, session, err := rp.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ceremony": p.keep("login", session), "options": options})
}

// LoginFinish checks the passkey's answer and signs in.
func (p *Passkeys) LoginFinish(w http.ResponseWriter, r *http.Request) {
	session, ok := p.take("login", r.URL.Query().Get("ceremony"))
	if !ok {
		fail(w, http.StatusBadRequest, "That took too long. Try again.")
		return
	}
	rp, err := p.relyingParty(r)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	o, err := p.store.owner(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	find := func(rawID, userHandle []byte) (webauthn.User, error) {
		if subtle.ConstantTimeCompare(userHandle, o.id) != 1 {
			return nil, errors.New("not this instance's passkey")
		}
		return o, nil
	}
	cred, err := rp.FinishDiscoverableLogin(find, session, r)
	if err != nil {
		slog.Warn("passkey sign-in", "err", err)
		fail(w, http.StatusForbidden, "This passkey does not open this instance.")
		return
	}
	if err := p.store.savePasskey(r.Context(), "", cred, true); err != nil {
		slog.Warn("passkey: update", "err", err)
	}
	p.auth.Start(w, r)
	writeJSON(w, http.StatusOK, map[string]string{"ok": "signed in"})
}

// passkeyName names a new passkey after the device it was made on, so the list tells them apart.
func passkeyName(ua string) string {
	device := "this device"
	for _, d := range []struct{ match, name string }{
		{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"}, {"Macintosh", "Mac"},
		{"Windows", "Windows"}, {"CrOS", "Chromebook"}, {"Linux", "Linux"},
	} {
		if strings.Contains(ua, d.match) {
			device = d.name
			break
		}
	}
	return fmt.Sprintf("Passkey on %s", device)
}
