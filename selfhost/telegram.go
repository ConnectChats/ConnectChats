package main

// The Telegram connector: signs in to your own Telegram account (phone number, login code, and your cloud
// password when you have one), through gotd, and stores every private chat, group and channel you are in.
// Telegram requires an API ID and hash for that, which you make once at https://my.telegram.org.
//
// The session is stored sealed (secrets.go). New messages arrive as updates; at every start the newest
// messages of your recent chats are fetched, which also fills in what arrived while the instance was down.

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

const (
	telegramSessionKey = "telegram_session"
	backfillChats      = 50
	backfillMessages   = 100
)

type Telegram struct {
	status
	appID   int
	appHash string
	store   *Store

	mu         sync.Mutex
	client     *telegram.Client
	phone      string
	codeHash   string
	authorized chan struct{}
	restart    context.CancelFunc
}

func NewTelegram(appID int, appHash string, st *Store) *Telegram {
	t := &Telegram{appID: appID, appHash: appHash, store: st, authorized: make(chan struct{}, 1)}
	t.set(stateConnecting, "")
	return t
}

// sealedSession keeps gotd's session in the settings table, sealed.
type sealedSession struct{ store *Store }

func (s sealedSession) LoadSession(ctx context.Context) ([]byte, error) {
	data, err := s.store.Secret(ctx, telegramSessionKey)
	if err == nil && data == nil {
		return nil, session.ErrNotFound
	}
	return data, err
}

func (s sealedSession) StoreSession(ctx context.Context, data []byte) error {
	return s.store.SetSecret(ctx, telegramSessionKey, data)
}

// Run keeps a client connected until ctx ends. A gotd client runs once, so each attempt makes a new one.
func (t *Telegram) Run(ctx context.Context) {
	for ctx.Err() == nil {
		runCtx, cancel := context.WithCancel(ctx)
		t.mu.Lock()
		t.restart = cancel
		t.mu.Unlock()
		err := t.runOnce(runCtx)
		restarted := runCtx.Err() != nil && ctx.Err() == nil
		cancel()
		if ctx.Err() != nil {
			return
		}
		if restarted {
			continue
		}
		slog.Error("telegram", "err", err)
		t.set(stateError, errText(err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}

func errText(err error) string {
	if err == nil {
		return "the connection closed"
	}
	return err.Error()
}

func (t *Telegram) runOnce(ctx context.Context) error {
	dispatcher := tg.NewUpdateDispatcher()
	gaps := updates.New(updates.Config{Handler: dispatcher})
	client := telegram.NewClient(t.appID, t.appHash, telegram.Options{SessionStorage: sealedSession{t.store}, UpdateHandler: gaps})
	save := func(ctx context.Context, e tg.Entities, m tg.MessageClass) error {
		if in, ok := tgIncoming(e, m); ok {
			if err := t.store.Save(ctx, in); err != nil {
				slog.Error("telegram: store", "err", err)
			}
		}
		return nil
	}
	dispatcher.OnNewMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateNewMessage) error { return save(ctx, e, u.Message) })
	dispatcher.OnNewChannelMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateNewChannelMessage) error {
		return save(ctx, e, u.Message)
	})
	dispatcher.OnEditMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateEditMessage) error {
		return save(ctx, e, u.Message)
	})
	dispatcher.OnEditChannelMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateEditChannelMessage) error {
		return save(ctx, e, u.Message)
	})
	t.mu.Lock()
	t.client = client
	t.mu.Unlock()

	return client.Run(ctx, func(ctx context.Context) error {
		for {
			st, err := client.Auth().Status(ctx)
			if err != nil {
				return err
			}
			if st.Authorized {
				break
			}
			t.mu.Lock()
			waiting := t.codeHash != ""
			t.mu.Unlock()
			if !waiting {
				t.set(stateOff, "")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.authorized:
			}
		}
		self, err := client.Self(ctx)
		if err != nil {
			return err
		}
		t.setAccount(joinNonEmpty(" ", self.FirstName, self.LastName, phoneOf(self)))
		t.set(stateConnected, "")
		go t.backfill(ctx, client.API())
		return gaps.Run(ctx, client.API(), self.ID, updates.AuthOptions{})
	})
}

func phoneOf(u *tg.User) string {
	if u.Phone == "" {
		return ""
	}
	return "(+" + u.Phone + ")"
}

func (t *Telegram) current() (*telegram.Client, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.client == nil {
		return nil, errors.New("Telegram is still starting; try again in a few seconds")
	}
	return t.client, nil
}

