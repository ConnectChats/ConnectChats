// Package prune names the tables of the chat-app connectors that keep message text in the clear: the
// history a phone hands over when an account is linked, and buffers of messages whose handling failed.
// ConnectChats stores text only sealed, so a connector deletes those rows once they have served their
// purpose. It is the Go form of gateway/prune-tables.ts; the deleting itself is done by the connector's
// process, which holds the database.
package prune

import "time"

// Spec names the tables of one network's connector that keep message text.
type Spec struct {
	// History holds a history import. A login's rows are deleted once its user's import has been quiet for
	// HistoryRetention.
	History []HistoryTable
	// Buffers keep a plaintext only when handling failed. Rows older than BufferRetention go.
	Buffers []BufferTable
}

type HistoryTable struct {
	Table string
	// The column holding the user_login id.
	LoginColumn string
	// The column holding the bridge id, when the table has one.
	BridgeIDColumn string
	// A column with the time a row arrived, in seconds: rows that just arrived are kept, they may belong to a
	// chat the connector has not gone through yet. Empty when the table has none.
	InsertedColumn string
}

type BufferTable struct {
	Table string
	// The column holding the row's time, in milliseconds.
	TimeColumn string
}

// whatsmeow keeps these for WhatsApp, and for Messenger's encrypted chats, which use the same protocol.
var whatsmeowBuffers = []BufferTable{
	{Table: "whatsmeow_retry_buffer", TimeColumn: "timestamp"},
	{Table: "whatsmeow_event_buffer", TimeColumn: "insert_timestamp"},
}

// Tables lists the tables by network. A network that is not listed keeps no message text in its
// connector's tables. The names are fixed here and never come from outside, so they are safe to put into a
// statement.
var Tables = map[string]Spec{
	"whatsapp": {
		History: []HistoryTable{{Table: "whatsapp_history_sync_message", LoginColumn: "user_login_id", BridgeIDColumn: "bridge_id", InsertedColumn: "inserted_time"}},
		Buffers: whatsmeowBuffers,
	},
	"signal": {
		// The messages of a history transfer from the phone, kept until the connector has gone through them.
		History: []HistoryTable{{Table: "signalmeow_backup_message", LoginColumn: "account_id"}},
		Buffers: []BufferTable{{Table: "signalmeow_event_buffer", TimeColumn: "insert_timestamp"}},
	},
	"facebook": {Buffers: whatsmeowBuffers},
}

const (
	// HistoryRetention is how long a user's import must have been quiet before the connector's copy of the
	// history is deleted.
	HistoryRetention = 15 * time.Minute
	// BufferRetention is how long a connector's retry buffer keeps a row.
	BufferRetention = 24 * time.Hour
)
