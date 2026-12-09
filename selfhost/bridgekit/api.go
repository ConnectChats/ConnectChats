package bridgekit

// The bridge's HTTP API, for the main process only (it listens on localhost and takes a token the main process
// made): the sign-in flows of the chat app, the steps of a sign-in in progress, and the linked accounts.

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

type api struct {
	br    *bridgev2.Bridge
	sink  *sink
	token string

	mu     sync.Mutex
	logins map[string]*loginSession
}

type loginSession struct {
	mu      sync.Mutex
	proc    bridgev2.LoginProcess
	step    *bridgev2.LoginStep
	err     string
	waiting bool
	started time.Time
}

// LoginState is what the main process reads about a sign-in in progress.
type LoginState struct {
	ID    string              `json:"id"`
	Step  *bridgev2.LoginStep `json:"step,omitempty"`
	Error string              `json:"error,omitempty"`
}

// Account is a linked account and its connection state.
type Account struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
}

func (a *api) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"ok": "yes"}) })
	mux.HandleFunc("GET /flows", a.flows)
	mux.HandleFunc("GET /accounts", a.accounts)
	mux.HandleFunc("POST /accounts/{id}/logout", a.logout)
	mux.HandleFunc("POST /logins", a.startLogin)
	mux.HandleFunc("GET /logins/{id}", a.getLogin)
	mux.HandleFunc("POST /logins/{id}/submit", a.submit)
	mux.HandleFunc("POST /logins/{id}/cancel", a.cancel)
	mux.Handle("/connector/", http.StripPrefix("/connector", a.sink.router))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+a.token)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// flows lists the sign-in flows a person can use; flows named DEBUG_ are the connector's own test hooks.
func (a *api) flows(w http.ResponseWriter, r *http.Request) {
	out := []bridgev2.LoginFlow{}
	for _, f := range a.br.Network.GetLoginFlows() {
		if !strings.HasPrefix(f.ID, "DEBUG_") {
			out = append(out, f)
		}
	}
	writeJSON(w, 200, out)
}

func (a *api) owner(ctx context.Context) (*bridgev2.User, error) {
	return a.br.GetUserByMXID(ctx, ownerMXID)
}

func (a *api) accounts(w http.ResponseWriter, r *http.Request) {
	user, err := a.owner(r.Context())
	if err != nil {
		fail(w, 500, err)
		return
	}
	out := []Account{}
	for _, login := range user.GetUserLogins() {
		acc := Account{ID: string(login.ID), Name: login.RemoteName, State: "CONNECTING"}
		if st, ok := a.sink.state(login.ID); ok {
			acc.State, acc.Message = string(st.StateEvent), st.Message
			if acc.Message == "" {
				acc.Message = string(st.Error)
			}
		}
		out = append(out, acc)
	}
	writeJSON(w, 200, out)
}

func (a *api) logout(w http.ResponseWriter, r *http.Request) {
	login, err := a.br.GetExistingUserLoginByID(r.Context(), networkid.UserLoginID(r.PathValue("id")))
	if err != nil || login == nil {
		fail(w, 404, errors.New("no such account"))
		return
	}
	login.Logout(r.Context())
	writeJSON(w, 200, map[string]string{"ok": "logged out"})
}

func (a *api) startLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Flow string `json:"flow"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
		fail(w, 400, err)
		return
	}
	user, err := a.owner(r.Context())
	if err != nil {
		fail(w, 500, err)
		return
	}
	proc, err := a.br.Network.CreateLogin(a.br.BackgroundCtx, user, in.Flow)
	if err != nil {
		fail(w, 400, err)
		return
	}
	step, err := proc.Start(a.br.BackgroundCtx)
	if err != nil {
		proc.Cancel()
		fail(w, 400, err)
		return
	}
	idBytes := make([]byte, 12)
	_, _ = rand.Read(idBytes)
	id := b64.EncodeToString(idBytes)
	s := &loginSession{proc: proc, started: time.Now()}
	a.mu.Lock()
	a.logins[id] = s
	a.mu.Unlock()
	a.advance(s, step, nil)
	writeJSON(w, 200, a.view(id, s))
}

func (a *api) session(id string) *loginSession {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.logins[id]
}

func (a *api) view(id string, s *loginSession) LoginState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return LoginState{ID: id, Step: s.step, Error: s.err}
}

// advance records a step. A step that waits (a QR code to scan, a code to confirm on the phone) is waited on
// here, in the background, so the dashboard only reads where the sign-in is.
func (a *api) advance(s *loginSession, step *bridgev2.LoginStep, err error) {
	s.mu.Lock()
	if err != nil {
		s.err = err.Error()
	} else {
		s.err, s.step = "", step
	}
	wait := err == nil && step != nil && step.Type == bridgev2.LoginStepTypeDisplayAndWait && !s.waiting
	if wait {
		s.waiting = true
	}
	s.mu.Unlock()
	if !wait {
		return
	}
	waiter, ok := s.proc.(bridgev2.LoginProcessDisplayAndWait)
	if !ok {
		return
	}
	go func() {
		for {
			next, err := waiter.Wait(a.br.BackgroundCtx)
			s.mu.Lock()
			s.waiting = false
			s.mu.Unlock()
			if err != nil {
				slog.Warn("sign-in step", "err", err)
			}
			a.advance(s, next, err)
			if err != nil || next == nil || next.Type != bridgev2.LoginStepTypeDisplayAndWait {
				return
			}
			s.mu.Lock()
			already := s.waiting
			s.mu.Unlock()
			if already {
				return
			}
		}
	}()
}

func (a *api) getLogin(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s := a.session(id)
	if s == nil {
		fail(w, 404, errors.New("no such sign-in"))
		return
	}
	writeJSON(w, 200, a.view(id, s))
}

func (a *api) submit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s := a.session(id)
	if s == nil {
		fail(w, 404, errors.New("no such sign-in"))
		return
	}
	var in map[string]string
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		fail(w, 400, err)
		return
	}
	s.mu.Lock()
	step := s.step
	s.mu.Unlock()
	var next *bridgev2.LoginStep
	var err error
	switch {
	case step == nil:
		err = errors.New("the sign-in has no step to answer")
	case step.Type == bridgev2.LoginStepTypeUserInput:
		p, ok := s.proc.(bridgev2.LoginProcessUserInput)
		if !ok {
			err = errors.New("this sign-in does not take input")
			break
		}
		next, err = p.SubmitUserInput(a.br.BackgroundCtx, in)
	case step.Type == bridgev2.LoginStepTypeCookies:
		p, ok := s.proc.(bridgev2.LoginProcessCookies)
		if !ok {
			err = errors.New("this sign-in does not take cookies")
			break
		}
		next, err = p.SubmitCookies(a.br.BackgroundCtx, in)
	default:
		err = errors.New("this step takes no answer")
	}
	a.advance(s, next, err)
	writeJSON(w, 200, a.view(id, s))
}

func (a *api) cancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s := a.session(id); s != nil {
		s.proc.Cancel()
		a.mu.Lock()
		delete(a.logins, id)
		a.mu.Unlock()
	}
	writeJSON(w, 200, map[string]string{"ok": "cancelled"})
}