// SendCode asks Telegram to send a login code to the account with this phone number.
func (t *Telegram) SendCode(ctx context.Context, phone string) error {
	client, err := t.current()
	if err != nil {
		return err
	}
	phone = strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r == '+' {
			return r
		}
		return -1
	}, phone)
	sent, err := client.Auth().SendCode(ctx, phone, auth.SendCodeOptions{})
	if err != nil {
		return err
	}
	code, ok := sent.(*tg.AuthSentCode)
	if !ok {
		return errors.New("Telegram did not send a code; try again")
	}
	t.mu.Lock()
	t.phone, t.codeHash = phone, code.PhoneCodeHash
	t.mu.Unlock()
	t.set(statePairing, "code")
	return nil
}

// SignIn finishes signing in with the code Telegram sent, or asks for the cloud password next.
func (t *Telegram) SignIn(ctx context.Context, code string) error {
	client, err := t.current()
	if err != nil {
		return err
	}
	t.mu.Lock()
	phone, hash := t.phone, t.codeHash
	t.mu.Unlock()
	if hash == "" {
		return errors.New("ask for a code first")
	}
	_, err = client.Auth().SignIn(ctx, phone, strings.TrimSpace(code), hash)
	if errors.Is(err, auth.ErrPasswordAuthNeeded) {
		t.set(statePairing, "password")
		return nil
	}
	if err != nil {
		return err
	}
	t.signedIn()
	return nil
}

// Password finishes signing in to an account with two-step verification.
func (t *Telegram) Password(ctx context.Context, password string) error {
	client, err := t.current()
	if err != nil {
		return err
	}
	if _, err := client.Auth().Password(ctx, password); err != nil {
		return err
	}
	t.signedIn()
	return nil
}

func (t *Telegram) signedIn() {
	t.mu.Lock()
	t.phone, t.codeHash = "", ""
	t.mu.Unlock()
	t.set(stateConnecting, "Signed in. Loading your chats…")
	select {
	case t.authorized <- struct{}{}:
	default:
	}
}

// SignOut ends this instance's Telegram session. Stored messages stay.
func (t *Telegram) SignOut(ctx context.Context) error {
	if client, err := t.current(); err == nil {
		if st, err := client.Auth().Status(ctx); err == nil && st.Authorized {
			if _, err := client.API().AuthLogOut(ctx); err != nil {
				return err
			}
		}
	}
	if err := t.store.SetSecret(ctx, telegramSessionKey, nil); err != nil {
		return err
	}
	t.mu.Lock()
	t.phone, t.codeHash = "", ""
	restart := t.restart
	t.mu.Unlock()
	t.set(stateOff, "")
	if restart != nil {
		restart()
	}
	return nil
}

// backfill fetches the newest messages of the most recent chats that are not stored yet.
func (t *Telegram) backfill(ctx context.Context, api *tg.Client) {
	res, err := api.MessagesGetDialogs(ctx, &tg.MessagesGetDialogsRequest{OffsetPeer: &tg.InputPeerEmpty{}, Limit: backfillChats})
	if err != nil {
		slog.Error("telegram: dialogs", "err", err)
		return
	}
	dialogs, ok := res.AsModified()
	if !ok {
		return
	}
	e := entitiesOf(dialogs.GetUsers(), dialogs.GetChats())
	stored := 0
	for _, d := range dialogs.GetDialogs() {
		dialog, ok := d.(*tg.Dialog)
		if !ok {
			continue
		}
		peer, chatID := inputPeer(e, dialog.Peer), tgChatID(dialog.Peer)
		if peer == nil || chatID == "" {
			continue
		}
		last, err := t.store.LastEventID(ctx, chatID)
		if err != nil || int64(dialog.TopMessage) <= last {
			continue
		}
		var hist tg.MessagesMessagesClass
		for {
			hist, err = api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{Peer: peer, Limit: backfillMessages, MinID: int(last)})
			if d, ok := tgerr.AsFloodWait(err); ok {
				select {
				case <-ctx.Done():
					return
				case <-time.After(d + time.Second):
					continue
				}
			}
			break
		}
		if err != nil {
			slog.Warn("telegram: history", "chat", chatID, "err", err)
			continue
		}
		msgs, ok := hist.AsModified()
		if !ok {
			continue
		}
		he := entitiesOf(msgs.GetUsers(), msgs.GetChats())
		for _, m := range msgs.GetMessages() {
			if in, ok := tgIncoming(he, m); ok {
				if err := t.store.Save(ctx, in); err != nil {
					slog.Error("telegram: store", "err", err)
					return
				}
				stored++
			}
		}
	}
	slog.Info("telegram: recent messages fetched", "messages", stored)
}

func entitiesOf(users []tg.UserClass, chats []tg.ChatClass) tg.Entities {
	e := tg.Entities{Users: map[int64]*tg.User{}, Chats: map[int64]*tg.Chat{}, Channels: map[int64]*tg.Channel{}}
	for _, u := range users {
		if u, ok := u.(*tg.User); ok {
			e.Users[u.ID] = u
		}
	}
	for _, c := range chats {
		switch c := c.(type) {
		case *tg.Chat:
			e.Chats[c.ID] = c
		case *tg.Channel:
			e.Channels[c.ID] = c
		}
	}
	return e
}

