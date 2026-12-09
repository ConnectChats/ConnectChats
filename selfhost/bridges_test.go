package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The supervisor finds a bridge program, starts it only when asked, and reaches its API with its token.
func TestBridgeSupervisor(t *testing.T) {
	dir := t.TempDir()
	build := exec.Command("go", "build", "-o", filepath.Join(dir, "bridge-discord"), "./testdata/fakebridge")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := FindBridges(dir, "postgres://unused", nil)
	if len(b.All()) != 1 || b.Get("discord") == nil {
		t.Fatalf("found %d bridges", len(b.All()))
	}
	p := b.Get("discord")
	b.ctx = ctx // as Run sets it, without starting bridges that have no accounts
	if wanted, _, _ := p.Status(); wanted {
		t.Fatal("started before it was used")
	}
	b.Ensure(p)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, running, _ := p.Status(); running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("bridge did not start")
		}
		time.Sleep(50 * time.Millisecond)
	}
	flows, err := p.Flows(ctx)
	if err != nil || len(flows) != 1 || flows[0].Name != "QR code" {
		t.Fatalf("flows %+v %v", flows, err)
	}
	if _, err := p.StartLogin(ctx, "qr"); err != nil {
		t.Fatal(err)
	}
	st, err := p.Login(ctx)
	if err != nil || st == nil || st.Step.DisplayWait.Data != "fake-qr" || st.Step.Instructions != "Scan it" {
		t.Fatalf("login %+v %v", st, err)
	}
	// The token is the supervisor's: the bridge refuses anyone else.
	p.mu.Lock()
	listen := p.listen
	p.mu.Unlock()
	other := &bridgeProc{network: p.network, listen: listen, token: strings.Repeat("x", 48), client: p.client}
	if _, err := other.Flows(ctx); err == nil {
		t.Fatal("a wrong token reached the bridge")
	}
}
