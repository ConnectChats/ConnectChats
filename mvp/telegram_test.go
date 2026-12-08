package main

import (
	"encoding/json"
	"testing"
)

func update(t *testing.T, raw string) tgUpdate {
	t.Helper()
	var u tgUpdate
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestIncoming(t *testing.T) {
	cases := []struct {
		name, raw           string
		ok                  bool
		chat, title, sender string
		text                string
		edited              bool
	}{
		{"group text", `{"update_id":1,"message":{"message_id":7,"date":1765000000,"chat":{"id":-100123,"type":"supergroup","title":"Trip"},"from":{"first_name":"Sophie","last_name":"M"},"text":"Café Lumen, by the window"}}`,
			true, "tg:-100123", "Trip", "Sophie M", "Café Lumen, by the window", false},
		{"photo with caption", `{"update_id":2,"message":{"message_id":8,"date":1765000000,"chat":{"id":5,"type":"private","first_name":"Ann"},"from":{"first_name":"Ann"},"photo":[{"file_id":"x"}],"caption":"look"}}`,
			true, "tg:5", "Ann", "Ann", "[photo] look", false},
		{"channel post signed", `{"update_id":3,"channel_post":{"message_id":9,"date":1765000000,"chat":{"id":-1009,"type":"channel","title":"News"},"sender_chat":{"id":-1009,"type":"channel","title":"News"},"author_signature":"Bob","text":"hi"}}`,
			true, "tg:-1009", "News", "Bob", "hi", false},
		{"edit", `{"update_id":4,"edited_message":{"message_id":7,"date":1765000000,"edit_date":1765000100,"chat":{"id":-100123,"type":"supergroup","title":"Trip"},"from":{"first_name":"Sophie"},"text":"Café Lumen"}}`,
			true, "tg:-100123", "Trip", "Sophie", "Café Lumen", true},
		{"file", `{"update_id":5,"message":{"message_id":10,"date":1765000000,"chat":{"id":5,"type":"private","first_name":"Ann"},"from":{"first_name":"Ann"},"document":{"file_name":"plan.pdf"}}}`,
			true, "tg:5", "Ann", "Ann", "[file plan.pdf]", false},
		{"service message", `{"update_id":6,"message":{"message_id":11,"date":1765000000,"chat":{"id":5,"type":"group","title":"G"},"new_chat_members":[{}]}}`,
			false, "", "", "", "", false},
		{"other update", `{"update_id":7,"my_chat_member":{}}`, false, "", "", "", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, ok := update(t, c.raw).incoming()
			if ok != c.ok {
				t.Fatalf("ok = %v", ok)
			}
			if !ok {
				return
			}
			if m.ChatID != c.chat || m.ChatTitle != c.title || m.Sender != c.sender || m.Text != c.text || (m.EditedAt != nil) != c.edited {
				t.Fatalf("got %+v", m)
			}
		})
	}
}
