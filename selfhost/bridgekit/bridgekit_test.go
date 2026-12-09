package bridgekit

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.mau.fi/util/configupgrade"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"

	"github.com/ConnectChats/ConnectChats/go/seal"
)

// A made-up chat network: one sign-in flow with a QR code, one chat, and messages the test sends.
type fakeNet struct {
	br      *bridgev2.Bridge
	scanned chan struct{}
}

func (n *fakeNet) Init(br *bridgev2.Bridge)        { n.br = br }
func (n *fakeNet) Start(ctx context.Context) error { return nil }
func (n *fakeNet) GetName() bridgev2.BridgeName {
	return bridgev2.BridgeName{DisplayName: "Fake", NetworkID: "fake", BeeperBridgeType: "fake"}
}
func (n *fakeNet) GetDBMetaTypes() database.MetaTypes { return database.MetaTypes{} }
func (n *fakeNet) GetCapabilities() *bridgev2.NetworkGeneralCapabilities {
	return &bridgev2.NetworkGeneralCapabilities{}
}
func (n *fakeNet) GetConfig() (string, any, configupgrade.Upgrader) { return "", nil, nil }
func (n *fakeNet) GetBridgeInfoVersion() (int, int)                 { return 1, 1 }
func (n *fakeNet) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	login.Client = &fakeClient{login: login}
	return nil
}
func (n *fakeNet) GetLoginFlows() []bridgev2.LoginFlow {
	return []bridgev2.LoginFlow{{ID: "qr", Name: "QR code"}}
}
func (n *fakeNet) CreateLogin(ctx context.Context, user *bridgev2.User, flowID string) (bridgev2.LoginProcess, error) {
	return &fakeLogin{net: n, user: user}, nil
}

type fakeLogin struct {
	net  *fakeNet
	user *bridgev2.User
}

func (l *fakeLogin) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: "qr", Instructions: "Scan it",
		DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: bridgev2.LoginDisplayTypeQR, Data: "fake-qr"}}, nil
}
func (l *fakeLogin) Cancel() {}
func (l *fakeLogin) Wait(ctx context.Context) (*bridgev2.LoginStep, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-l.net.scanned:
	}
	login, err := l.user.NewLogin(ctx, &database.UserLogin{ID: "me", RemoteName: "Fake Me"}, &bridgev2.NewLoginParams{DeleteOnConflict: true})
	if err != nil {
		return nil, err
	}
	go login.Client.Connect(login.Log.WithContext(context.Background()))
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeComplete, StepID: "done",
		CompleteParams: &bridgev2.LoginCompleteParams{UserLoginID: login.ID, UserLogin: login}}, nil
}

type fakeClient struct{ login *bridgev2.UserLogin }

func (c *fakeClient) Connect(ctx context.Context) {
	c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnected})
}
func (c *fakeClient) Disconnect()                                             {}
func (c *fakeClient) IsLoggedIn() bool                                        { return true }
func (c *fakeClient) LogoutRemote(ctx context.Context)                        {}
func (c *fakeClient) IsThisUser(ctx context.Context, u networkid.UserID) bool { return u == "me" }
func (c *fakeClient) GetChatInfo(ctx context.Context, portal *bridgev2.Portal) (*bridgev2.ChatInfo, error) {
	name := "Trip"
	return &bridgev2.ChatInfo{Name: &name, Members: &bridgev2.ChatMemberList{IsFull: true, Members: []bridgev2.ChatMember{
		{EventSender: bridgev2.EventSender{IsFromMe: true, Sender: "me"}},
		{EventSender: bridgev2.EventSender{Sender: "sophie"}},
	}}}, nil
}
func (c *fakeClient) GetUserInfo(ctx context.Context, ghost *bridgev2.Ghost) (*bridgev2.UserInfo, error) {
	name := map[networkid.UserID]string{"sophie": "Sophie Martin", "me": "Fake Me"}[ghost.ID]
	return &bridgev2.UserInfo{Name: &name}, nil
}
func (c *fakeClient) GetCapabilities(ctx context.Context, portal *bridgev2.Portal) *event.RoomFeatures {
	return &event.RoomFeatures{}
}
func (c *fakeClient) HandleMatrixMessage(ctx context.Context, msg *bridgev2.MatrixMessage) (*bridgev2.MatrixMessageResponse, error) {
	return nil, errors.New("read only")
}

