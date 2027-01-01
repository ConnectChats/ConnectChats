package main

// The Slack connector: reads your workspace with a user token from a Slack app you create from the manifest
// below, so it sees the channels, private channels and direct messages you are in. It fetches new messages
// every minute, and the last week on the first run.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	slackTokenKey   = "slack_token"
	slackAPI        = "https://slack.com/api"
	slackFirstSync  = 7 * 24 * time.Hour
	slackPollPeriod = time.Minute
)

// slackManifest creates the Slack app with the read scopes the connector needs, as a user token.
const slackManifest = `{"display_information":{"name":"ConnectChats","description":"Lets your own ConnectChats instance read your Slack messages."},` +
	`"oauth_config":{"scopes":{"user":["channels:history","channels:read","groups:history","groups:read","im:history","im:read","mpim:history","mpim:read","users:read"]}},` +
	`"settings":{"org_deploy_enabled":false,"socket_mode_enabled":false,"token_rotation_enabled":false}}`

// SlackAppURL opens Slack's "create an app" page with the manifest filled in.
func SlackAppURL() string {
	return "https://api.slack.com/apps?new_app=1&manifest_json=" + url.QueryEscape(slackManifest)
}

type Slack struct {
	status
	store   *Store
	apiBase string
	http    *http.Client

	mu    sync.Mutex
	token string
	wake  chan struct{}
	users map[string]string
}

func NewSlack(st *Store) *Slack {
	s := &Slack{store: st, apiBase: slackAPI, http: &http.Client{Timeout: 60 * time.Second}, wake: make(chan struct{}, 1), users: map[string]string{}}
	s.set(stateOff, "")
	return s
}

type slackError struct{ code string }

func (e slackError) Error() string { return "slack: " + e.code }

// call sends a Web API method and decodes its answer, waiting out rate limits.
func (s *Slack) call(ctx context.Context, token, method string, params url.Values, out any) error {
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.apiBase+"/"+method, strings.NewReader(params.Encode()))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := s.http.Do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			resp.Body.Close()
			wait, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(max(wait, 1)) * time.Second):
				continue
			}
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		if err != nil {
			return err
		}
		var head struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(body, &head); err != nil {
			return fmt.Errorf("slack %s: %w", method, err)
		}
		if !head.OK {
			return slackError{head.Error}
		}
		return json.Unmarshal(body, out)
	}
}

// Connect checks a user token and starts reading the workspace with it.
func (s *Slack) Connect(ctx context.Context, token string) error {
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, "xoxp-") {
		return errors.New("paste the User OAuth Token, which starts with xoxp-")
	}
	var who struct {
		Team string `json:"team"`
		User string `json:"user"`
	}
	if err := s.call(ctx, token, "auth.test", url.Values{}, &who); err != nil {
		return err
	}
	if err := s.store.SetSecret(ctx, slackTokenKey, []byte(token)); err != nil {
		return err
	}
	s.mu.Lock()
	s.token = token
	s.mu.Unlock()
	s.setAccount(joinNonEmpty(" · ", who.Team, who.User))
	s.set(stateConnecting, "Loading the last week…")
	s.poke()
	return nil
}

// Disconnect forgets the token. Stored messages stay; revoke the app in Slack to end its access there too.
func (s *Slack) Disconnect(ctx context.Context) error {
	s.mu.Lock()
	token := s.token
	s.token = ""
	s.mu.Unlock()
	if token != "" {
		var ignored struct{}
		_ = s.call(ctx, token, "auth.revoke", url.Values{}, &ignored)
	}
	s.set(stateOff, "")
	return s.store.SetSecret(ctx, slackTokenKey, nil)
}

