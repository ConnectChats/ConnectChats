// Package epochs keeps the epoch each user's new text is sealed with (the Go form of gateway/epochs.ts EpochStore).
// An epoch's AES key stays in memory only, so a new epoch starts with every process and after maxAge.
package epochs

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ConnectChats/ConnectChats/go/seal"
)

// NoKeyMessage is what a caller is told when the account has no data key. The Worker goes by the reason
// beside it ("key_missing"), never by these words.
const NoKeyMessage = "Your account is not fully set up yet. Sign out and sign in again, then retry."

// ErrNoKey: the user has no data key yet, so nothing can be stored for them until their sign-in hands it over.
var ErrNoKey = errors.New(NoKeyMessage)

// Epoch seals text for one user until it is replaced.
type Epoch struct {
	ID        int64
	Key       *seal.Key
	startedAt time.Time
}

type Store struct {
	db     *pgxpool.Pool
	maxAge time.Duration

	mu         sync.Mutex
	epochs     map[string]*Epoch
	generation map[string]int // bumped by Forget, so an epoch made from the old key while the key changed is not kept
}

func New(db *pgxpool.Pool, maxAge time.Duration) *Store {
	return &Store{db: db, maxAge: maxAge, epochs: map[string]*Epoch{}, generation: map[string]int{}}
}

// Current gives the user's epoch, starting one when there is none or it is too old.
func (s *Store) Current(ctx context.Context, userID string) (*Epoch, error) {
	s.mu.Lock()
	e := s.epochs[userID]
	generation := s.generation[userID]
	s.mu.Unlock()
	if e != nil && time.Since(e.startedAt) < s.maxAge {
		// Another process may have deleted the user's epochs since (a changed data key deletes them, through
		// whichever copy of the API took the request). Sealing with an epoch whose row is gone would fail
		// every write for this user until the kept one grew too old, so the row is checked each time: one
		// lookup by primary key.
		var kept bool
		if err := s.db.QueryRow(ctx, `select exists (select 1 from key_epochs where id = $1 and user_id = $2)`, e.ID, userID).Scan(&kept); err != nil {
			return nil, err
		}
		if kept {
			return e, nil
		}
		s.Forget(userID)
		generation++
	}
	var publicKey *string
	err := s.db.QueryRow(ctx, `select data_public_key from users where user_id = $1`, userID).Scan(&publicKey)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (publicKey == nil || *publicKey == "")) {
		return nil, ErrNoKey
	} else if err != nil {
		return nil, err
	}
	ephPublic, key, err := seal.NewEpoch(*publicKey)
	if err != nil {
		return nil, err
	}
	e = &Epoch{Key: key, startedAt: time.Now()}
	// Only while the key is still the one the epoch was made for.
	err = s.db.QueryRow(ctx, `
		insert into key_epochs (user_id, eph_public)
		select user_id, $2 from users where user_id = $1 and data_public_key = $3
		returning id`, userID, ephPublic, *publicKey).Scan(&e.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoKey
	} else if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.generation[userID] == generation {
		s.epochs[userID] = e
	}
	s.mu.Unlock()
	return e, nil
}

// Forget drops the user's epoch, after their key changed.
func (s *Store) Forget(userID string) {
	s.mu.Lock()
	delete(s.epochs, userID)
	s.generation[userID]++
	s.mu.Unlock()
}

// For gives the ephemeral public keys of the given epochs of one user, keyed by epoch id as text, for a
// response that contains sealed text (gateway/epochs.ts epochsFor).
func For(ctx context.Context, db *pgxpool.Pool, userID string, ids []int64) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := db.Query(ctx, `select id, eph_public from key_epochs where user_id = $1 and id = any($2::bigint[])`, userID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var ephPublic string
		if err = rows.Scan(&id, &ephPublic); err != nil {
			return nil, err
		}
		out[strconv.FormatInt(id, 10)] = ephPublic
	}
	return out, rows.Err()
}
