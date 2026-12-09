package bridgekit

// What a bridge writes for ConnectChats self-hosted: chats and messages in the tables the main process made
// (selfhost/schema.sql), each message sealed with go/seal under the owner's current epoch (go/epochs). The bridge
// never holds the data key: it seals with the public half only, as the service's backend does.

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ConnectChats/ConnectChats/go/epochs"
	"github.com/ConnectChats/ConnectChats/go/seal"
)

// ownerID is the one account of a self-hosted instance (selfhost/store.go).
const ownerID = "owner"

type store struct {
	db     *pgxpool.Pool
	epochs *epochs.Store
}

func openStore(ctx context.Context, url string) (*store, error) {
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(ctx); err != nil {
		return nil, err
	}
	return &store{db: db, epochs: epochs.New(db, time.Hour)}, nil
}

type incoming struct {
	network, chatID, chatTitle, chatKind string
	eventID, sender, text                string
	sentAt                               time.Time
	edited                               bool
}

// saveChat records a chat, keeping a known title when this one is empty.
func (s *store) saveChat(ctx context.Context, network, chatID, title, kind string, at time.Time) error {
	_, err := s.db.Exec(ctx, `
		insert into public.chats (chat_id, network, title, kind, updated_at) values ($1, $2, coalesce(nullif($3, ''), $1), $4, $5)
		on conflict (chat_id) do update set
			title = case when $3 = '' then chats.title else excluded.title end,
			kind = case when $4 = '' then chats.kind else excluded.kind end,
			updated_at = greatest(chats.updated_at, excluded.updated_at)`, chatID, network, title, kind, at)
	return err
}

// save seals a message and stores it; an edit replaces the text of the message it edits.
func (s *store) save(ctx context.Context, m incoming) error {
	epoch, err := s.epochs.Current(ctx, ownerID)
	if err != nil {
		return err
	}
	body, err := epoch.Key.Seal(seal.MessageAAD(m.chatID, m.eventID), m.text)
	if err != nil {
		return err
	}
	if err := s.saveChat(ctx, m.network, m.chatID, m.chatTitle, m.chatKind, m.sentAt); err != nil {
		return err
	}
	if m.edited {
		_, err = s.db.Exec(ctx, `update public.messages set body = $3, epoch_id = $4, edited_at = $5 where chat_id = $1 and event_id = $2`,
			m.chatID, m.eventID, body, epoch.ID, m.sentAt)
		return err
	}
	_, err = s.db.Exec(ctx, `
		insert into public.messages (chat_id, event_id, sender_name, sent_at, epoch_id, body) values ($1, $2, $3, $4, $5, $6)
		on conflict (chat_id, event_id) do update set body = excluded.body, epoch_id = excluded.epoch_id, sender_name = excluded.sender_name`,
		m.chatID, m.eventID, m.sender, m.sentAt, epoch.ID, body)
	if err != nil {
		return fmt.Errorf("store message: %w", err)
	}
	return nil
}

func (s *store) deleteMessage(ctx context.Context, chatID, eventID string) error {
	_, err := s.db.Exec(ctx, `delete from public.messages where chat_id = $1 and event_id = $2`, chatID, eventID)
	return err
}
