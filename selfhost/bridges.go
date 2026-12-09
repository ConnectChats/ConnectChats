package main

// The chat apps beyond WhatsApp, Telegram and Slack run as bridge programs (bridges/<network>, built into
// bridge-<network> beside this binary): mautrix's connectors, unchanged, around bridgekit. This process starts
// each one it finds, restarts it when it stops, and talks to it over its local API for sign-in.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Network is a chat app a bridge connects, as the dashboard shows it.
type Network struct {
	ID    string
	Name  string
	Logo  string
	About string
}

var networks = map[string]Network{
	"discord":   {"discord", "Discord", "discord.webp", "Servers, group DMs and direct messages"},
	"signal":    {"signal", "Signal", "signal.webp", "Linked as a device, like Signal Desktop"},
	"instagram": {"instagram", "Instagram", "instagram.webp", "Direct messages"},
	"messenger": {"messenger", "Messenger", "messenger.webp", "Facebook Messenger chats"},
	"x":         {"x", "X", "x.webp", "Direct messages"},
	"bluesky":   {"bluesky", "Bluesky", "bluesky.svg", "Direct messages"},
	"gmessages": {"gmessages", "Google Messages", "google-messages.webp", "SMS and RCS from your Android phone"},
	"linkedin":  {"linkedin", "LinkedIn", "linkedin.webp", "Messages"},
	"line":      {"line", "LINE", "line.webp", "Chats and groups"},
}

type bridgeProc struct {
	network Network
	path    string
	listen  string
	token   string
	client  *http.Client

	mu      sync.Mutex
	wanted  bool // started: it has accounts, or someone is linking one
	running bool
	lastErr string
	login   string // the sign-in in progress, if any
}

// Bridges starts and reaches the bridge programs. A bridge runs only once it is used, so an instance that links
// two chat apps does not keep nine programs in memory.
type Bridges struct {
	list  []*bridgeProc
	byID  map[string]*bridgeProc
	dbURL string
	store *Store
	ctx   context.Context
}

// FindBridges looks for bridge-<network> programs in dir.
func FindBridges(dir, dbURL string, store *Store) *Bridges {
	b := &Bridges{byID: map[string]*bridgeProc{}, dbURL: dbURL, store: store}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		id, ok := strings.CutPrefix(e.Name(), "bridge-")
		n, known := networks[id]
		if !ok || !known || e.IsDir() {
			continue
		}
		tok := make([]byte, 24)
		_, _ = rand.Read(tok)
		p := &bridgeProc{network: n, path: filepath.Join(dir, e.Name()),
			token: fmt.Sprintf("%x", tok), client: &http.Client{Timeout: 60 * time.Second}}
		b.list = append(b.list, p)
		b.byID[id] = p
	}
	sort.Slice(b.list, func(i, j int) bool { return b.list[i].network.Name < b.list[j].network.Name })
	return b
}

func (b *Bridges) Get(id string) *bridgeProc { return b.byID[id] }
func (b *Bridges) All() []*bridgeProc        { return b.list }

// Run starts the bridges that have linked accounts, and keeps them running until ctx ends.
func (b *Bridges) Run(ctx context.Context) {
	b.ctx = ctx
	for _, p := range b.list {
		if b.store == nil || b.store.bridgeHasLogins(ctx, p.network.ID) {
			b.Ensure(p)
		}
	}
}

// Ensure starts a bridge if it is not started yet.
func (b *Bridges) Ensure(p *bridgeProc) {
	p.mu.Lock()
	start := !p.wanted
	p.wanted = true
	p.mu.Unlock()
	if start && b.ctx != nil {
		go p.supervise(b.ctx, b.dbURL)
	}
}

func (p *bridgeProc) supervise(ctx context.Context, dbURL string) {
	wait := 2 * time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := p.runOnce(ctx, dbURL)
		p.mu.Lock()
		p.running = false
		if err != nil && ctx.Err() == nil {
			p.lastErr = err.Error()
		}
		p.mu.Unlock()
		if time.Since(started) > 5*time.Minute {
			wait = 2 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, 2*time.Minute)
	}
}

func (p *bridgeProc) runOnce(ctx context.Context, dbURL string) error {
	listen, err := freeAddress()
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.listen = listen
	p.mu.Unlock()
	cmd := exec.CommandContext(ctx, p.path)
	cmd.Env = append(os.Environ(), "DATABASE_URL="+dbURL, "BRIDGE_TOKEN="+p.token, "BRIDGE_LISTEN="+listen)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 15 * time.Second
	childOfThisProcess(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	var last string
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 64<<10), 1<<20)
	for scan.Scan() {
		line := scan.Text()
		os.Stderr.WriteString("[" + p.network.ID + "] " + line + "\n")
		if strings.Contains(line, "bridge ready") {
			p.mu.Lock()
			p.running, p.lastErr = true, ""
			p.mu.Unlock()
		}
		if strings.Contains(line, "ERR") || strings.Contains(line, "level=ERROR") {
			last = line
		}
	}
	err = cmd.Wait()
	if err != nil && last != "" {
		return errors.New(last)
	}
	return err
}

