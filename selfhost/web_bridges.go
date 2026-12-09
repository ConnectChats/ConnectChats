package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

type bridgeView struct {
	Network  Network
	Wanted   bool
	Running  bool
	Problem  string
	Accounts []accountView
	Flows    []LoginFlow
	Choose   bool // the person asked to link an account and picks how
	Login    *LoginState
	Waiting  bool // a step that waits on the other side: the page reloads
	Open     bool
	Status   connectorView
}

type accountView struct {
	Account
	Class string
	Label string
}

func accountState(state string) (class, label string) {
	switch state {
	case "CONNECTED":
		return "connected", "Connected"
	case "CONNECTING", "BACKFILLING", "STARTING":
		return "connecting", "Connecting"
	case "BAD_CREDENTIALS", "LOGGED_OUT":
		return "error", "Signed out"
	case "TRANSIENT_DISCONNECT", "UNKNOWN_ERROR":
		return "error", "Disconnected"
	}
	return "", strings.ToLower(strings.ReplaceAll(state, "_", " "))
}

func (d *Dashboard) bridgeViews(r *http.Request) []bridgeView {
	if d.bridges == nil {
		return nil
	}
	choose := r.URL.Query().Get("add")
	var out []bridgeView
	for _, p := range d.bridges.All() {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		v := bridgeView{Network: p.network}
		v.Wanted, v.Running, v.Problem = p.Status()
		if v.Running {
			if accounts, err := p.Accounts(ctx); err == nil {
				for _, a := range accounts {
					class, label := accountState(a.State)
					v.Accounts = append(v.Accounts, accountView{Account: a, Class: class, Label: label})
				}
			}
			v.Flows, _ = p.Flows(ctx)
			if st, err := p.Login(ctx); err != nil {
				v.Problem = err.Error()
			} else if st != nil && (st.Step == nil || st.Step.Type != "complete") {
				v.Login = st
				v.Waiting = st.Step != nil && st.Step.Type == "display_and_wait"
			}
		}
		cancel()
		v.Choose = choose == p.network.ID && v.Login == nil
		v.Open = v.Login != nil || v.Choose || len(v.Accounts) > 0 || (!v.Running && v.Problem != "")
		if v.Wanted && !v.Running {
			v.Waiting = true // starting: reload until it is up
		}
		switch {
		case !v.Wanted:
			v.Status = connectorView{Label: "Not linked"}
		case !v.Running:
			v.Status = connectorView{Class: "connecting", Label: "Starting"}
			if v.Problem != "" {
				v.Status = connectorView{Class: "error", Label: "Error"}
			}
		case v.Login != nil:
			v.Status = connectorView{Class: "waiting", Label: "Waiting for you"}
		case len(v.Accounts) > 0:
			v.Status = connectorView{Class: v.Accounts[0].Class, Label: v.Accounts[0].Label}
		default:
			v.Status = connectorView{Label: "Not linked"}
		}
		out = append(out, v)
	}
	return out
}

func (d *Dashboard) bridgeRoutes(mux *http.ServeMux) {
	bridge := func(f func(ctx context.Context, p *bridgeProc, r *http.Request) error) http.HandlerFunc {
		return d.act(func(ctx context.Context, r *http.Request) error {
			if d.bridges == nil {
				return errors.New("no such app")
			}
			p := d.bridges.Get(r.PathValue("network"))
			if p == nil {
				return errors.New("no such app")
			}
			return f(ctx, p, r)
		})
	}
	// open starts the app's bridge, and goes on to the choice of sign-in once it is up.
	mux.HandleFunc("POST /bridge/{network}/open", d.auth.Require(func(w http.ResponseWriter, r *http.Request) {
		p := d.bridges.Get(r.PathValue("network"))
		if p == nil {
			http.NotFound(w, r)
			return
		}
		d.bridges.Ensure(p)
		http.Redirect(w, r, "/?add="+p.network.ID+"#app-"+p.network.ID, http.StatusSeeOther)
	}))
	mux.HandleFunc("POST /bridge/{network}/start", bridge(func(ctx context.Context, p *bridgeProc, r *http.Request) error {
		_, err := p.StartLogin(ctx, r.PostFormValue("flow"))
		return err
	}))
	mux.HandleFunc("POST /bridge/{network}/submit", bridge(func(ctx context.Context, p *bridgeProc, r *http.Request) error {
		if err := r.ParseForm(); err != nil {
			return err
		}
		st, err := p.Login(ctx)
		if err != nil || st == nil || st.Step == nil {
			return errors.New("the sign-in ended; start it again")
		}
		values := map[string]string{}
		for k, v := range r.PostForm {
			if strings.HasPrefix(k, "f_") && len(v) > 0 {
				values[strings.TrimPrefix(k, "f_")] = v[0]
			}
		}
		if st.Step.Type == "cookies" && st.Step.Cookies != nil {
			values = cookieValues(st.Step.Cookies.Fields, values, r.PostFormValue("cookie_header"))
		}
		return p.Submit(ctx, values)
	}))
	mux.HandleFunc("POST /bridge/{network}/cancel", bridge(func(ctx context.Context, p *bridgeProc, r *http.Request) error {
		return p.Cancel(ctx)
	}))
	mux.HandleFunc("POST /bridge/{network}/logout", bridge(func(ctx context.Context, p *bridgeProc, r *http.Request) error {
		return p.Logout(ctx, r.PostFormValue("account"))
	}))
	mux.HandleFunc("GET /bridge/{network}/qr.png", d.auth.Require(func(w http.ResponseWriter, r *http.Request) {
		p := d.bridges.Get(r.PathValue("network"))
		if p == nil {
			http.NotFound(w, r)
			return
		}
		st, err := p.Login(r.Context())
		if err != nil || st == nil || st.Step == nil || st.Step.DisplayWait == nil || st.Step.DisplayWait.Data == "" {
			http.NotFound(w, r)
			return
		}
		png, err := qrcode.Encode(st.Step.DisplayWait.Data, qrcode.Medium, 512)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(png)
	}))
}
