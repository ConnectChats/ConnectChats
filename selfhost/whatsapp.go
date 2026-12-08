package main

// The WhatsApp connector: links this instance to your WhatsApp as a linked device (the way WhatsApp Web
// does), through whatsmeow. You scan a QR code from the dashboard; WhatsApp then hands over recent history and
// every new message.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type WhatsApp struct {
	status
	store     *Store
	container *sqlstore.Container

	mu      sync.Mutex
	client  *whatsmeow.Client
	qr      string
	groups  map[types.JID]string
	pairing context.CancelFunc
}

func NewWhatsApp(ctx context.Context, st *Store, dbURL string) (*WhatsApp, error) {
	db, err := sql.Open("pgx", dbURL)
	if err != nil {
		return nil, err
	}
	container := sqlstore.NewWithDB(db, "postgres", nil)
	if err := container.Upgrade(ctx); err != nil {
		return nil, fmt.Errorf("whatsapp store: %w", err)
	}
	wa := &WhatsApp{store: st, container: container, groups: map[types.JID]string{}}
	wa.set(stateOff, "")
	return wa, nil
}

// Start reconnects a device that was linked before.
func (wa *WhatsApp) Start(ctx context.Context) {
	device, err := wa.container.GetFirstDevice(ctx)
	if err != nil {
		wa.set(stateError, err.Error())
		return
	}
	if device.ID == nil {
		return
	}
	wa.set(stateConnecting, "")
	client := wa.newClient(device)
	if err := client.Connect(); err != nil {
		wa.set(stateError, err.Error())
	}
}

func (wa *WhatsApp) newClient(device *store.Device) *whatsmeow.Client {
	client := whatsmeow.NewClient(device, nil)
	client.AddEventHandler(func(evt any) { wa.handle(client, evt) })
	wa.mu.Lock()
	wa.client = client
	wa.mu.Unlock()
	return client
}

// QR gives the code to show while pairing, or "".
func (wa *WhatsApp) QR() string {
	wa.mu.Lock()
	defer wa.mu.Unlock()
	return wa.qr
}

// Pair starts linking a new device: the dashboard shows the QR codes it produces until one is scanned.
func (wa *WhatsApp) Pair() error {
	wa.mu.Lock()
	if wa.client != nil && wa.client.IsLoggedIn() {
		wa.mu.Unlock()
		return errors.New("WhatsApp is already connected")
	}
	if wa.pairing != nil {
		wa.pairing()
	}
	old := wa.client
	wa.mu.Unlock()
	if old != nil {
		old.Disconnect()
	}
	device, err := wa.container.GetFirstDevice(context.Background())
	if err != nil {
		return err
	}
	if device.ID != nil {
		// A device whose link was removed on the phone: start over with a fresh one.
		if err := wa.container.DeleteDevice(context.Background(), device); err != nil {
			return err
		}
		device = wa.container.NewDevice()
	}
	client := wa.newClient(device)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	qrs, err := client.GetQRChannel(ctx)
	if err != nil {
		cancel()
		return err
	}
	if err := client.Connect(); err != nil {
		cancel()
		return err
	}
	wa.mu.Lock()
	wa.pairing = cancel
	wa.mu.Unlock()
	wa.set(statePairing, "Scan the code: on your phone, WhatsApp → Settings → Linked devices → Link a device.")
	go func() {
		defer cancel()
		for item := range qrs {
			switch item.Event {
			case "code":
				wa.mu.Lock()
				wa.qr = item.Code
				wa.mu.Unlock()
			case "success":
				wa.clearQR()
				wa.set(stateConnecting, "Linked. Loading your chats…")
			default:
				wa.clearQR()
				if item.Event == "timeout" {
					wa.set(stateOff, "The code expired. Try again.")
				} else if item.Error != nil {
					wa.set(stateError, item.Error.Error())
				} else {
					wa.set(stateError, "pairing failed: "+item.Event)
				}
				client.Disconnect()
			}
		}
	}()
	return nil
}

func (wa *WhatsApp) clearQR() {
	wa.mu.Lock()
	wa.qr = ""
	wa.mu.Unlock()
}

// Unlink removes this device from your WhatsApp. Stored messages stay.
func (wa *WhatsApp) Unlink(ctx context.Context) error {
	wa.mu.Lock()
	client := wa.client
	wa.client = nil
	if wa.pairing != nil {
		wa.pairing()
		wa.pairing = nil
	}
	wa.mu.Unlock()
	wa.clearQR()
	if client != nil {
		if client.IsLoggedIn() {
			if err := client.Logout(ctx); err != nil {
				return err
			}
		}
		client.Disconnect()
	}
	wa.set(stateOff, "")
	return nil
}

func (wa *WhatsApp) handle(client *whatsmeow.Client, evt any) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	switch e := evt.(type) {
	case *events.Connected:
		if client.Store.ID != nil {
			wa.setAccount("+" + client.Store.ID.User)
		}
		wa.set(stateConnected, "")
	case *events.LoggedOut:
		wa.set(stateOff, "This device was unlinked on your phone. Link it again to keep receiving messages.")
	case *events.StreamReplaced:
		wa.set(stateError, "Another copy of this instance took over the WhatsApp connection.")
	case *events.Message:
		if m, ok := wa.incoming(ctx, client, e, ""); ok {
			if err := wa.store.Save(ctx, m); err != nil {
				slog.Error("whatsapp: store", "err", err)
			}
		}
	case *events.HistorySync:
		var batch []Incoming
		for _, conv := range e.Data.GetConversations() {
			chat, err := types.ParseJID(conv.GetID())
			if err != nil {
				continue
			}
			for _, hm := range conv.GetMessages() {
				parsed, err := client.ParseWebMessage(chat, hm.GetMessage())
				if err != nil {
					continue
				}
				if m, ok := wa.incoming(ctx, client, parsed, conv.GetName()); ok {
					batch = append(batch, m)
				}
			}
		}
		if err := wa.store.SaveAll(ctx, batch); err != nil {
			slog.Error("whatsapp: store history", "err", err)
		}
		slog.Info("whatsapp: history imported", "messages", len(batch))
	}
}