func inputPeer(e tg.Entities, p tg.PeerClass) tg.InputPeerClass {
	switch p := p.(type) {
	case *tg.PeerUser:
		if u := e.Users[p.UserID]; u != nil {
			return u.AsInputPeer()
		}
	case *tg.PeerChat:
		if c := e.Chats[p.ChatID]; c != nil {
			return c.AsInputPeer()
		}
	case *tg.PeerChannel:
		if c := e.Channels[p.ChannelID]; c != nil {
			return c.AsInputPeer()
		}
	}
	return nil
}

func tgChatID(p tg.PeerClass) string {
	switch p := p.(type) {
	case *tg.PeerUser:
		return "tg:u" + strconv.FormatInt(p.UserID, 10)
	case *tg.PeerChat:
		return "tg:c" + strconv.FormatInt(p.ChatID, 10)
	case *tg.PeerChannel:
		return "tg:ch" + strconv.FormatInt(p.ChannelID, 10)
	}
	return ""
}

func userName(u *tg.User) string {
	if u == nil {
		return ""
	}
	if n := joinNonEmpty(" ", u.FirstName, u.LastName); n != "" {
		return n
	}
	return u.Username
}

func peerName(e tg.Entities, p tg.PeerClass) string {
	switch p := p.(type) {
	case *tg.PeerUser:
		return userName(e.Users[p.UserID])
	case *tg.PeerChat:
		if c := e.Chats[p.ChatID]; c != nil {
			return c.Title
		}
	case *tg.PeerChannel:
		if c := e.Channels[p.ChannelID]; c != nil {
			return c.Title
		}
	}
	return ""
}

// tgIncoming turns a Telegram message into one to store, or false for service messages and empty ones.
func tgIncoming(e tg.Entities, mc tg.MessageClass) (Incoming, bool) {
	m, ok := mc.(*tg.Message)
	if !ok {
		return Incoming{}, false
	}
	text := strings.TrimSpace(m.Message)
	if kind := tgMediaKind(m.Media); kind != "" {
		text = joinNonEmpty(" ", "["+kind+"]", text)
	}
	chatID := tgChatID(m.PeerID)
	if text == "" || chatID == "" {
		return Incoming{}, false
	}
	kind := "private"
	switch p := m.PeerID.(type) {
	case *tg.PeerChat:
		kind = "group"
	case *tg.PeerChannel:
		kind = "group"
		if c := e.Channels[p.ChannelID]; c != nil && c.Broadcast {
			kind = "channel"
		}
	}
	var sender string
	switch {
	case m.Out:
		sender = "Me"
	case m.PostAuthor != "":
		sender = m.PostAuthor
	case m.FromID != nil:
		sender = peerName(e, m.FromID)
	default:
		sender = peerName(e, m.PeerID) // a private chat's other person, or a channel posting as itself
	}
	if sender == "" {
		sender = "Unknown"
	}
	in := Incoming{
		Network: "telegram", ChatID: chatID, ChatTitle: peerName(e, m.PeerID), ChatKind: kind,
		EventID: strconv.Itoa(m.ID), Sender: sender, SentAt: time.Unix(int64(m.Date), 0).UTC(), Text: text,
	}
	if m.EditDate != 0 {
		edited := time.Unix(int64(m.EditDate), 0).UTC()
		in.EditedAt = &edited
	}
	return in, true
}

func tgMediaKind(media tg.MessageMediaClass) string {
	switch md := media.(type) {
	case *tg.MessageMediaPhoto:
		return "photo"
	case *tg.MessageMediaGeo, *tg.MessageMediaGeoLive, *tg.MessageMediaVenue:
		return "location"
	case *tg.MessageMediaContact:
		return "contact " + joinNonEmpty(" ", md.FirstName, md.LastName)
	case *tg.MessageMediaPoll:
		return "poll: " + md.Poll.Question.Text
	case *tg.MessageMediaDocument:
		doc, ok := md.Document.(*tg.Document)
		if !ok {
			return "file"
		}
		name := ""
		for _, a := range doc.Attributes {
			switch a := a.(type) {
			case *tg.DocumentAttributeAudio:
				if a.Voice {
					return "voice message"
				}
				return "audio"
			case *tg.DocumentAttributeVideo:
				if a.RoundMessage {
					return "video message"
				}
				return "video"
			case *tg.DocumentAttributeSticker:
				return joinNonEmpty(" ", "sticker", a.Alt)
			case *tg.DocumentAttributeAnimated:
				return "GIF"
			case *tg.DocumentAttributeFilename:
				name = a.FileName
			}
		}
		return joinNonEmpty(" ", "file", name)
	}
	return ""
}