// Status is a bridge's process state, for the dashboard.
func (p *bridgeProc) Status() (wanted, running bool, lastErr string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.wanted, p.running, p.lastErr
}

func (p *bridgeProc) pending() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.login
}

func (p *bridgeProc) setPending(id string) {
	p.mu.Lock()
	p.login = id
	p.mu.Unlock()
}

func (p *bridgeProc) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	p.mu.Lock()
	listen := p.listen
	p.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, method, "http://"+listen+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s is not running yet; try again in a moment", p.network.Name)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return errors.New(e.Error)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// The shapes of the bridge API (bridgekit/api.go), as far as the dashboard reads them.

type LoginFlow struct {
	ID          string `json:"id"`
	Name        Text   `json:"name"`
	Description Text   `json:"description"`
}

type Account struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	State   string `json:"state"`
	Message string `json:"message"`
}

// Text is a connector's text: older connectors send a string, newer ones {"key", "text"}.
type Text string

func (t *Text) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*t = Text(s)
		return nil
	}
	var o struct {
		Text string `json:"text"`
	}
	err := json.Unmarshal(b, &o)
	*t = Text(o.Text)
	return err
}

type InputField struct {
	Type         string   `json:"type"`
	ID           string   `json:"id"`
	Name         Text     `json:"name"`
	Description  Text     `json:"description"`
	DefaultValue string   `json:"default_value"`
	Optional     bool     `json:"optional"`
	Options      []string `json:"options"`
}

type CookieField struct {
	ID       string `json:"id"`
	Required bool   `json:"required"`
	Sources  []struct {
		Type string `json:"type"`
		Name string `json:"name"`
	} `json:"sources"`
}

type LoginStep struct {
	Type         string `json:"type"`
	StepID       string `json:"step_id"`
	Instructions Text   `json:"instructions"`
	DisplayWait  *struct {
		Type string `json:"type"`
		Data string `json:"data"`
	} `json:"display_and_wait"`
	UserInput *struct {
		Fields []InputField `json:"fields"`
	} `json:"user_input"`
	Cookies *struct {
		URL    string        `json:"url"`
		Fields []CookieField `json:"fields"`
	} `json:"cookies"`
}

type LoginState struct {
	ID    string     `json:"id"`
	Step  *LoginStep `json:"step"`
	Error string     `json:"error"`
}

func (p *bridgeProc) Flows(ctx context.Context) ([]LoginFlow, error) {
	var out []LoginFlow
	return out, p.call(ctx, "GET", "/flows", nil, &out)
}

func (p *bridgeProc) Accounts(ctx context.Context) ([]Account, error) {
	var out []Account
	return out, p.call(ctx, "GET", "/accounts", nil, &out)
}

func (p *bridgeProc) StartLogin(ctx context.Context, flow string) (LoginState, error) {
	var st LoginState
	err := p.call(ctx, "POST", "/logins", map[string]string{"flow": flow}, &st)
	if err == nil {
		p.setPending(st.ID)
	}
	return st, err
}

func (p *bridgeProc) Login(ctx context.Context) (*LoginState, error) {
	id := p.pending()
	if id == "" {
		return nil, nil
	}
	var st LoginState
	if err := p.call(ctx, "GET", "/logins/"+id, nil, &st); err != nil {
		p.setPending("")
		return nil, err
	}
	if st.Step != nil && st.Step.Type == "complete" {
		p.setPending("")
	}
	return &st, nil
}

func (p *bridgeProc) Submit(ctx context.Context, values map[string]string) error {
	id := p.pending()
	if id == "" {
		return errors.New("no sign-in in progress")
	}
	var st LoginState
	if err := p.call(ctx, "POST", "/logins/"+id+"/submit", values, &st); err != nil {
		return err
	}
	if st.Error != "" {
		return errors.New(st.Error)
	}
	return nil
}

func (p *bridgeProc) Cancel(ctx context.Context) error {
	id := p.pending()
	p.setPending("")
	if id == "" {
		return nil
	}
	return p.call(ctx, "POST", "/logins/"+id+"/cancel", nil, nil)
}

func (p *bridgeProc) Logout(ctx context.Context, account string) error {
	return p.call(ctx, "POST", "/accounts/"+account+"/logout", nil, nil)
}

// cookieValues fills the cookie fields of a step from a pasted Cookie header ("a=1; b=2"), for the fields left
// empty in the form.
func cookieValues(fields []CookieField, form map[string]string, header string) map[string]string {
	jar := map[string]string{}
	header = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(header), "Cookie:"))
	for _, part := range strings.Split(header, ";") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok {
			jar[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	out := map[string]string{}
	for _, f := range fields {
		if v := strings.TrimSpace(form[f.ID]); v != "" {
			out[f.ID] = v
			continue
		}
		for _, s := range f.Sources {
			if v, ok := jar[s.Name]; ok && s.Type == "cookie" {
				out[f.ID] = v
				break
			}
		}
	}
	return out
}

// freeAddress gives a local address no program listens on now, for a bridge's API.
func freeAddress() (string, error) {
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		return "", err
	}
	defer ln.Close()
	return ln.Addr().String(), nil
}
