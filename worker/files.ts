// Opening a kept file, and the short-lived links that download one.
//
// A file is sealed with a key of its own (gateway/seal.ts sealFile), and that key is sealed for the user. Once the
// user's data key has opened the file's key, the file is read with openBytes or openBytesStream (crypto.ts).

import { base64url, fromBase64url } from "./session.ts"

const encoder = new TextEncoder()

/** A file's own AES-256-GCM key, from its raw bytes as base64url. It opens that one file and nothing else. */
export const importFileKey = (raw: string): Promise<CryptoKey> => crypto.subtle.importKey("raw", fromBase64url(raw), "AES-GCM", false, ["decrypt"])

// ---- Download links. A link carries a random token. What the link needs to find and open its file is kept
// until the link expires, sealed with a key made from the token and stored under the token's hash. So the stored
// record alone opens nothing, and does not say which link it belongs to.

export const LINK_TOKEN_BYTES = 32

export const newLinkToken = (): Uint8Array<ArrayBuffer> => crypto.getRandomValues(new Uint8Array(LINK_TOKEN_BYTES))

/** The token of a link, from the text in its address. Null when it is not one. */
export function linkToken(text: string): Uint8Array<ArrayBuffer> | null {
    try {
        const token = fromBase64url(text)
        return token.length === LINK_TOKEN_BYTES ? token : null
    } catch {
        return null
    }
}

/** The key a link's record is sealed with, from the link's own token: without the link the record cannot be opened. */
async function linkKey(token: Uint8Array<ArrayBuffer>): Promise<CryptoKey> {
    const material = await crypto.subtle.importKey("raw", token, "HKDF", false, ["deriveKey"])
    return crypto.subtle.deriveKey({ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(0), info: encoder.encode("connectchats/file-link/v1") }, material, { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"])
}

/** The name a link's record is stored under: the hash of its token. */
export const linkRecordName = async (token: Uint8Array<ArrayBuffer>): Promise<string> => `file-link:${base64url(await crypto.subtle.digest("SHA-256", token))}`

/** Seals what a link needs, as "<nonce>.<ciphertext>". */
export async function sealLinkRecord(token: Uint8Array<ArrayBuffer>, record: object): Promise<string> {
    const iv = crypto.getRandomValues(new Uint8Array(12))
    const sealed = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-GCM", iv }, await linkKey(token), encoder.encode(JSON.stringify(record))))
    return `${base64url(iv)}.${base64url(sealed)}`
}

/** Throws when the record was not sealed for this token. */
export async function openLinkRecord<T extends object>(token: Uint8Array<ArrayBuffer>, stored: string): Promise<T> {
    const [iv, sealed] = stored.split(".").map(fromBase64url)
    return JSON.parse(new TextDecoder().decode(await crypto.subtle.decrypt({ name: "AES-GCM", iv }, await linkKey(token), sealed))) as T
}