// incoming turns a WhatsApp message into one to store, or false for one with nothing to keep (reactions,
// status updates, protocol messages other than edits).
func (wa *WhatsApp) incoming(ctx context.Context, client *whatsmeow.Client, e *events.Message, knownTitle string) (Incoming, bool) {
	chat := wa.phoneJID(ctx, client, e.Info.Chat.ToNonAD())
	if chat == types.StatusBroadcastJID || (chat.Server != types.DefaultUserServer && chat.Server != types.GroupServer && chat.Server != types.HiddenUserServer) {
		return Incoming{}, false
	}
	id, msg := e.Info.ID, e.Message
	var edited *time.Time
	if pm := msg.GetProtocolMessage(); pm != nil {
		if pm.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT || pm.GetEditedMessage() == nil {
			return Incoming{}, false
		}
		id, msg = pm.GetKey().GetID(), pm.GetEditedMessage()
		t := e.Info.Timestamp.UTC()
		edited = &t
	}
	text := waText(msg)
	if text == "" || id == "" {
		return Incoming{}, false
	}
	kind := "private"
	if chat.Server == types.GroupServer {
		kind = "group"
	}
	title := wa.chatTitle(ctx, client, chat, knownTitle)
	sender := "Me"
	if !e.Info.IsFromMe {
		sender = wa.personName(ctx, client, e.Info.Sender.ToNonAD(), e.Info.PushName)
	}
	return Incoming{
		Network: "whatsapp", ChatID: "wa:" + chat.String(), ChatTitle: title, ChatKind: kind,
		EventID: id, Sender: sender, SentAt: e.Info.Timestamp.UTC(), EditedAt: edited, Text: text,
	}, true
}

// phoneJID gives the phone-number address of a hidden-user (LID) address when WhatsApp told us it, so one
// person's chat is stored once.
func (wa *WhatsApp) phoneJID(ctx context.Context, client *whatsmeow.Client, jid types.JID) types.JID {
	if jid.Server != types.HiddenUserServer {
		return jid
	}
	if pn, err := client.Store.LIDs.GetPNForLID(ctx, jid); err == nil && !pn.IsEmpty() {
		return pn
	}
	return jid
}

func (wa *WhatsApp) chatTitle(ctx context.Context, client *whatsmeow.Client, chat types.JID, known string) string {
	if chat.Server != types.GroupServer {
		return wa.personName(ctx, client, chat, known)
	}
	wa.mu.Lock()
	name, ok := wa.groups[chat]
	wa.mu.Unlock()
	if ok {
		return name
	}
	if info, err := client.GetGroupInfo(ctx, chat); err == nil && info.Name != "" {
		name = info.Name
	} else {
		name = known
	}
	if name != "" {
		wa.mu.Lock()
		wa.groups[chat] = name
		wa.mu.Unlock()
	}
	return name // "" keeps the title stored before
}

func (wa *WhatsApp) personName(ctx context.Context, client *whatsmeow.Client, jid types.JID, pushName string) string {
	jid = wa.phoneJID(ctx, client, jid)
	if c, err := client.Store.Contacts.GetContact(ctx, jid); err == nil && c.Found {
		for _, n := range []string{c.FullName, c.FirstName, c.PushName, c.BusinessName} {
			if n != "" {
				return n
			}
		}
	}
	if pushName != "" {
		return pushName
	}
	if jid.Server == types.DefaultUserServer {
		return "+" + jid.User
	}
	return jid.User
}

// waText gives a message's text, with what it carries named in brackets.
func waText(m *waE2E.Message) string {
	if m == nil {
		return ""
	}
	tag := func(kind, caption string) string { return joinNonEmpty(" ", "["+kind+"]", strings.TrimSpace(caption)) }
	switch {
	case m.GetConversation() != "":
		return m.GetConversation()
	case m.GetExtendedTextMessage() != nil:
		return m.GetExtendedTextMessage().GetText()
	case m.GetImageMessage() != nil:
		return tag("photo", m.GetImageMessage().GetCaption())
	case m.GetVideoMessage() != nil:
		return tag("video", m.GetVideoMessage().GetCaption())
	case m.GetAudioMessage() != nil:
		if m.GetAudioMessage().GetPTT() {
			return "[voice message]"
		}
		return "[audio]"
	case m.GetDocumentMessage() != nil:
		d := m.GetDocumentMessage()
		return joinNonEmpty(" ", "[file "+d.GetFileName()+"]", strings.TrimSpace(d.GetCaption()))
	case m.GetStickerMessage() != nil:
		return "[sticker]"
	case m.GetLocationMessage() != nil:
		return tag("location", m.GetLocationMessage().GetName())
	case m.GetLiveLocationMessage() != nil:
		return "[live location]"
	case m.GetContactMessage() != nil:
		return "[contact " + m.GetContactMessage().GetDisplayName() + "]"
	case m.GetPollCreationMessage() != nil:
		return "[poll: " + m.GetPollCreationMessage().GetName() + "]"
	case m.GetPollCreationMessageV3() != nil:
		return "[poll: " + m.GetPollCreationMessageV3().GetName() + "]"
	}
	return ""
}
