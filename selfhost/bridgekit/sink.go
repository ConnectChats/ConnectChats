package bridgekit

// sink is the Matrix half of a mautrix bridge for ConnectChats self-hosted. A bridge hands the Matrix side what
// it receives, as Matrix rooms and events; no homeserver runs, so this side turns those into chats and sealed
// messages instead, and answers everything else (profiles, membership, read markers) as a no-op.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

const serverName = "selfhost.connectchats"

var b64 = base64.RawURLEncoding

type sink struct {
	network string
	store   *store
	br      *bridgev2.Bridge
	router  *http.ServeMux // routes a connector adds (LINE needs a server to add them to); served by api.go

	mu     sync.Mutex
	states map[networkid.UserLoginID]status.BridgeState
}

func newSink(network string, st *store) *sink {
	return &sink{network: network, store: st, router: http.NewServeMux(), states: map[networkid.UserLoginID]status.BridgeState{}}
}

var (
	_ bridgev2.MatrixConnectorWithServer = (*sink)(nil)
	_ bridgev2.MatrixConnector           = (*sink)(nil)
	_ bridgev2.MatrixAPI                 = (*intent)(nil)
)

func (s *sink) Init(br *bridgev2.Bridge)        { s.br = br }
func (s *sink) Start(ctx context.Context) error { return nil }
func (s *sink) PreStop()                        {}
func (s *sink) Stop()                           {}
func (s *sink) ServerName() string              { return serverName }
func (s *sink) GetCapabilities() *bridgev2.MatrixCapabilities {
	return &bridgev2.MatrixCapabilities{BatchSending: true, AutoJoinInvites: true}
}
func (s *sink) BotIntent() bridgev2.MatrixAPI {
	return &intent{s: s, mxid: id.UserID("@" + s.network + "bot:" + serverName)}
}
func (s *sink) GhostIntent(u networkid.UserID) bridgev2.MatrixAPI {
	return &intent{s: s, mxid: s.FormatGhostMXID(u), ghost: u}
}

func (s *sink) FormatGhostMXID(u networkid.UserID) id.UserID {
	return id.UserID("@" + s.network + "_" + url.PathEscape(string(u)) + ":" + serverName)
}

func (s *sink) ParseGhostMXID(u id.UserID) (networkid.UserID, bool) {
	local, server, err := u.Parse()
	if err != nil || server != serverName || !strings.HasPrefix(local, s.network+"_") {
		return "", false
	}
	raw, err := url.PathUnescape(strings.TrimPrefix(local, s.network+"_"))
	return networkid.UserID(raw), err == nil
}

// NewUserIntent: no double puppeting. Without an intent of the owner's own, the bridge sends their messages as
// the ghost of their own account, which senderName names "Me".
func (s *sink) NewUserIntent(ctx context.Context, userID id.UserID, accessToken string) (bridgev2.MatrixAPI, string, error) {
	return nil, "", nil
}

// SendBridgeStatus keeps each login's latest state, for the dashboard.
func (s *sink) SendBridgeStatus(ctx context.Context, state *status.BridgeState) error {
	if state.RemoteID == "" {
		return nil
	}
	s.mu.Lock()
	s.states[state.RemoteID] = *state
	s.mu.Unlock()
	return nil
}

func (s *sink) state(id networkid.UserLoginID) (status.BridgeState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.states[id]
	return st, ok
}

func (s *sink) SendMessageStatus(ctx context.Context, st *bridgev2.MessageStatus, evt *bridgev2.MessageStatusEventInfo) {
}

func (s *sink) GenerateContentURI(ctx context.Context, mediaID networkid.MediaID) (id.ContentURIString, error) {
	return id.ContentURIString("mxc://" + serverName + "/" + b64.EncodeToString(mediaID)), nil
}

func (s *sink) ParseContentURI(ctx context.Context, uri id.ContentURIString) (networkid.MediaID, error) {
	parsed, err := uri.Parse()
	if err != nil {
		return nil, err
	}
	return b64.DecodeString(parsed.FileID)
}

