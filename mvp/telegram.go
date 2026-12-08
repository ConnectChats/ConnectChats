package main

// The Telegram connector: a bot that stores what it sees in the chats it is added to. It is the simplest
// connector to deploy (one token from @BotFather), at the cost that a bot sees only the groups and channels it
// is a member of, and in groups only what its privacy mode lets through.
//
// Anyone can find a bot and add it to a chat, and what it stores reaches the owner's AI app. So the bot has an
// owner, who claims it by sending it "/start <ACCESS_TOKEN>" in a private chat. It stores only the owner's
// private chat with it and the chats the owner added it to, and leaves a chat anyone else adds it to.
//
// With a public URL the bot gets updates by webhook, which also wakes an instance that sleeps when idle;
// without one it polls. Telegram keeps undelivered updates for 24 hours either way.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const telegramAPI = "https://api.telegram.org"

type Telegram struct {
	token       string
	accessToken string
	store       *Store
	publicURL   string
	hookSecret  string
	client      *http.Client
	apiBase     string

	mu       sync.Mutex
	username string
	status   string
}

func NewTelegram(token, accessToken string, store *Store, publicURL, encryptionSecret string) *Telegram {
	mac := hmac.New(sha256.New, []byte(encryptionSecret))
	mac.Write([]byte("telegram-webhook"))
	return &Telegram{
		token:       token,
		accessToken: accessToken,
		store:       store,
		publicURL:   strings.TrimRight(publicURL, "/"),
		hookSecret:  hex.EncodeToString(mac.Sum(nil)),
		client:      &http.Client{Timeout: 70 * time.Second},
		apiBase:     telegramAPI,
		status:      "starting",
	}
}

// Status gives the bot's username and what the connector is doing, for the status page.
func (t *Telegram) Status() (username, status string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.username, t.status
}

func (t *Telegram) setStatus(s string) {
	t.mu.Lock()
	t.status = s
	t.mu.Unlock()
}

