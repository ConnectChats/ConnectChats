package main

import "sync"

// States a connector can be in, as the dashboard shows them.
const (
	stateOff        = "not connected"
	stateConnecting = "connecting"
	statePairing    = "waiting for you"
	stateConnected  = "connected"
	stateError      = "error"
)

// Status is what the dashboard shows for a connector.
type Status struct {
	State   string
	Detail  string // what to do next, or what went wrong
	Account string // the phone number, name or workspace connected
}

type status struct {
	mu sync.Mutex
	s  Status
}

func (st *status) Status() Status {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.s
}

func (st *status) set(state, detail string) {
	st.mu.Lock()
	st.s.State, st.s.Detail = state, detail
	if state == stateOff {
		st.s.Account = ""
	}
	st.mu.Unlock()
}

func (st *status) setAccount(account string) {
	st.mu.Lock()
	st.s.Account = account
	st.mu.Unlock()
}

func joinNonEmpty(sep string, parts ...string) string {
	out := ""
	for _, p := range parts {
		if p == "" {
			continue
		}
		if out != "" {
			out += sep
		}
		out += p
	}
	return out
}

var errNoTelegram = errorString("set TELEGRAM_API_ID and TELEGRAM_API_HASH first")

type errorString string

func (e errorString) Error() string { return string(e) }
