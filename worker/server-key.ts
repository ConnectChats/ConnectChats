// The data key of an account that has no passkey: the person chose to skip it, or their browser cannot make one.
// The service keeps that data key, wrapped with AES-256-GCM under a key derived from a server secret, and opens it
// when the person proves their email address. Bound to the account id, so a wrapped key copied to another account
// opens nothing.
//
// What this means for the server: for these accounts, whoever holds the server secret and the database can open
// the data key at any time. Accounts with a passkey are not stored this way.

import { base64url, fromBase64url } from "./session.ts"

const encoder = new TextEncoder()
const SERVER_KEY_INFO = encoder.encode("connectchats/server-key/v1")

const keys = new Map<string, Promise<CryptoKey>>()

function serverKey(secret: string): Promise<CryptoKey> {
    let key = keys.get(secret)
    if (!key) {
        key = crypto.subtle
            .importKey("raw", encoder.encode(secret), "HKDF", false, ["deriveKey"])
            .then((ikm) =>
                crypto.subtle.deriveKey({ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(), info: SERVER_KEY_INFO }, ikm, { name: "AES-GCM", length: 256 }, false, [
                    "encrypt",
                    "decrypt",
                ]),
            )
        keys.set(secret, key)
    }
    return key
}

const aad = (userId: string) => encoder.encode(`server-key:${userId}`)

/** The account's data key (base64url PKCS#8) wrapped for storage: nonce(12) || AES-256-GCM, base64url. */
export async function wrapServerKey(secret: string, userId: string, dataKey: string): Promise<string> {
    const nonce = crypto.getRandomValues(new Uint8Array(12))
    const sealed = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-GCM", iv: nonce, additionalData: aad(userId) }, await serverKey(secret), fromBase64url(dataKey)))
    const blob = new Uint8Array(nonce.length + sealed.length)
    blob.set(nonce)
    blob.set(sealed, nonce.length)
    return base64url(blob)
}

/** The data key wrapServerKey wrapped for this account, or null for anything else. */
export async function unwrapServerKey(secret: string, userId: string, wrapped: string): Promise<string | null> {
    try {
        const blob = fromBase64url(wrapped)
        if (blob.length < 12 + 16) return null
        const plain = await crypto.subtle.decrypt({ name: "AES-GCM", iv: blob.slice(0, 12), additionalData: aad(userId) }, await serverKey(secret), blob.slice(12))
        return base64url(plain)
    } catch {
        return null
    }
}