func (t *Telegram) call(ctx context.Context, method string, params any, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.apiBase+"/bot"+t.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		// The URL holds the token: keep it out of the error.
		var uerr interface{ Unwrap() error }
		if errors.As(err, &uerr) && uerr.Unwrap() != nil {
			return fmt.Errorf("telegram %s: %w", method, uerr.Unwrap())
		}
		return fmt.Errorf("telegram %s failed", method)
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool            `json:"ok"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&r); err != nil {
		return fmt.Errorf("telegram %s: %w", method, err)
	}
	if !r.OK {
		return fmt.Errorf("telegram %s: %s", method, r.Description)
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// Run connects the bot and keeps it receiving until ctx ends.
func (t *Telegram) Run(ctx context.Context) {
	for {
		err := t.run(ctx)
		if ctx.Err() != nil {
			return
		}
		slog.Error("telegram", "err", err)
		t.setStatus("error: " + err.Error())
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}

func (t *Telegram) run(ctx context.Context) error {
	var me struct {
		Username string `json:"username"`
	}
	if err := t.call(ctx, "getMe", map[string]any{}, &me); err != nil {
		return err
	}
	t.mu.Lock()
	t.username = me.Username
	t.mu.Unlock()
	allowed := []string{"message", "edited_message", "channel_post", "edited_channel_post", "my_chat_member"}
	if t.publicURL != "" {
		if err := t.call(ctx, "setWebhook", map[string]any{
			"url":             t.publicURL + "/telegram/webhook",
			"secret_token":    t.hookSecret,
			"allowed_updates": allowed,
		}, nil); err != nil {
			return err
		}
		t.setStatus("receiving by webhook")
		<-ctx.Done()
		return nil
	}
	if err := t.call(ctx, "deleteWebhook", map[string]any{}, nil); err != nil {
		return err
	}
	t.setStatus("receiving by polling")
	saved, err := t.store.Setting(ctx, "telegram_offset")
	if err != nil {
		return err
	}
	offset, _ := strconv.ParseInt(saved, 10, 64)
	for ctx.Err() == nil {
		var updates []tgUpdate
		if err := t.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 50, "allowed_updates": allowed}, &updates); err != nil {
			return err
		}
		for _, u := range updates {
			if err := t.handle(ctx, u); err != nil {
				return err
			}
			offset = u.UpdateID + 1
			if err := t.store.SetSetting(ctx, "telegram_offset", strconv.FormatInt(offset, 10)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Webhook receives updates Telegram posts when the bot has a public URL.
func (t *Telegram) Webhook(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Telegram-Bot-Api-Secret-Token")), []byte(t.hookSecret)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var u tgUpdate
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&u); err != nil {
		http.Error(w, "bad update", http.StatusBadRequest)
		return
	}
	if err := t.handle(r.Context(), u); err != nil {
		slog.Error("telegram webhook", "err", err)
		// Telegram retries an update that failed.
		http.Error(w, "not stored", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

const (
	ownerSetting      = "telegram_owner"
	chatAllowedPrefix = "telegram_chat_allowed:"
)

// Owner gives the Telegram user id of the bot's owner, or "" before anyone claimed it.
func (t *Telegram) Owner(ctx context.Context) (string, error) {
	return t.store.Setting(ctx, ownerSetting)
}

func (t *Telegram) handle(ctx context.Context, u tgUpdate) error {
	owner, err := t.Owner(ctx)
	if err != nil {
		return err
	}
	if c := u.MyChatMember; c != nil {
		return t.membership(ctx, owner, c)
	}
	m := u.message()
	if m == nil {
		return nil
	}
	if m.Chat.Type == "private" && m.From != nil && strings.HasPrefix(m.Text, "/start") {
		return t.start(ctx, owner, m)
	}
	if owner == "" {
		return nil
	}
	chat := strconv.FormatInt(m.Chat.ID, 10)
	if chat != owner {
		allowed, err := t.store.Setting(ctx, chatAllowedPrefix+chat)
		if err != nil {
			return err
		}
		if allowed == "" {
			return nil
		}
	}
	in, ok := u.incoming()
	if !ok {
		return nil
	}
	return t.store.Save(ctx, in)
}

// start claims the bot for whoever sends the access token first.
func (t *Telegram) start(ctx context.Context, owner string, m *tgMessage) error {
	from := strconv.FormatInt(m.From.ID, 10)
	given := strings.TrimSpace(strings.TrimPrefix(m.Text, "/start"))
	var reply string
	switch {
	case owner == from:
		reply = "This bot is yours. Add it to the groups and channels your AI should read."
	case owner != "":
		reply = "This bot belongs to someone else."
	case given == "" || subtle.ConstantTimeCompare([]byte(given), []byte(t.accessToken)) != 1:
		reply = "To claim this bot, send /start followed by the ACCESS_TOKEN from your hosting dashboard."
	default:
		if err := t.store.SetSetting(ctx, ownerSetting, from); err != nil {
			return err
		}
		reply = "Done: this bot is yours. Add it to the groups and channels your AI should read, then delete the message with your token."
	}
	return t.call(ctx, "sendMessage", map[string]any{"chat_id": m.Chat.ID, "text": reply}, nil)
}

// membership allows a chat the owner adds the bot to, and leaves one anyone else adds it to.
func (t *Telegram) membership(ctx context.Context, owner string, c *tgChatMember) error {
	if c.Chat.Type == "private" {
		return nil
	}
	chat := strconv.FormatInt(c.Chat.ID, 10)
	switch c.NewChatMember.Status {
	case "member", "administrator":
		if owner != "" && strconv.FormatInt(c.From.ID, 10) == owner {
			return t.store.SetSetting(ctx, chatAllowedPrefix+chat, "1")
		}
		allowed, err := t.store.Setting(ctx, chatAllowedPrefix+chat)
		if err != nil || allowed != "" {
			return err // an admin promoting the bot in a chat the owner added it to
		}
		if err := t.call(ctx, "leaveChat", map[string]any{"chat_id": c.Chat.ID}, nil); err != nil {
			slog.Warn("telegram: could not leave a chat the owner did not add the bot to", "chat", chat, "err", err)
		}
		return nil
	case "left", "kicked":
		return t.store.SetSetting(ctx, chatAllowedPrefix+chat, "")
	}
	return nil
}

type tgUpdate struct {
	UpdateID          int64         `json:"update_id"`
	Message           *tgMessage    `json:"message"`
	EditedMessage     *tgMessage    `json:"edited_message"`
	ChannelPost       *tgMessage    `json:"channel_post"`
	EditedChannelPost *tgMessage    `json:"edited_channel_post"`
	MyChatMember      *tgChatMember `json:"my_chat_member"`
}

type tgChatMember struct {
	Chat          tgChat `json:"chat"`
	From          tgUser `json:"from"`
	NewChatMember struct {
		Status string `json:"status"`
	} `json:"new_chat_member"`
}

type tgUser struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

type tgChat struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

type tgMessage struct {
	MessageID       int64           `json:"message_id"`
	Date            int64           `json:"date"`
	EditDate        int64           `json:"edit_date"`
	Chat            tgChat          `json:"chat"`
	From            *tgUser         `json:"from"`
	SenderChat      *tgChat         `json:"sender_chat"`
	AuthorSignature string          `json:"author_signature"`
	Text            string          `json:"text"`
	Caption         string          `json:"caption"`
	Photo           json.RawMessage `json:"photo"`
	Video           json.RawMessage `json:"video"`
	Voice           json.RawMessage `json:"voice"`
	Audio           json.RawMessage `json:"audio"`
	Animation       json.RawMessage `json:"animation"`
	VideoNote       json.RawMessage `json:"video_note"`
	Location        json.RawMessage `json:"location"`
	Poll            *struct {
		Question string `json:"question"`
	} `json:"poll"`
	Document *struct {
		FileName string `json:"file_name"`
	} `json:"document"`
	Sticker *struct {
		Emoji string `json:"emoji"`
	} `json:"sticker"`
	Contact *struct {
		FirstName string `json:"first_name"`
		LastName  string `json:"last_name"`
	} `json:"contact"`
}

func join(parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, " ")
}

func (u tgUpdate) message() *tgMessage {
	m := u.Message
	for _, alt := range []*tgMessage{u.EditedMessage, u.ChannelPost, u.EditedChannelPost} {
		if m == nil {
			m = alt
		}
	}
	return m
}

// incoming turns an update into a message to store, or false for one that carries nothing to keep.
func (u tgUpdate) incoming() (Incoming, bool) {
	m := u.message()
	if m == nil {
		return Incoming{}, false
	}
	text := m.Text
	if text == "" {
		text = m.Caption
	}
	if kind := m.kind(); kind != "" {
		text = join("["+kind+"]", text)
	}
	if text == "" {
		return Incoming{}, false
	}
	title := m.Chat.Title
	if title == "" {
		title = join(m.Chat.FirstName, m.Chat.LastName)
	}
	sender := ""
	switch {
	case m.From != nil:
		sender = join(m.From.FirstName, m.From.LastName)
		if sender == "" {
			sender = m.From.Username
		}
	case m.SenderChat != nil:
		sender = m.SenderChat.Title
	}
	if m.AuthorSignature != "" {
		sender = m.AuthorSignature
	}
	if sender == "" {
		sender = title
	}
	in := Incoming{
		Network:   "telegram",
		ChatID:    "tg:" + strconv.FormatInt(m.Chat.ID, 10),
		ChatTitle: title,
		ChatKind:  m.Chat.Type,
		EventID:   strconv.FormatInt(m.MessageID, 10),
		Sender:    sender,
		SentAt:    time.Unix(m.Date, 0).UTC(),
		Text:      text,
	}
	if m.EditDate != 0 {
		edited := time.Unix(m.EditDate, 0).UTC()
		in.EditedAt = &edited
	}
	return in, true
}

func (m *tgMessage) kind() string {
	switch {
	case len(m.Photo) > 0:
		return "photo"
	case len(m.Video) > 0:
		return "video"
	case len(m.Voice) > 0:
		return "voice message"
	case len(m.Audio) > 0:
		return "audio"
	case len(m.Animation) > 0:
		return "GIF"
	case len(m.VideoNote) > 0:
		return "video message"
	case len(m.Location) > 0:
		return "location"
	case m.Poll != nil:
		return "poll: " + m.Poll.Question
	case m.Document != nil:
		return join("file", m.Document.FileName)
	case m.Sticker != nil:
		return join("sticker", m.Sticker.Emoji)
	case m.Contact != nil:
		return join("contact:", m.Contact.FirstName, m.Contact.LastName)
	}
	return ""
}
