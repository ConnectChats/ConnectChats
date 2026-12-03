// Which of each bridge's own tables keep message text. The pruner (pruner.ts) deletes from them, and the
// database role it runs as is granted these tables and nothing else in a bridge's database.

export interface PruneSpec {
    /**
     * Tables holding a history import. A login's rows are deleted once its user's import has been quiet for
     * historyRetentionMs. `loginColumn` holds the user_login id; `insertedColumn` (seconds) keeps rows that
     * just arrived.
     */
    history: { table: string; loginColumn: string; bridgeIdColumn?: string; insertedColumn?: string }[]
    /** Buffers that keep a plaintext only when handling failed. Rows older than bufferRetentionMs go; `timeColumn` is in milliseconds. */
    buffers: { table: string; timeColumn: string }[]
}

export const NO_PRUNE: PruneSpec = { history: [], buffers: [] }

// whatsmeow keeps these for WhatsApp, and for Messenger's encrypted chats, which use the same protocol.
const WHATSMEOW_BUFFERS = [
    { table: "whatsmeow_retry_buffer", timeColumn: "timestamp" },
    { table: "whatsmeow_event_buffer", timeColumn: "insert_timestamp" },
]

/** By network id. A network that is not listed keeps no message text in its bridge's tables. */
export const PRUNE: Record<string, PruneSpec> = {
    whatsapp: {
        history: [{ table: "whatsapp_history_sync_message", loginColumn: "user_login_id", bridgeIdColumn: "bridge_id", insertedColumn: "inserted_time" }],
        buffers: WHATSMEOW_BUFFERS,
    },
    signal: {
        // The messages of a history transfer from the phone, kept until the bridge has backfilled them.
        history: [{ table: "signalmeow_backup_message", loginColumn: "account_id" }],
        buffers: [{ table: "signalmeow_event_buffer", timeColumn: "insert_timestamp" }],
    },
    facebook: { history: [], buffers: WHATSMEOW_BUFFERS },
}

export function pruneSpec(network: string): PruneSpec {
    return PRUNE[network] ?? NO_PRUNE
}

/** Every bridge table the pruner deletes from. */
export function pruneTables(network: string): string[] {
    const { history, buffers } = pruneSpec(network)
    return [...history, ...buffers].map((t) => t.table)
}
