// A signed-in session without anything stored on the server: "<userId>.<expiresAt>.<sealedDataKey>.<signature>",
// signed with HMAC-SHA256. The data key is sealed with AES-256-GCM under a key derived from the server's session
// secret, so the browser holds it only in a form it cannot read, and the server keeps it nowhere.
//
// What this means for the server: while a session lasts, whoever holds both the session secret and the user's
// cookie can open that user's data key. Without the cookie the secret opens nothing.

export const SESSION_TTL_MS = 30 * 24 * 60 * 60 * 1000

const encoder = new TextEncoder()
const SESSION_KEY_INFO = encoder.encode("connectchats/session-key/v1")

export function base64url(bytes: ArrayBuffer | Uint8Array): string {
    let binary = ""
    for (const byte of new Uint8Array(bytes)) binary += String.fromCharCode(byte)
    return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "")
}

export function fromBase64url(text: string): Uint8Array<ArrayBuffer> {
    if (!/^[A-Za-z0-9_-]*$/.test(text)) throw new Error("bad base64url")
    const binary = atob(text.replace(/-/g, "+").replace(/_/g, "/") + "=".repeat((4 - (text.length % 4)) % 4))
    const bytes = new Uint8Array(binary.length)
    for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i)
    return bytes
}

export async function hmac(secret: string, message: string): Promise<string> {
    const key = await crypto.subtle.importKey("raw", encoder.encode(secret), { name: "HMAC", hash: "SHA-256" }, false, ["sign"])
    return base64url(await crypto.subtle.sign("HMAC", key, encoder.encode(message)))
}

// Cloudflare Workers compare in constant time with this method of their own, which other runtimes' types do not list.
const constantTime = crypto.subtle as SubtleCrypto & { timingSafeEqual(a: BufferSource, b: BufferSource): boolean }

/** Whether two strings are equal, in a time that does not depend on where they differ. Workers only. */
export function sameString(a: string, b: string): boolean {
    const x = encoder.encode(a)
    const y = encoder.encode(b)
    return x.byteLength === y.byteLength && constantTime.timingSafeEqual(x, y)
}

const sessionKeys = new Map<string, Promise<CryptoKey>>()

function sessionKey(secret: string): Promise<CryptoKey> {
    let key = sessionKeys.get(secret)
    if (!key) {
        key = crypto.subtle
            .importKey("raw", encoder.encode(secret), "HKDF", false, ["deriveKey"])
            .then((ikm) =>
                crypto.subtle.deriveKey({ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(), info: SESSION_KEY_INFO }, ikm, { name: "AES-GCM", length: 256 }, false, [
                    "encrypt",
                    "decrypt",
                ]),
            )
        sessionKeys.set(secret, key)
    }
    return key
}

export interface Session {
    userId: string
    dataKey: string
}

export async function signSession(userId: string, dataKey: string, secret: string, now = Date.now()): Promise<string> {
    const head = `${userId}.${now + SESSION_TTL_MS}`
    const nonce = crypto.getRandomValues(new Uint8Array(12))
    const sealed = new Uint8Array(
        await crypto.subtle.encrypt({ name: "AES-GCM", iv: nonce, additionalData: encoder.encode(`session:${head}`) }, await sessionKey(secret), fromBase64url(dataKey)),
    )
    const blob = new Uint8Array(nonce.length + sealed.length)
    blob.set(nonce)
    blob.set(sealed, nonce.length)
    const payload = `${head}.${base64url(blob)}`
    return `${payload}.${await hmac(secret, `session:${payload}`)}`
}

/** The signed-in user and their data key, or null when the cookie is missing, forged, expired or in the old format. */
export async function readSession(cookieValue: string | undefined, secret: string, now = Date.now()): Promise<Session | null> {
    const parts = cookieValue?.split(".")
    if (!parts || parts.length !== 4) return null
    const [userId, expiresAt, sealed, signature] = parts
    if (!sameString(signature, await hmac(secret, `session:${userId}.${expiresAt}.${sealed}`))) return null
    const expiry = Number(expiresAt)
    if (!Number.isFinite(expiry) || expiry <= now) return null
    try {
        const blob = fromBase64url(sealed)
        const plain = await crypto.subtle.decrypt(
            { name: "AES-GCM", iv: blob.slice(0, 12), additionalData: encoder.encode(`session:${userId}.${expiresAt}`) },
            await sessionKey(secret),
            blob.slice(12),
        )
        return { userId, dataKey: base64url(plain) }
    } catch {
        return null
    }
}