func (s *Slack) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run syncs every minute while a token is set.
func (s *Slack) Run(ctx context.Context) {
	if token, err := s.store.Secret(ctx, slackTokenKey); err != nil {
		s.set(stateError, err.Error())
	} else if token != nil {
		var who struct {
			Team string `json:"team"`
			User string `json:"user"`
		}
		if err := s.call(ctx, string(token), "auth.test", url.Values{}, &who); err == nil {
			s.setAccount(joinNonEmpty(" · ", who.Team, who.User))
		}
		s.mu.Lock()
		s.token = string(token)
		s.mu.Unlock()
		s.set(stateConnecting, "")
	}
	timer := time.NewTicker(slackPollPeriod)
	defer timer.Stop()
	for {
		s.mu.Lock()
		token := s.token
		s.mu.Unlock()
		if token != "" {
			n, err := s.sync(ctx, token)
			var se slackError
			switch {
			case errors.As(err, &se) && (se.code == "invalid_auth" || se.code == "token_revoked" || se.code == "account_inactive"):
				s.set(stateOff, "Slack no longer accepts the token. Connect again.")
				s.mu.Lock()
				s.token = ""
				s.mu.Unlock()
			case err != nil && ctx.Err() == nil:
				slog.Error("slack", "err", err)
				s.set(stateError, err.Error())
			case err == nil:
				s.set(stateConnected, "")
				if n > 0 {
					slog.Info("slack: synced", "messages", n)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-s.wake:
		}
	}
}

type slackConversation struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsIM      bool   `json:"is_im"`
	IsMPIM    bool   `json:"is_mpim"`
	IsPrivate bool   `json:"is_private"`
	User      string `json:"user"`
}

type slackMessage struct {
	Type       string `json:"type"`
	Subtype    string `json:"subtype"`
	TS         string `json:"ts"`
	ThreadTS   string `json:"thread_ts"`
	User       string `json:"user"`
	Username   string `json:"username"`
	Text       string `json:"text"`
	ReplyCount int    `json:"reply_count"`
	LatestRe   string `json:"latest_reply"`
	BotProfile *struct {
		Name string `json:"name"`
	} `json:"bot_profile"`
	Edited *struct {
		TS string `json:"ts"`
	} `json:"edited"`
	Files []struct {
		Name string `json:"name"`
	} `json:"files"`
}

type slackPage struct {
	Meta struct {
		NextCursor string `json:"next_cursor"`
	} `json:"response_metadata"`
}

func (s *Slack) loadUsers(ctx context.Context, token string) error {
	users := map[string]string{}
	cursor := ""
	for {
		var page struct {
			slackPage
			Members []struct {
				ID      string `json:"id"`
				Name    string `json:"name"`
				Profile struct {
					RealName    string `json:"real_name"`
					DisplayName string `json:"display_name"`
				} `json:"profile"`
			} `json:"members"`
		}
		if err := s.call(ctx, token, "users.list", url.Values{"limit": {"200"}, "cursor": {cursor}}, &page); err != nil {
			return err
		}
		for _, m := range page.Members {
			users[m.ID] = firstNonEmpty(m.Profile.RealName, m.Profile.DisplayName, m.Name)
		}
		if cursor = page.Meta.NextCursor; cursor == "" {
			break
		}
	}
	s.mu.Lock()
	s.users = users
	s.mu.Unlock()
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func (s *Slack) userName(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := s.users[id]; n != "" {
		return n
	}
	return id
}

func (s *Slack) sync(ctx context.Context, token string) (int, error) {
	if err := s.loadUsers(ctx, token); err != nil {
		return 0, err
	}
	var convs []slackConversation
	cursor := ""
	for {
		var page struct {
			slackPage
			Channels []slackConversation `json:"channels"`
		}
		if err := s.call(ctx, token, "users.conversations", url.Values{"types": {"public_channel,private_channel,mpim,im"}, "exclude_archived": {"true"}, "limit": {"200"}, "cursor": {cursor}}, &page); err != nil {
			return 0, err
		}
		convs = append(convs, page.Channels...)
		if cursor = page.Meta.NextCursor; cursor == "" {
			break
		}
	}
	stored := 0
	for _, c := range convs {
		n, err := s.syncConversation(ctx, token, c)
		stored += n
		if err != nil {
			var se slackError
			if errors.As(err, &se) && (se.code == "not_in_channel" || se.code == "channel_not_found") {
				continue
			}
			return stored, err
		}
	}
	return stored, nil
}

// slackEachPage walks a cursor-paginated Slack method to its end, handing each item to handle as its page
// arrives, so a long history is never held whole in memory. A cursor that comes back twice is an error
// rather than a loop: the caller leaves its watermark where it was and the next sync retries.
func slackEachPage[T any](fetch func(cursor string) ([]T, string, error), handle func(T) error) error {
	seen := map[string]bool{}
	cursor := ""
	for {
		if seen[cursor] {
			return errors.New("slack: pagination cursor did not advance")
		}
		seen[cursor] = true
		items, next, err := fetch(cursor)
		if err != nil {
			return err
		}
		for _, item := range items {
			if err := handle(item); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		cursor = next
	}
}

func (s *Slack) syncConversation(ctx context.Context, token string, c slackConversation) (int, error) {
	key := "slack_oldest:" + c.ID
	oldest, err := s.store.Setting(ctx, key)
	if err != nil {
		return 0, err
	}
	if oldest == "" {
		oldest = strconv.FormatInt(time.Now().Add(-slackFirstSync).Unix(), 10) + ".000000"
	}
	title, kind := s.title(c)
	newest, stored := oldest, 0
	store := func(m slackMessage) error {
		if tsAfter(m.TS, newest) {
			newest = m.TS
		}
		in, ok := s.incoming(c.ID, title, kind, m)
		if !ok {
			return nil
		}
		if err := s.store.Save(ctx, in); err != nil {
			return err
		}
		stored++
		return nil
	}
	// Every page of the history since the watermark, however many there are: history comes back newest
	// first, so stopping early and then advancing the watermark would skip the older messages for good.
	// Replies of threads that started in this batch are gathered on the way and read after it.
	var parents []slackMessage
	err = slackEachPage(func(cursor string) ([]slackMessage, string, error) {
		var page struct {
			slackPage
			Messages []slackMessage `json:"messages"`
		}
		err := s.call(ctx, token, "conversations.history", url.Values{"channel": {c.ID}, "oldest": {oldest}, "limit": {"200"}, "cursor": {cursor}}, &page)
		return page.Messages, page.Meta.NextCursor, err
	}, func(m slackMessage) error {
		if m.ReplyCount > 0 {
			parents = append(parents, m)
		}
		return store(m)
	})
	if err != nil {
		return stored, err
	}
	for _, parent := range parents {
		err = slackEachPage(func(cursor string) ([]slackMessage, string, error) {
			var page struct {
				slackPage
				Messages []slackMessage `json:"messages"`
			}
			err := s.call(ctx, token, "conversations.replies", url.Values{"channel": {c.ID}, "ts": {parent.TS}, "oldest": {oldest}, "limit": {"200"}, "cursor": {cursor}}, &page)
			return page.Messages, page.Meta.NextCursor, err
		}, func(r slackMessage) error {
			if r.TS == parent.TS {
				return nil
			}
			return store(r)
		})
		if err != nil {
			return stored, err
		}
	}
	if newest != oldest {
		return stored, s.store.SetSetting(ctx, key, newest)
	}
	return stored, nil
}

func (s *Slack) title(c slackConversation) (title, kind string) {
	switch {
	case c.IsIM:
		return s.userName(c.User), "private"
	case c.IsMPIM:
		// mpdm-anna--ben--carl-1 names the people in it.
		names := strings.Split(strings.TrimSuffix(strings.TrimPrefix(c.Name, "mpdm-"), "-1"), "--")
		return strings.Join(names, ", "), "group"
	case c.IsPrivate:
		return "🔒" + c.Name, "group"
	}
	return "#" + c.Name, "group"
}

var slackMention = regexp.MustCompile(`<@([A-Z0-9]+)(?:\|[^>]*)?>`)
var slackLink = regexp.MustCompile(`<([^|>]+)\|([^>]+)>`)

// slackText makes Slack's markup readable: mentions by name, links by their text.
func (s *Slack) slackText(text string) string {
	text = slackMention.ReplaceAllStringFunc(text, func(m string) string {
		return "@" + s.userName(slackMention.FindStringSubmatch(m)[1])
	})
	text = slackLink.ReplaceAllString(text, "$2 ($1)")
	text = strings.NewReplacer("<!channel>", "@channel", "<!here>", "@here", "<!everyone>", "@everyone", "&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(text)
	return strings.NewReplacer("<", "", ">", "").Replace(text)
}

var slackSkip = map[string]bool{"channel_join": true, "channel_leave": true, "channel_topic": true, "channel_purpose": true,
	"channel_name": true, "channel_archive": true, "channel_unarchive": true, "group_join": true, "group_leave": true, "pinned_item": true}

func (s *Slack) incoming(chatID, title, kind string, m slackMessage) (Incoming, bool) {
	if m.Type != "message" || slackSkip[m.Subtype] || m.TS == "" {
		return Incoming{}, false
	}
	text := strings.TrimSpace(s.slackText(m.Text))
	for _, f := range m.Files {
		text = joinNonEmpty(" ", text, "[file "+f.Name+"]")
	}
	if text == "" {
		return Incoming{}, false
	}
	if m.ThreadTS != "" && m.ThreadTS != m.TS {
		text = "↳ " + text // a reply in a thread
	}
	sender := ""
	switch {
	case m.User != "":
		sender = s.userName(m.User)
	case m.BotProfile != nil:
		sender = m.BotProfile.Name
	default:
		sender = firstNonEmpty(m.Username, "Slack")
	}
	in := Incoming{Network: "slack", ChatID: "slack:" + chatID, ChatTitle: title, ChatKind: kind, EventID: m.TS, Sender: sender, SentAt: tsTime(m.TS), Text: text}
	if m.Edited != nil {
		t := tsTime(m.Edited.TS)
		in.EditedAt = &t
	}
	return in, true
}

// A Slack ts is seconds.microseconds as text; parsed as integers, since a float64 loses the last digits.
func tsParts(ts string) (sec, micro int64) {
	whole, frac, _ := strings.Cut(ts, ".")
	sec, _ = strconv.ParseInt(whole, 10, 64)
	frac = (frac + "000000")[:6]
	micro, _ = strconv.ParseInt(frac, 10, 64)
	return sec, micro
}

func tsTime(ts string) time.Time {
	sec, micro := tsParts(ts)
	return time.Unix(sec, micro*1000).UTC()
}

func tsAfter(a, b string) bool {
	as, am := tsParts(a)
	bs, bm := tsParts(b)
	return as > bs || as == bs && am > bm
}
