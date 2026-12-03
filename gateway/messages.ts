import { messageAad, seal } from "../crypto.ts"
import type { Sql } from "./db.ts"

/** The epoch a text is sealed with (EpochStore.current). */
export interface Epoch {
    id: number
    key: CryptoKey
}

/** One message as it arrived from a chat app. Only `body` is its text. */
export interface IncomingMessage {
    eventId: string
    senderMxid: string
    sentAt: Date
    kind: string
    body: string
    replyToEventId: string | null
    /** Set when this message edits an earlier one. */
    replaces: string | null
}

/** The chat a message belongs to, and the Matrix id of the user who owns it. */
export interface ChatRef {
    id: string
    matrix_user_id: string
}

/**
 * Seals a message's text and stores the message. The text is written nowhere else: the row gets the sealed text
 * (`body_ct`) and the id of the epoch that sealed it. An edit replaces the sealed text of the message it edits.
 *
 * `historyLag` is a Postgres interval: a message stored that long after it was sent is taken as imported history,
 * and moves the chat's import time.
 */
export async function storeMessage(sql: Sql, epoch: Epoch, chat: ChatRef, roomId: string, msg: IncomingMessage, historyLag: string): Promise<void> {
    // Sealed for the row it belongs to: an edit keeps the id of the message it replaces.
    const rowId = msg.replaces ?? msg.eventId
    const sealed = await seal(epoch.key, epoch.id, messageAad(chat.id, rowId), msg.body)

    if (msg.replaces) {
        await sql`update messages set body_ct = ${sealed.d}, epoch_id = ${epoch.id}, edited = true where chat_id = ${chat.id} and event_id = ${msg.replaces}`
        return
    }
    const fromMe = msg.senderMxid === chat.matrix_user_id
    // One statement: the sender's name as the room knows it, the message, and the chat's times.
    // Stored whatever the timestamp: bridges import history with the original time.
    await sql`
        with stored as (
            insert into messages (chat_id, event_id, sender_mxid, sender_name, from_me, sent_at, kind, body_ct, epoch_id, reply_to_event_id)
            values (${chat.id}, ${msg.eventId}, ${msg.senderMxid},
                (select display_name from members where room_id = ${roomId} and matrix_user_id = ${msg.senderMxid}),
                ${fromMe}, ${msg.sentAt}, ${msg.kind}, ${sealed.d}, ${epoch.id}, ${msg.replyToEventId})
            on conflict do nothing
            returning 1)
        update chats set
            last_message_at = greatest(coalesce(last_message_at, ${msg.sentAt}), ${msg.sentAt}),
            last_read_at = ${fromMe ? sql`greatest(coalesce(last_read_at, ${msg.sentAt}), ${msg.sentAt})` : sql`last_read_at`},
            last_history_at = case when exists (select 1 from stored) and now() > ${msg.sentAt}::timestamptz + ${historyLag}::interval then now() else last_history_at end
        where id = ${chat.id}`
}
