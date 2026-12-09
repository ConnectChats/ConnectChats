package main

import (
	"context"
	"crypto/cipher"
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ConnectChats/ConnectChats/go/epochs"
	"github.com/ConnectChats/ConnectChats/go/seal"
)

//go:embed schema.sql
var schema string

// ownerID is the one account of a self-hosted instance.
const ownerID = "owner"

// Store keeps chats and sealed messages. New text is sealed with the public half of the data key only
// (go/epochs, go/seal); reading opens it with the private half, unwrapped at start.
type Store struct {
	db        *pgxpool.Pool
	epochs    *epochs.Store
	publicKey string
	private   []byte
	aead      cipher.AEAD // seals connector credentials (secrets.go)

	mu     sync.Mutex
	opened map[int64]*seal.Key
}

func OpenStore(ctx context.Context, db *pgxpool.Pool, secret string) (*Store, error) {
	if _, err := db.Exec(ctx, schema); err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	var publicKey, wrapped *string
	err := db.QueryRow(ctx, `select data_public_key, wrapped_data_key from users where user_id = $1`, ownerID).Scan(&publicKey, &wrapped)
	if errors.Is(err, pgx.ErrNoRows) {
		pub, w, err := newDataKey(secret, ownerID)
		if err != nil {
			return nil, err
		}
		if _, err = db.Exec(ctx, `insert into users (user_id, data_public_key, wrapped_data_key) values ($1, $2, $3) on conflict do nothing`, ownerID, pub, w); err != nil {
			return nil, err
		}
		return OpenStore(ctx, db, secret)
	} else if err != nil {
		return nil, err
	}
	if publicKey == nil || wrapped == nil {
		return nil, errors.New("the owner account has no data key")
	}
	private, err := unwrapDataKey(secret, ownerID, *wrapped)
	if err != nil {
		return nil, err
	}
	aead, err := serverAEAD(secret)
	if err != nil {
		return nil, err
	}
	return &Store{db: db, epochs: epochs.New(db, time.Hour), publicKey: *publicKey, private: private, aead: aead, opened: map[int64]*seal.Key{}}, nil
}

type Chat struct {
	ID           string    `json:"chat_id"`
	Network      string    `json:"network"`
	Title        string    `json:"title"`
	Kind         string    `json:"kind"`
	LastActivity time.Time `json:"last_activity"`
	Messages     int       `json:"messages"`
}

type Message struct {
	ChatID    string     `json:"chat_id"`
	ChatTitle string     `json:"chat_title,omitempty"`
	ID        string     `json:"message_id"`
	Sender    string     `json:"sender"`
	SentAt    time.Time  `json:"sent_at"`
	EditedAt  *time.Time `json:"edited_at,omitempty"`
	Text      string     `json:"text"`
}

// Incoming is a message as a connector hands it over, in plain text until Save seals it.
type Incoming struct {
	Network   string
	ChatID    string
	ChatTitle string
	ChatKind  string
	EventID   string
	Sender    string
	SentAt    time.Time
	EditedAt  *time.Time
	Text      string
}

// Save seals the text and stores it. An edit replaces the stored text of the same message.
func (s *Store) Save(ctx context.Context, m Incoming) error {
	epoch, err := s.epochs.Current(ctx, ownerID)
	if err != nil {
		return err
	}
	body, err := epoch.Key.Seal(seal.MessageAAD(m.ChatID, m.EventID), m.Text)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `
		insert into chats (chat_id, network, title, kind, updated_at) values ($1, $2, coalesce(nullif($3, ''), $1), $4, $5)
		on conflict (chat_id) do update set
			title = case when $3 = '' then chats.title else excluded.title end,
			kind = excluded.kind,
			updated_at = greatest(chats.updated_at, excluded.updated_at)`,
		m.ChatID, m.Network, m.ChatTitle, m.ChatKind, m.SentAt); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `
		insert into messages (chat_id, event_id, sender_name, sent_at, edited_at, epoch_id, body)
		values ($1, $2, $3, $4, $5, $6, $7)
		on conflict (chat_id, event_id) do update set edited_at = excluded.edited_at,
			epoch_id = excluded.epoch_id, body = excluded.body`,
		m.ChatID, m.EventID, m.Sender, m.SentAt, m.EditedAt, epoch.ID, body); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) epochKey(ctx context.Context, id int64) (*seal.Key, error) {
	s.mu.Lock()
	k := s.opened[id]
	s.mu.Unlock()
	if k != nil {
		return k, nil
	}
	eph, err := epochs.For(ctx, s.db, ownerID, []int64{id})
	if err != nil {
		return nil, err
	}
	ephPublic, ok := eph[strconv.FormatInt(id, 10)]
	if !ok {
		return nil, fmt.Errorf("epoch %d is missing", id)
	}
	if k, err = seal.OpenEpoch(s.private, s.publicKey, ephPublic); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.opened[id] = k
	s.mu.Unlock()
	return k, nil
}

