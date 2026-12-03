// The details of a user's activity log (which chat, what text, what was asked), sealed with a key made from the
// user's data key. Each is nonce(12) || ciphertext || tag, as base64url.

import { base64url, fromBase64url } from "./session.ts"

/** Whose activity it is, and the data key their session carries. */
export type Owner = { userId: string; dataKey: string }

const encoder = new TextEncoder()
const KEY_INFO = encoder.encode("connectchats/activity/v1")
const NONCE_BYTES = 12

/** AES-256-GCM key for one user's activity, from their data key (HKDF, salted with the user id). */
export async function activityKey({ userId, dataKey }: Owner): Promise<CryptoKey> {
    const ikm = await crypto.subtle.importKey("raw", fromBase64url(dataKey), "HKDF", false, ["deriveKey"])
    return crypto.subtle.deriveKey({ name: "HKDF", hash: "SHA-256", salt: encoder.encode(userId), info: KEY_INFO }, ikm, { name: "AES-GCM", length: 256 }, false, [
        "encrypt",
        "decrypt",
    ])
}

/** Binds a detail to its row's owner, time and action, so it fails to open anywhere else. */
export const detailAad = (userId: string, at: number, action: string): Uint8Array<ArrayBuffer> => new Uint8Array(encoder.encode(`activity:${userId}:${at}:${action}`))

export async function sealDetail(key: CryptoKey, aad: Uint8Array<ArrayBuffer>, detail: object): Promise<string> {
    const nonce = crypto.getRandomValues(new Uint8Array(NONCE_BYTES))
    const ct = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-GCM", iv: nonce, additionalData: aad }, key, encoder.encode(JSON.stringify(detail))))
    const out = new Uint8Array(NONCE_BYTES + ct.length)
    out.set(nonce)
    out.set(ct, NONCE_BYTES)
    return base64url(out)
}

export async function openDetail<T extends object>(key: CryptoKey, aad: Uint8Array<ArrayBuffer>, sealed: string): Promise<T> {
    const bytes = fromBase64url(sealed)
    const plain = await crypto.subtle.decrypt({ name: "AES-GCM", iv: bytes.slice(0, NONCE_BYTES), additionalData: aad }, key, bytes.slice(NONCE_BYTES))
    return JSON.parse(new TextDecoder().decode(plain)) as T
}