const testSchema = `
drop schema if exists public cascade; drop schema if exists bridge_fake cascade; create schema public;
create table users (user_id text primary key, data_public_key text, wrapped_data_key text, created_at timestamptz not null default now());
create table key_epochs (id bigserial primary key, user_id text not null references users (user_id), eph_public text not null, created_at timestamptz not null default now());
create table chats (chat_id text primary key, network text not null, title text not null, kind text not null, updated_at timestamptz not null default now());
create table messages (chat_id text not null references chats (chat_id), event_id text not null, sender_name text not null, sent_at timestamptz not null, edited_at timestamptz,
	epoch_id bigint not null references key_epochs (id), body text not null, primary key (chat_id, event_id));`

func TestBridgeToSealedMessages(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(ctx, testSchema); err != nil {
		t.Fatal(err)
	}
	priv, _ := ecdh.X25519().GenerateKey(rand.Reader)
	pub := b64.EncodeToString(priv.PublicKey().Bytes())
	if _, err := db.Exec(ctx, `insert into users (user_id, data_public_key) values ('owner', $1)`, pub); err != nil {
		t.Fatal(err)
	}

	net := &fakeNet{scanned: make(chan struct{})}
	br, sk, err := startBridge(ctx, Options{Network: "fake", Connector: net}, url)
	if err != nil {
		t.Fatal(err)
	}
	defer br.StopWithTimeout(2 * time.Second)
	a := &api{br: br, sink: sk, token: "a-token-of-enough-length", logins: map[string]*loginSession{}}
	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	call := func(method, path string, body any, out any) int {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, _ := http.NewRequest(method, srv.URL+path, &buf)
		req.Header.Set("Authorization", "Bearer a-token-of-enough-length")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if out != nil {
			_ = json.NewDecoder(resp.Body).Decode(out)
		}
		return resp.StatusCode
	}

	// The API takes only the main process's token.
	req, _ := http.NewRequest("GET", srv.URL+"/flows", nil)
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token: %d", resp.StatusCode)
	}
	var flows []bridgev2.LoginFlow
	if call("GET", "/flows", nil, &flows); len(flows) != 1 || flows[0].ID != "qr" {
		t.Fatalf("flows %+v", flows)
	}

	// Sign in: the QR step, then, once scanned, the account.
	var st LoginState
	if code := call("POST", "/logins", map[string]string{"flow": "qr"}, &st); code != 200 || st.Step == nil || st.Step.DisplayAndWaitParams.Data != "fake-qr" {
		t.Fatalf("start sign-in %d %+v", code, st)
	}
	close(net.scanned)
	waitFor(t, func() bool {
		call("GET", "/logins/"+st.ID, nil, &st)
		return st.Step != nil && st.Step.Type == bridgev2.LoginStepTypeComplete
	})
	var accounts []Account
	waitFor(t, func() bool {
		call("GET", "/accounts", nil, &accounts)
		return len(accounts) == 1 && accounts[0].State == string(status.StateConnected)
	})
	if accounts[0].Name != "Fake Me" {
		t.Fatalf("accounts %+v", accounts)
	}

	// Messages arrive: a new one, an edit of it, one from the owner, and one that is deleted.
	login, _ := br.GetExistingUserLoginByID(ctx, "me")
	key := networkid.PortalKey{ID: "chat1", Receiver: "me"}
	text := func(id networkid.MessageID, from networkid.UserID, body string, at time.Time) *simplevent.Message[string] {
		return &simplevent.Message[string]{
			EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventMessage, PortalKey: key, CreatePortal: true, Timestamp: at,
				Sender: bridgev2.EventSender{Sender: from, IsFromMe: from == "me"}},
			ID: id, Data: body,
			ConvertMessageFunc: func(ctx context.Context, p *bridgev2.Portal, i bridgev2.MatrixAPI, data string) (*bridgev2.ConvertedMessage, error) {
				return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgText, Body: data}}}}, nil
			},
		}
	}
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	br.QueueRemoteEvent(login, text("m1", "sophie", "Café Lumen", at))
	br.QueueRemoteEvent(login, &simplevent.Message[string]{
		EventMeta:     simplevent.EventMeta{Type: bridgev2.RemoteEventEdit, PortalKey: key, Sender: bridgev2.EventSender{Sender: "sophie"}, Timestamp: at.Add(time.Minute)},
		TargetMessage: "m1", Data: "Café Lumen, by the window",
		ConvertEditFunc: func(ctx context.Context, p *bridgev2.Portal, i bridgev2.MatrixAPI, existing []*database.Message, data string) (*bridgev2.ConvertedEdit, error) {
			return &bridgev2.ConvertedEdit{ModifiedParts: []*bridgev2.ConvertedEditPart{{Part: existing[0], Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgText, Body: data}}}}, nil
		},
	})
	br.QueueRemoteEvent(login, text("m2", "me", "See you there", at.Add(2*time.Minute)))
	br.QueueRemoteEvent(login, text("m3", "sophie", "oops", at.Add(3*time.Minute)))
	br.QueueRemoteEvent(login, &simplevent.MessageRemove{EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventMessageRemove, PortalKey: key, Sender: bridgev2.EventSender{Sender: "sophie"}}, TargetMessage: "m3"})

	type row struct{ chat, title, kind, sender, text string }
	read := func() []row {
		rows, err := db.Query(ctx, `select c.chat_id, c.title, c.kind, m.sender_name, m.body, m.event_id, e.eph_public, m.edited_at is not null
			from messages m join chats c using (chat_id) join key_epochs e on e.id = m.epoch_id order by m.sent_at`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []row
		for rows.Next() {
			var r row
			var body, eventID, eph string
			var edited bool
			if err := rows.Scan(&r.chat, &r.title, &r.kind, &r.sender, &body, &eventID, &eph, &edited); err != nil {
				t.Fatal(err)
			}
			k, err := seal.OpenEpoch(priv.Bytes(), pub, eph)
			if err != nil {
				t.Fatal(err)
			}
			if r.text, err = k.Open(seal.MessageAAD(r.chat, eventID), body); err != nil {
				t.Fatalf("message does not open: %v", err)
			}
			out = append(out, r)
		}
		return out
	}
	var got []row
	waitFor(t, func() bool {
		got = read()
		return len(got) == 2 && got[0].text == "Café Lumen, by the window"
	})
	if got[0].title != "Trip" || got[0].sender != "Sophie Martin" || got[1].sender != "Me" || got[1].text != "See you there" || got[0].chat[:5] != "fake:" {
		t.Fatalf("rows %+v", got)
	}
	var leaked bool
	_ = db.QueryRow(ctx, `select exists (select 1 from messages where body like '%Lumen%')`).Scan(&leaked)
	if leaked {
		t.Fatal("plain text stored")
	}

	// Signing out ends the account.
	if code := call("POST", "/accounts/me/logout", nil, nil); code != 200 {
		t.Fatalf("logout %d", code)
	}
	waitFor(t, func() bool {
		call("GET", "/accounts", nil, &accounts)
		return len(accounts) == 0
	})
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if ok() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("timed out after " + strconv.Itoa(10) + "s")
}

func TestScoped(t *testing.T) {
	for in, want := range map[string]string{
		"SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_name=$1)":                     "SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name=$1)",
		"SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name=$1 AND column_name=$2)": "SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema() AND table_name=$1 AND column_name=$2)",
		"SELECT * FROM portal WHERE id=$1": "SELECT * FROM portal WHERE id=$1",
	} {
		if got := scoped(in); got != want {
			t.Errorf("scoped(%q) = %q", in, got)
		}
	}
}
