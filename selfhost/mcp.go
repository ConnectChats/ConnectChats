package main

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const version = "0.2.0"

type listChatsIn struct {
	Network string `json:"network,omitempty" jsonschema:"only chats of this app: whatsapp, telegram, slack, discord, signal, instagram, messenger, x, bluesky, gmessages, linkedin or line"`
	Limit   int    `json:"limit,omitempty" jsonschema:"how many chats, 50 when left out, at most 200"`
}
type listChatsOut struct {
	Chats []Chat `json:"chats"`
}

type readChatIn struct {
	ChatID string `json:"chat_id" jsonschema:"the chat_id list_chats gave"`
	Before string `json:"before,omitempty" jsonschema:"only messages sent before this time (RFC 3339), to page back"`
	Limit  int    `json:"limit,omitempty" jsonschema:"how many messages, 50 when left out, at most 500"`
}
type messagesOut struct {
	Messages []Message `json:"messages"`
}

type searchIn struct {
	Query  string `json:"query" jsonschema:"words that must all appear in the message or its sender's name"`
	ChatID string `json:"chat_id,omitempty" jsonschema:"only this chat"`
	Limit  int    `json:"limit,omitempty" jsonschema:"how many matches, 30 when left out, at most 200"`
}

func clamp(n, def, max int) int {
	if n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

// newMCPServer gives the tools an AI app uses: read-only, over the chats this instance stores.
func newMCPServer(store *Store, searchScan int) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "connectchats", Title: "ConnectChats", Version: version}, &mcp.ServerOptions{
		Instructions: "ConnectChats gives read access to the user's chats in the apps they linked: WhatsApp, Telegram, Slack, Discord, Signal, Instagram, Messenger, X, Bluesky, Google Messages, LinkedIn or LINE. " +
			"Call list_chats first to find a chat_id, then read_chat or search_messages. Times are UTC.",
	})
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(s, &mcp.Tool{Name: "list_chats", Description: "List the user's chats, most recently active first.", Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, in listChatsIn) (*mcp.CallToolResult, listChatsOut, error) {
			chats, err := store.Chats(ctx, in.Network, clamp(in.Limit, 50, 200))
			return nil, listChatsOut{Chats: chats}, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "read_chat", Description: "Read a chat's messages, newest first. Page back with `before`.", Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, in readChatIn) (*mcp.CallToolResult, messagesOut, error) {
			var before *time.Time
			if in.Before != "" {
				t, err := time.Parse(time.RFC3339, in.Before)
				if err != nil {
					return nil, messagesOut{}, fmt.Errorf("before is not an RFC 3339 time: %w", err)
				}
				before = &t
			}
			msgs, err := store.Messages(ctx, in.ChatID, before, clamp(in.Limit, 50, 500))
			return nil, messagesOut{Messages: msgs}, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "search_messages", Description: fmt.Sprintf("Find messages that contain all the given words, newest first. Looks through the newest %d messages.", searchScan), Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, in searchIn) (*mcp.CallToolResult, messagesOut, error) {
			msgs, err := store.Search(ctx, in.Query, in.ChatID, clamp(in.Limit, 30, 200), searchScan)
			return nil, messagesOut{Messages: msgs}, err
		})
	return s
}

// requireToken lets a request through with the access token as a bearer token, or as the last part of the
// path (/mcp/<token>) for apps that cannot send a header.
func requireToken(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if got == "" || got == r.Header.Get("Authorization") {
			got = r.PathValue("token")
		}
		if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="connectchats"`)
			http.Error(w, "missing or wrong access token", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