func (s *sink) GetPowerLevels(ctx context.Context, roomID id.RoomID) (*event.PowerLevelsEventContent, error) {
	return &event.PowerLevelsEventContent{}, nil
}

func (s *sink) GetMembers(ctx context.Context, roomID id.RoomID) (map[id.UserID]*event.MemberEventContent, error) {
	return map[id.UserID]*event.MemberEventContent{}, nil
}

func (s *sink) GetMemberInfo(ctx context.Context, roomID id.RoomID, userID id.UserID) (*event.MemberEventContent, error) {
	return &event.MemberEventContent{Membership: event.MembershipJoin}, nil
}

func (s *sink) GenerateDeterministicRoomID(key networkid.PortalKey) id.RoomID {
	sum := sha256.Sum256([]byte(string(key.ID) + "\x00" + string(key.Receiver)))
	return id.RoomID("!" + b64.EncodeToString(sum[:18]) + ":" + serverName)
}

func (s *sink) GenerateDeterministicEventID(roomID id.RoomID, key networkid.PortalKey, msgID networkid.MessageID, partID networkid.PartID) id.EventID {
	sum := sha256.Sum256([]byte(string(roomID) + "\x00" + string(msgID) + "\x00" + string(partID)))
	return id.EventID("$" + b64.EncodeToString(sum[:24]))
}

func (s *sink) GenerateReactionEventID(roomID id.RoomID, msg *database.Message, sender networkid.UserID, emoji networkid.EmojiID) id.EventID {
	sum := sha256.Sum256([]byte(string(roomID) + "\x00r\x00" + string(msg.ID) + "\x00" + string(sender) + "\x00" + string(emoji)))
	return id.EventID("$" + b64.EncodeToString(sum[:24]))
}

func randomEventID() id.EventID {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return id.EventID("$" + b64.EncodeToString(b))
}

// chatID names a room's chat in the messages database: the network, then the room.
func (s *sink) chatID(roomID id.RoomID) string {
	local := strings.TrimPrefix(string(roomID), "!")
	local, _, _ = strings.Cut(local, ":")
	return s.network + ":" + local
}

// senderName is a ghost's display name, as the bridge keeps it, or "Me" for the owner's own account.
func (s *sink) senderName(ctx context.Context, ghost networkid.UserID) string {
	if ghost == "" {
		return "Unknown"
	}
	if user, err := s.br.GetExistingUserByMXID(ctx, ownerMXID); err == nil && user != nil {
		for _, login := range user.GetUserLogins() {
			if string(login.ID) == string(ghost) {
				return "Me"
			}
		}
	}
	if g, err := s.br.GetExistingGhostByID(ctx, ghost); err == nil && g != nil && g.Name != "" {
		return g.Name
	}
	return string(ghost)
}

// handle stores one event a bridge sends into a room. It gives the event's ID.
func (s *sink) handle(ctx context.Context, roomID id.RoomID, sender networkid.UserID, evtType event.Type, content *event.Content, ts time.Time, meta *database.Message) id.EventID {
	eventID := randomEventID()
	if meta != nil {
		eventID = s.GenerateDeterministicEventID(roomID, meta.Room, meta.ID, meta.PartID)
	}
	if ts.IsZero() {
		ts = time.Now()
	}
	if content != nil && content.Parsed == nil && content.Raw != nil {
		_ = content.ParseRaw(evtType)
	}
	chat := s.chatID(roomID)
	var err error
	switch evtType {
	case event.EventRedaction:
		if r, ok := content.Parsed.(*event.RedactionEventContent); ok && r.Redacts != "" {
			err = s.store.deleteMessage(ctx, chat, string(r.Redacts))
		}
	case event.EventMessage, event.EventSticker:
		msg, ok := content.Parsed.(*event.MessageEventContent)
		if !ok {
			return eventID
		}
		m := incoming{network: s.network, chatID: chat, eventID: string(eventID), sender: s.senderName(ctx, sender), sentAt: ts.UTC()}
		if target := msg.RelatesTo.GetReplaceID(); target != "" {
			m.eventID, m.edited = string(target), true
			if msg.NewContent != nil {
				msg = msg.NewContent
			}
		}
		if m.text = messageText(evtType, msg, content.Raw); m.text != "" {
			err = s.store.save(ctx, m)
		}
	}
	if err != nil {
		slog.Error("bridgekit: store", "network", s.network, "err", err)
	}
	return eventID
}

