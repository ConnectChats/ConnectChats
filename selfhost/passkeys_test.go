package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

// authenticator is a software passkey: what a phone or a laptop does when asked to make or use one.
type authenticator struct {
	t      *testing.T
	key    *ecdsa.PrivateKey
	id     []byte
	handle []byte
	count  uint32
}

func newAuthenticator(t *testing.T) *authenticator {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &authenticator{t: t, key: key, id: id}
}

func (a *authenticator) clientData(kind, challenge, origin string) []byte {
	b, _ := json.Marshal(map[string]string{"type": kind, "challenge": challenge, "origin": origin})
	return b
}

func (a *authenticator) authData(rpID string, flags byte, attested []byte) []byte {
	rpHash := sha256.Sum256([]byte(rpID))
	a.count++
	out := append(rpHash[:], flags)
	out = binary.BigEndian.AppendUint32(out, a.count)
	return append(out, attested...)
}

// create answers navigator.credentials.create with the options the server sent.
func (a *authenticator) create(options json.RawMessage, origin string) []byte {
	var o struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
			RP        struct {
				ID string `json:"id"`
			} `json:"rp"`
			User struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(options, &o); err != nil {
		a.t.Fatal(err)
	}
	a.handle, _ = b64.DecodeString(o.PublicKey.User.ID)
	x, y := a.key.PublicKey.X.FillBytes(make([]byte, 32)), a.key.PublicKey.Y.FillBytes(make([]byte, 32))
	cose, _ := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
	attested := make([]byte, 16) // AAGUID
	attested = binary.BigEndian.AppendUint16(attested, uint16(len(a.id)))
	attested = append(append(attested, a.id...), cose...)
	authData := a.authData(o.PublicKey.RP.ID, 0x45, attested) // user present, user verified, attested data
	att, _ := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": authData})
	body, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(a.id), "rawId": b64.EncodeToString(a.id), "type": "public-key",
		"response": map[string]string{
			"clientDataJSON":    b64.EncodeToString(a.clientData("webauthn.create", o.PublicKey.Challenge, origin)),
			"attestationObject": b64.EncodeToString(att),
		},
	})
	return body
}

// get answers navigator.credentials.get.
func (a *authenticator) get(options json.RawMessage, origin string) []byte {
	var o struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
			RPID      string `json:"rpId"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(options, &o); err != nil {
		a.t.Fatal(err)
	}
	clientData := a.clientData("webauthn.get", o.PublicKey.Challenge, origin)
	authData := a.authData(o.PublicKey.RPID, 0x05, nil)
	digest := sha256.Sum256(clientData)
	signed := sha256.Sum256(append(append([]byte{}, authData...), digest[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, a.key, signed[:])
	body, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(a.id), "rawId": b64.EncodeToString(a.id), "type": "public-key",
		"response": map[string]string{
			"clientDataJSON":    b64.EncodeToString(clientData),
			"authenticatorData": b64.EncodeToString(authData),
			"signature":         b64.EncodeToString(sig),
			"userHandle":        b64.EncodeToString(a.handle),
		},
	})
	return body
}

type browser struct {
	t      *testing.T
	base   string
	client *http.Client
}

func newBrowser(t *testing.T, base string) *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: t, base: base, client: &http.Client{Jar: jar}}
}

func (b *browser) post(path string, body []byte) (int, map[string]json.RawMessage) {
	b.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, b.base+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]json.RawMessage{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (b *browser) page() string {
	resp, err := b.client.Get(b.base + "/")
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

func (b *browser) register(a *authenticator, token string) int {
	b.t.Helper()
	in, _ := json.Marshal(map[string]string{"token": token})
	code, begin := b.post("/passkey/register/begin", in)
	if code != 200 {
		b.t.Logf("register begin: %s", begin["error"])
		return code
	}
	var ceremony string
	_ = json.Unmarshal(begin["ceremony"], &ceremony)
	code, out := b.post("/passkey/register/finish?ceremony="+ceremony, a.create(begin["options"], b.base))
	if code != 200 {
		b.t.Logf("register finish: %s", out["error"])
	}
	return code
}

func (b *browser) login(a *authenticator) int {
	b.t.Helper()
	code, begin := b.post("/passkey/login/begin", nil)
	if code != 200 {
		return code
	}
	var ceremony string
	_ = json.Unmarshal(begin["ceremony"], &ceremony)
	code, _ = b.post("/passkey/login/finish?ceremony="+ceremony, a.get(begin["options"], b.base))
	return code
}

func TestPasskeys(t *testing.T) {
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
	srv := httptest.NewServer(routes(store, &Dashboard{auth: auth, passkeys: NewPasskeys(store, auth, ""), store: store, whatsapp: wa, slack: NewSlack(store)}, token, 100))
	defer srv.Close()
	srv.URL = localhostURL(srv.URL) // WebAuthn takes a domain, not an address

	owner, phone, stranger := newAuthenticator(t), newAuthenticator(t), newAuthenticator(t)
	b := newBrowser(t, srv.URL)
	if page := b.page(); !strings.Contains(page, "Create your passkey") {
		t.Fatal("a fresh instance does not ask for the first passkey")
	}
	// The first passkey needs the access token.
	if code := b.register(owner, ""); code != http.StatusForbidden {
		t.Fatalf("first passkey without the token: %d", code)
	}
	if code := b.register(owner, "wrong"); code != http.StatusForbidden {
		t.Fatalf("first passkey with a wrong token: %d", code)
	}
	if code := b.register(owner, token); code != 200 {
		t.Fatalf("first passkey: %d", code)
	}
	if page := b.page(); !strings.Contains(page, `id="passkeys"`) || !strings.Contains(page, "Passkey on") {
		t.Fatal("not signed in after making the passkey")
	}
	// Signed in, another passkey needs no token.
	if code := b.register(phone, ""); code != 200 {
		t.Fatalf("second passkey: %d", code)
	}

	// A new browser signs in with either passkey, and not with one this instance does not know.
	fresh := newBrowser(t, srv.URL)
	if page := fresh.page(); !strings.Contains(page, "Sign in with a passkey") || strings.Contains(page, "Chat apps") {
		t.Fatal("signed-out page")
	}
	if code := fresh.login(stranger); code == 200 {
		t.Fatal("an unknown passkey signed in")
	}
	if code := fresh.login(phone); code != 200 {
		t.Fatalf("sign in: %d", code)
	}
	if !strings.Contains(fresh.page(), `id="passkeys"`) {
		t.Fatal("not signed in")
	}
	// Signed out, adding a passkey needs the token again (the recovery path).
	other := newBrowser(t, srv.URL)
	if code := other.register(stranger, ""); code != http.StatusForbidden {
		t.Fatalf("passkey added while signed out without the token: %d", code)
	}
	if code := other.register(stranger, token); code != 200 {
		t.Fatalf("recovery: %d", code)
	}

	keys, _ := store.Passkeys(ctx)
	if len(keys) != 3 {
		t.Fatalf("%d passkeys", len(keys))
	}
	for _, k := range keys[1:] {
		if err := store.DeletePasskey(ctx, k.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.DeletePasskey(ctx, keys[0].ID); err == nil {
		t.Fatal("the last passkey was removed")
	}
	if code := newBrowser(t, srv.URL).login(owner); code != 200 {
		t.Fatalf("sign in with the kept passkey: %d", code)
	}
}

// localhostURL gives a test server's URL with its host named localhost.
func localhostURL(raw string) string {
	u, _ := url.Parse(raw)
	return "http://localhost:" + u.Port()
}