func (s *Store) Chats(ctx context.Context, network string, limit int) ([]Chat, error) {
	rows, err := s.db.Query(ctx, `
		select c.chat_id, c.network, c.title, c.kind, c.updated_at, count(m.event_id)
		from chats c left join messages m using (chat_id)
		where $1 = '' or c.network = $1
		group by c.chat_id order by c.updated_at desc limit $2`, network, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Chat, error) {
		var c Chat
		err := r.Scan(&c.ID, &c.Network, &c.Title, &c.Kind, &c.LastActivity, &c.Messages)
		return c, err
	})
}

// Messages gives a chat's messages, newest first, sent before `before` when it is set.
func (s *Store) Messages(ctx context.Context, chatID string, before *time.Time, limit int) ([]Message, error) {
	rows, err := s.db.Query(ctx, `
		select m.chat_id, c.title, m.event_id, m.sender_name, m.sent_at, m.edited_at, m.epoch_id, m.body
		from messages m join chats c using (chat_id)
		where m.chat_id = $1 and ($2::timestamptz is null or m.sent_at < $2)
		order by m.sent_at desc limit $3`, chatID, before, limit)
	if err != nil {
		return nil, err
	}
	return s.open(ctx, rows, nil)
}

// Search opens the newest `scan` messages and keeps those that contain every word of the query. The text is
// sealed, so the database cannot search it: this is done in memory, which is enough for one person's chats.
func (s *Store) Search(ctx context.Context, query, chatID string, limit, scan int) ([]Message, error) {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return nil, errors.New("the query is empty")
	}
	rows, err := s.db.Query(ctx, `
		select m.chat_id, c.title, m.event_id, m.sender_name, m.sent_at, m.edited_at, m.epoch_id, m.body
		from messages m join chats c using (chat_id)
		where $1 = '' or m.chat_id = $1
		order by m.sent_at desc limit $2`, chatID, scan)
	if err != nil {
		return nil, err
	}
	found, err := s.open(ctx, rows, func(m Message) bool {
		hay := strings.ToLower(m.Text + "\n" + m.Sender)
		for _, w := range words {
			if !strings.Contains(hay, w) {
				return false
			}
		}
		return true
	})
	if len(found) > limit {
		found = found[:limit]
	}
	return found, err
}

func (s *Store) open(ctx context.Context, rows pgx.Rows, keep func(Message) bool) ([]Message, error) {
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		var epochID int64
		var body string
		if err := rows.Scan(&m.ChatID, &m.ChatTitle, &m.ID, &m.Sender, &m.SentAt, &m.EditedAt, &epochID, &body); err != nil {
			return nil, err
		}
		key, err := s.epochKey(ctx, epochID)
		if err != nil {
			return nil, err
		}
		if m.Text, err = key.Open(seal.MessageAAD(m.ChatID, m.ID), body); err != nil {
			return nil, fmt.Errorf("message %s/%s does not open: %w", m.ChatID, m.ID, err)
		}
		if keep == nil || keep(m) {
			out = append(out, m)
		}
	}
	return out, rows.Err()
}

type Stats struct {
	Chats    int
	Messages int
	Last     *time.Time
}

func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	err := s.db.QueryRow(ctx, `select (select count(*) from chats), (select count(*) from messages), (select max(sent_at) from messages)`).Scan(&st.Chats, &st.Messages, &st.Last)
	return st, err
}

func (s *Store) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRow(ctx, `select value from settings where key = $1`, key).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.Exec(ctx, `insert into settings (key, value) values ($1, $2) on conflict (key) do update set value = excluded.value`, key, value)
	return err
}

// SaveAll stores a batch, as a history import hands it over.
func (s *Store) SaveAll(ctx context.Context, msgs []Incoming) error {
	for _, m := range msgs {
		if err := s.Save(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// LastEventID gives the highest numeric message id stored for a chat, 0 when there is none (Telegram's
// message ids grow within a chat).
func (s *Store) LastEventID(ctx context.Context, chatID string) (int64, error) {
	var id *int64
	err := s.db.QueryRow(ctx, `select max(event_id::bigint) from messages where chat_id = $1 and event_id ~ '^[0-9]+$'`, chatID).Scan(&id)
	if err != nil || id == nil {
		return 0, err
	}
	return *id, nil
}

// bridgeHasLogins tells whether a bridge has linked accounts, from its own tables (bridgekit keeps them in the
// schema bridge_<network>), without starting it.
func (s *Store) bridgeHasLogins(ctx context.Context, network string) bool {
	var has bool
	err := s.db.QueryRow(ctx, `select to_regclass($1) is not null`, "bridge_"+network+".user_login").Scan(&has)
	if err != nil || !has {
		return false
	}
	_ = s.db.QueryRow(ctx, `select exists (select 1 from bridge_`+network+`.user_login)`).Scan(&has)
	return has
}