// messageText gives a message's text, with what it carries named in brackets.
func messageText(evtType event.Type, m *event.MessageEventContent, raw map[string]any) string {
	caption := ""
	if m.FileName != "" && m.Body != m.FileName {
		caption = m.Body
	}
	tag := func(kind string) string { return strings.TrimSpace("[" + kind + "] " + caption) }
	if evtType == event.EventSticker {
		return "[sticker]"
	}
	switch m.MsgType {
	case event.MsgImage:
		return tag("photo")
	case event.MsgVideo:
		return tag("video")
	case event.MsgAudio:
		if _, voice := raw["org.matrix.msc3245.voice"]; voice {
			return "[voice message]"
		}
		return tag("audio")
	case event.MsgFile:
		name := m.FileName
		if name == "" {
			name = m.Body
		}
		return strings.TrimSpace("[file " + name + "] " + caption)
	case event.MsgLocation:
		return "[location]"
	}
	return strings.TrimSpace(m.Body)
}

func (s *sink) BatchSend(ctx context.Context, roomID id.RoomID, req *mautrix.ReqBeeperBatchSend, extras []*bridgev2.MatrixSendExtra) (*mautrix.RespBeeperBatchSend, error) {
	resp := &mautrix.RespBeeperBatchSend{EventIDs: make([]id.EventID, len(req.Events))}
	for i, evt := range req.Events {
		var meta *database.Message
		if i < len(extras) && extras[i] != nil {
			meta = extras[i].MessageMeta
		}
		ghost, _ := s.ParseGhostMXID(evt.Sender)
		resp.EventIDs[i] = s.handle(ctx, roomID, ghost, evt.Type, &evt.Content, time.UnixMilli(evt.Timestamp), meta)
	}
	return resp, nil
}

// intent is how a bridge acts as one ghost (or as the bridge bot) on the Matrix side.
type intent struct {
	s     *sink
	mxid  id.UserID
	ghost networkid.UserID
}

func (i *intent) GetMXID() id.UserID   { return i.mxid }
func (i *intent) IsDoublePuppet() bool { return false }

func (i *intent) SendMessage(ctx context.Context, roomID id.RoomID, evtType event.Type, content *event.Content, extra *bridgev2.MatrixSendExtra) (*mautrix.RespSendEvent, error) {
	var ts time.Time
	var meta *database.Message
	if extra != nil {
		ts, meta = extra.Timestamp, extra.MessageMeta
	}
	return &mautrix.RespSendEvent{EventID: i.s.handle(ctx, roomID, i.ghost, evtType, content, ts, meta)}, nil
}

func (i *intent) SendState(ctx context.Context, roomID id.RoomID, evtType event.Type, stateKey string, content *event.Content, ts time.Time) (*mautrix.RespSendEvent, error) {
	if evtType == event.StateRoomName {
		if content.Parsed == nil {
			_ = content.ParseRaw(evtType)
		}
		if name, ok := content.Parsed.(*event.RoomNameEventContent); ok && name.Name != "" {
			if err := i.s.store.saveChat(ctx, i.s.network, i.s.chatID(roomID), name.Name, "", time.Now()); err != nil {
				slog.Error("bridgekit: chat name", "err", err)
			}
		}
	}
	return &mautrix.RespSendEvent{EventID: randomEventID()}, nil
}

