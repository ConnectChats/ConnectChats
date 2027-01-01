package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gotd/td/tg"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestWhatsAppText(t *testing.T) {
	cases := map[string]*waE2E.Message{
		"hello":                     {Conversation: proto.String("hello")},
		"see you there":             {ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("see you there")}},
		"[photo] the view":          {ImageMessage: &waE2E.ImageMessage{Caption: proto.String("the view")}},
		"[photo]":                   {ImageMessage: &waE2E.ImageMessage{}},
		"[voice message]":           {AudioMessage: &waE2E.AudioMessage{PTT: proto.Bool(true)}},
		"[file trip.pdf] read this": {DocumentMessage: &waE2E.DocumentMessage{FileName: proto.String("trip.pdf"), Caption: proto.String("read this")}},
		"[poll: Where?]":            {PollCreationMessageV3: &waE2E.PollCreationMessage{Name: proto.String("Where?")}},
		"":                          {ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("👍")}},
	}
	for want, m := range cases {
		if got := waText(m); got != want {
			t.Errorf("waText = %q, want %q", got, want)
		}
	}
}

func TestTelegramIncoming(t *testing.T) {
	e := tg.Entities{
		Users:    map[int64]*tg.User{1: {ID: 1, FirstName: "Sophie", LastName: "M"}, 2: {ID: 2, Username: "ben"}},
		Chats:    map[int64]*tg.Chat{10: {ID: 10, Title: "Trip"}},
		Channels: map[int64]*tg.Channel{20: {ID: 20, Title: "News", Broadcast: true}},
	}
	cases := []struct {
		name                         string
		msg                          tg.MessageClass
		ok                           bool
		chat, title, sender, text, k string
	}{
		{"private incoming", &tg.Message{ID: 5, Date: 1765000000, PeerID: &tg.PeerUser{UserID: 1}, Message: "Café Lumen"},
			true, "tg:u1", "Sophie M", "Sophie M", "Café Lumen", "private"},
		{"private outgoing", &tg.Message{ID: 6, Out: true, Date: 1765000000, PeerID: &tg.PeerUser{UserID: 1}, Message: "ok"},
			true, "tg:u1", "Sophie M", "Me", "ok", "private"},
		{"group", &tg.Message{ID: 7, Date: 1765000000, PeerID: &tg.PeerChat{ChatID: 10}, FromID: &tg.PeerUser{UserID: 2}, Message: "hi"},
			true, "tg:c10", "Trip", "ben", "hi", "group"},
		{"channel photo", &tg.Message{ID: 8, Date: 1765000000, PeerID: &tg.PeerChannel{ChannelID: 20}, Media: &tg.MessageMediaPhoto{}, Message: "look"},
			true, "tg:ch20", "News", "News", "[photo] look", "channel"},
		{"voice", &tg.Message{ID: 9, Date: 1765000000, PeerID: &tg.PeerUser{UserID: 1}, Media: &tg.MessageMediaDocument{Document: &tg.Document{Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeAudio{Voice: true}}}}},
			true, "tg:u1", "Sophie M", "Sophie M", "[voice message]", "private"},
		{"unknown sender", &tg.Message{ID: 10, Date: 1765000000, PeerID: &tg.PeerChat{ChatID: 99}, FromID: &tg.PeerUser{UserID: 98}, Message: "x"},
			true, "tg:c99", "", "Unknown", "x", "group"},
		{"service", &tg.MessageService{ID: 11, PeerID: &tg.PeerChat{ChatID: 10}}, false, "", "", "", "", ""},
		{"empty", &tg.Message{ID: 12, Date: 1765000000, PeerID: &tg.PeerUser{UserID: 1}}, false, "", "", "", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, ok := tgIncoming(e, c.msg)
			if ok != c.ok {
				t.Fatalf("ok = %v", ok)
			}
			if ok && (m.ChatID != c.chat || m.ChatTitle != c.title || m.Sender != c.sender || m.Text != c.text || m.ChatKind != c.k || !m.SentAt.Equal(time.Unix(1765000000, 0))) {
				t.Fatalf("got %+v", m)
			}
		})
	}
}

func TestSlackParts(t *testing.T) {
	s := NewSlack(nil)
	s.users = map[string]string{"U1": "Anna Lee"}
	if got := s.slackText("hi <@U1>, see <https://x.io|this> &amp; <!here>"); got != "hi @Anna Lee, see this (https://x.io) & @here" {
		t.Errorf("slackText = %q", got)
	}
	if title, _ := s.title(slackConversation{IsMPIM: true, Name: "mpdm-anna--ben--carl-1"}); title != "anna, ben, carl" {
		t.Errorf("mpim title %q", title)
	}
	if !tsAfter("1765000000.000010", "1765000000.000009") || tsAfter("1765000000.5", "1765000000.500000") {
		t.Error("tsAfter")
	}
	if got := tsTime("1765000000.000123"); !got.Equal(time.Unix(1765000000, 123000)) {
		t.Errorf("tsTime = %v", got)
	}
}

// The page walker follows the cursor to the end, however many pages there are, and a cursor that comes
// back twice is an error instead of a loop.
func TestSlackEachPage(t *testing.T) {
	const pages = 25 // more than the ten pages the history sync used to stop at
	var got []int
	err := slackEachPage(func(cursor string) ([]int, string, error) {
		page := 0
		if cursor != "" {
			page, _ = strconv.Atoi(cursor)
		}
		next := ""
		if page+1 < pages {
			next = strconv.Itoa(page + 1)
		}
		return []int{page}, next, nil
	}, func(item int) error {
		got = append(got, item)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != pages || got[0] != 0 || got[pages-1] != pages-1 {
		t.Fatalf("walked %v, want every page 0..%d", got, pages-1)
	}
	err = slackEachPage(func(cursor string) ([]int, string, error) {
		return []int{1}, "again", nil
	}, func(item int) error { return nil })
	if err == nil {
		t.Fatal("a repeating cursor was not an error")
	}
}

// With no passkeys (a session from before any was made), the Passkeys section shows only its button, not an
// empty tinted list.
func TestPageWithoutPasskeys(t *testing.T) {
	var out strings.Builder
	if err := page.Execute(&out, pageData{SignedIn: true, WhatsApp: view(Status{State: stateOff}), Telegram: view(Status{State: stateOff}), Slack: view(Status{State: stateOff})}); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	section := html[strings.Index(html, `id="passkeys"`):]
	if strings.Contains(section, `class="list"`) || !strings.Contains(section, "Add a passkey") {
		t.Fatal("the empty passkey list is drawn")
	}
}

func TestBridgeTexts(t *testing.T) {
	var f []LoginFlow
	if err := json.Unmarshal([]byte(`[{"id":"qr","name":{"key":"k","text":"QR code"},"description":"Scan it"}]`), &f); err != nil || f[0].Name != "QR code" || f[0].Description != "Scan it" {
		t.Fatalf("%+v %v", f, err)
	}
	got := cookieValues([]CookieField{{ID: "session", Sources: []struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}{{Type: "cookie", Name: "sid"}}}, {ID: "csrf"}}, map[string]string{"csrf": "typed"}, "Cookie: a=1; sid=abc ; b=2")
	if got["session"] != "abc" || got["csrf"] != "typed" {
		t.Fatalf("cookies %v", got)
	}
}
