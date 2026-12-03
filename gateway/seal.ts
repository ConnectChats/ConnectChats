import { attachmentAad, draftAad, seal, sealBytes, type Sealed, transcriptAad } from "../crypto.ts"
import type { Epoch } from "./messages.ts"

// Everything besides a message's text that is sealed for a user. Each is bound to the row it belongs to, so a
// ciphertext copied to another row fails to open.

/** The text of a reply an AI app drafted. The draft's id is chosen before it is stored, since it is part of the seal. */
export const sealDraft = (epoch: Epoch, draftId: string, text: string): Promise<Sealed> => seal(epoch.key, epoch.id, draftAad(draftId), text)

/** The name of a message's file. */
export const sealAttachmentName = (epoch: Epoch, chatId: string, eventId: string, name: string): Promise<Sealed> =>
    seal(epoch.key, epoch.id, attachmentAad(chatId, eventId, "name"), name)

/** What a voice message says. */
export const sealTranscript = (epoch: Epoch, chatId: string, eventId: string, text: string): Promise<Sealed> =>
    seal(epoch.key, epoch.id, transcriptAad(chatId, eventId), text)

const base64url = (bytes: Uint8Array) => Buffer.from(bytes).toString("base64url")

/**
 * Seals one copy of a message's file (`variant`: the file itself or a picture's smaller copy) with a key of its
 * own, and that key for the user. `sealed` goes to the object store; `keyCt` is stored beside the message.
 */
export async function sealFile(epoch: Epoch, chatId: string, eventId: string, variant: string, body: Uint8Array<ArrayBuffer>): Promise<{ sealed: Uint8Array<ArrayBuffer>; keyCt: string }> {
    const aad = attachmentAad(chatId, eventId, variant)
    const fileKey = await crypto.subtle.generateKey({ name: "AES-GCM", length: 256 }, true, ["encrypt"])
    const sealed = await sealBytes(fileKey, aad, body)
    const raw = new Uint8Array(await crypto.subtle.exportKey("raw", fileKey))
    const key = await seal(epoch.key, epoch.id, aad, base64url(raw))
    return { sealed, keyCt: key.d }
}