func (i *intent) CreateRoom(ctx context.Context, req *mautrix.ReqCreateRoom) (id.RoomID, error) {
	roomID := req.BeeperLocalRoomID
	if roomID == "" {
		return "", errors.New("room without a local ID")
	}
	if req.CreationContent["type"] == event.RoomTypeSpace {
		return roomID, nil // a space groups chats in Matrix clients; it is not a chat
	}
	kind := "group"
	if req.IsDirect {
		kind = "private"
	}
	name := req.Name
	for _, evt := range req.InitialState {
		if evt.Type != event.StateRoomName {
			continue
		}
		if evt.Content.Parsed == nil {
			_ = evt.Content.ParseRaw(evt.Type)
		}
		if n, ok := evt.Content.Parsed.(*event.RoomNameEventContent); ok && n.Name != "" {
			name = n.Name
		}
	}
	if err := i.s.store.saveChat(ctx, i.s.network, i.s.chatID(roomID), name, kind, time.Now()); err != nil {
		return "", fmt.Errorf("save chat: %w", err)
	}
	return roomID, nil
}

func (i *intent) MarkRead(ctx context.Context, roomID id.RoomID, eventID id.EventID, ts time.Time) error {
	return nil
}
func (i *intent) MarkUnread(ctx context.Context, roomID id.RoomID, unread bool) error { return nil }
func (i *intent) MarkTyping(ctx context.Context, roomID id.RoomID, t bridgev2.TypingType, timeout time.Duration) error {
	return nil
}
func (i *intent) SetDisplayName(ctx context.Context, name string) error                 { return nil }
func (i *intent) SetAvatarURL(ctx context.Context, avatarURL id.ContentURIString) error { return nil }
func (i *intent) SetExtraProfileMeta(ctx context.Context, data any) error               { return nil }
func (i *intent) SetProfile(ctx context.Context, data any) error                        { return nil }
func (i *intent) DeleteRoom(ctx context.Context, roomID id.RoomID, puppetsOnly bool) error {
	return nil
}
func (i *intent) EnsureJoined(ctx context.Context, roomID id.RoomID, params ...bridgev2.EnsureJoinedParams) error {
	return nil
}
func (i *intent) EnsureInvited(ctx context.Context, roomID id.RoomID, userID id.UserID) error {
	return nil
}
func (i *intent) TagRoom(ctx context.Context, roomID id.RoomID, tag event.RoomTag, isTagged bool) error {
	return nil
}
func (i *intent) MuteRoom(ctx context.Context, roomID id.RoomID, until time.Time) error { return nil }
func (i *intent) GetEvent(ctx context.Context, roomID id.RoomID, eventID id.EventID) (*event.Event, error) {
	return nil, errors.New("events are not kept as Matrix events")
}

// Files are not kept: their bytes are read and dropped, and the message names what it carried.
func (i *intent) UploadMedia(ctx context.Context, roomID id.RoomID, data []byte, fileName, mimeType string) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	uri, err := i.s.GenerateContentURI(ctx, networkid.MediaID(randomEventID()))
	return uri, nil, err
}

func (i *intent) UploadMediaStream(ctx context.Context, roomID id.RoomID, size int64, requireFile bool, cb bridgev2.FileStreamCallback) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	var w io.Writer = io.Discard
	if requireFile {
		f, err := os.CreateTemp("", "bridgekit-*")
		if err != nil {
			return "", nil, err
		}
		defer os.Remove(f.Name())
		defer f.Close()
		w = f
	}
	res, err := cb(w)
	if err != nil {
		return "", nil, err
	}
	if res != nil && res.ReplacementFile != "" {
		_ = os.Remove(res.ReplacementFile)
	}
	return i.UploadMedia(ctx, roomID, nil, "", "")
}

func (i *intent) DownloadMedia(ctx context.Context, uri id.ContentURIString, file *event.EncryptedFileInfo) ([]byte, error) {
	return nil, errors.New("sending files is not supported")
}

func (i *intent) DownloadMediaToFile(ctx context.Context, uri id.ContentURIString, file *event.EncryptedFileInfo, writable bool, cb func(*os.File) error) error {
	return errors.New("sending files is not supported")
}

func (s *sink) GetRouter() *http.ServeMux { return s.router }
func (s *sink) GetPublicAddress() string  { return "" }
