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

func loginCacheKey(userID, network, loginID string) string {
	return "login:" + userID + ":" + network + ":" + loginID
}

// ForgetLogin drops the cached epoch for a linked login after its shared key is created or rotated.
func (s *Store) ForgetLogin(userID, network, loginID string) {
	k := loginCacheKey(userID, network, loginID)
	s.mu.Lock()
	delete(s.epochs, k)
	s.generation[k]++
	s.mu.Unlock()
}

// CurrentForLogin gives the active epoch for a linked login's shared key, falling back to Current(ctx, userID)
// when the login has no dedicated key in login_keys.
func (s *Store) CurrentForLogin(ctx context.Context, userID, network, loginID string) (*Epoch, error) {
	if network == "" || loginID == "" {
		return s.Current(ctx, userID)
	}
	var keyID, publicKey string
	err := s.db.QueryRow(ctx, `
		select id::text, public_key from login_keys
		where user_id = $1 and network = $2 and login_id = $3 and active
		order by version desc limit 1`, userID, network, loginID).Scan(&keyID, &publicKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.Current(ctx, userID)
	} else if err != nil {
		return nil, err
	}
	cacheKey := loginCacheKey(userID, network, loginID)
	s.mu.Lock()
	e := s.epochs[cacheKey]
	generation := s.generation[cacheKey]
	s.mu.Unlock()
	if e != nil && time.Since(e.startedAt) < s.maxAge {
		var kept bool
		if err := s.db.QueryRow(ctx, `select exists (select 1 from key_epochs where id = $1 and login_key_id = $2::uuid)`, e.ID, keyID).Scan(&kept); err != nil {
			return nil, err
		}
		if kept {
			return e, nil
		}
		s.ForgetLogin(userID, network, loginID)
		generation++
	}
	ephPublic, key, err := seal.NewEpoch(publicKey)
	if err != nil {
		return nil, err
	}
	e = &Epoch{Key: key, startedAt: time.Now()}
	err = s.db.QueryRow(ctx, `
		insert into key_epochs (user_id, eph_public, login_key_id)
		select user_id, $2, id from login_keys where id = $1::uuid and active
		returning id`, keyID, ephPublic).Scan(&e.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.Current(ctx, userID)
	} else if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.generation[cacheKey] == generation {
		s.epochs[cacheKey] = e
	}
	s.mu.Unlock()
	return e, nil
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

// ForWithKeys returns the ephemeral public keys and optional login_key_id for the given epoch ids.
// Callers must have already verified authorization to read the rows referencing these epochs.
func ForWithKeys(ctx context.Context, db *pgxpool.Pool, ids []int64) (map[string]string, map[string]string, error) {
	out := map[string]string{}
	keys := map[string]string{}
	if len(ids) == 0 {
		return out, keys, nil
	}
	rows, err := db.Query(ctx, `select id, eph_public, login_key_id::text from key_epochs where id = any($1::bigint[])`, ids)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var ephPublic string
		var keyID *string
		if err = rows.Scan(&id, &ephPublic, &keyID); err != nil {
			return nil, nil, err
		}
		k := strconv.FormatInt(id, 10)
		out[k] = ephPublic
		if keyID != nil && *keyID != "" {
			keys[k] = *keyID
		}
	}
	return out, keys, rows.Err()
}
