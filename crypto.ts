// Encryption of stored message and draft text. The backend seals, in Go (go/seal, which must match this
// file byte for byte), and the Worker (workerd) opens with what is here. WebCrypto only. Every string is
// base64url without padding.
//
// A user's data key is an X25519 private key that only their passkey unlocks; the server keeps the
// public half. The backend seals with an epoch: an ephemeral X25519 pair whose shared secret with the
// user's public key gives an AES-256-GCM key. The ephemeral public key is stored, the private half is
// dropped, so only the data key can derive that AES key again.

export interface Sealed {
    // Epoch id.
    e: number
    // nonce(12) || ciphertext || tag
    d: string
}

/** Epoch id -> ephemeral public key. */
export type Epochs = Record<string, string>

const X25519 = { name: "X25519" }
const EPOCH_INFO = new TextEncoder().encode("connectchats/epoch/v1")
const NONCE_BYTES = 12

const subtle = () => crypto.subtle

function toBase64url(bytes: Uint8Array): string {
    let binary = ""
    for (let i = 0; i < bytes.length; i++) binary += String.fromCharCode(bytes[i])
    return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "")
}

function fromBase64url(text: string): Uint8Array<ArrayBuffer> {
    if (!/^[A-Za-z0-9_-]*$/.test(text)) throw new Error("bad base64url")
    const binary = atob(text.replace(/-/g, "+").replace(/_/g, "/") + "=".repeat((4 - (text.length % 4)) % 4))
    const bytes = new Uint8Array(binary.length)
    for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i)
    return bytes
}

// workerd's types name this member `$public`; at runtime it is `public` everywhere.
const agreement = (publicKey: CryptoKey) => ({ name: "X25519", public: publicKey }) as unknown as Parameters<SubtleCrypto["deriveBits"]>[0]

const importPublic = (raw: string) => subtle().importKey("raw", fromBase64url(raw), X25519, true, [])
const importPrivate = (pkcs8: string) => subtle().importKey("pkcs8", fromBase64url(pkcs8), X25519, false, ["deriveBits"])

async function sharedSecret(privateKey: CryptoKey, publicKey: CryptoKey): Promise<Uint8Array<ArrayBuffer>> {
    return new Uint8Array(await subtle().deriveBits(agreement(publicKey), privateKey, 256))
}

async function epochKey(secret: Uint8Array<ArrayBuffer>, ephPublic: string, userPublic: string): Promise<CryptoKey> {
    const eph = fromBase64url(ephPublic)
    const user = fromBase64url(userPublic)
    const salt = new Uint8Array(eph.length + user.length)
    salt.set(eph)
    salt.set(user, eph.length)
    const ikm = await subtle().importKey("raw", secret, "HKDF", false, ["deriveKey"])
    return subtle().deriveKey({ name: "HKDF", hash: "SHA-256", salt, info: EPOCH_INFO }, ikm, { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"])
}

/** `extractable` covers only the private key: a public key can always be exported. */
async function generatePair(extractable = false): Promise<CryptoKeyPair> {
    return (await subtle().generateKey(X25519, extractable, ["deriveBits"])) as CryptoKeyPair
}

/** A new data key pair: the raw 32-byte public key and the PKCS#8 private key (the data key). */
export async function generateDataKeyPair(): Promise<{ publicKey: string; dataKey: string }> {
    const pair = await generatePair(true)
    const publicKey = new Uint8Array((await subtle().exportKey("raw", pair.publicKey)) as ArrayBuffer)
    const dataKey = new Uint8Array((await subtle().exportKey("pkcs8", pair.privateKey)) as ArrayBuffer)
    return { publicKey: toBase64url(publicKey), dataKey: toBase64url(dataKey) }
}

/** True when the data key is the private half of the public key. False for anything malformed. */
export async function keyMatches(dataKey: string, publicKey: string): Promise<boolean> {
    try {
        // Agree with a throwaway pair from both sides: the secrets are equal only for a matching pair.
        const probe = await generatePair()
        const viaData = await sharedSecret(await importPrivate(dataKey), probe.publicKey)
        const viaPublic = await sharedSecret(probe.privateKey, await importPublic(publicKey))
        let diff = viaData.length ^ viaPublic.length
        for (let i = 0; i < viaData.length && i < viaPublic.length; i++) diff |= viaData[i] ^ viaPublic[i]
        return diff === 0
    } catch {
        return false
    }
}

// X25519 of a private key with the base point u = 9 is its public key (RFC 7748, section 6.1).
const BASE_POINT = toBase64url(new Uint8Array([9, ...new Array<number>(31).fill(0)]))

/** The public half of a data key. Throws for a malformed key. */
export async function publicKeyOf(dataKey: string): Promise<string> {
    return toBase64url(await sharedSecret(await importPrivate(dataKey), await importPublic(BASE_POINT)))
}

/** Starts an epoch for a user. Store `ephPublic`; keep `key` in memory only. */
export async function newEpoch(userPublicKey: string): Promise<{ ephPublic: string; key: CryptoKey }> {
    const pair = await generatePair()
    const ephPublic = toBase64url(new Uint8Array((await subtle().exportKey("raw", pair.publicKey)) as ArrayBuffer))
    const secret = await sharedSecret(pair.privateKey, await importPublic(userPublicKey))
    return { ephPublic, key: await epochKey(secret, ephPublic, userPublicKey) }
}

/** The AES key of an epoch, derived again with the user's data key. */
export async function openEpoch(dataKey: string, userPublicKey: string, ephPublic: string): Promise<CryptoKey> {
    const secret = await sharedSecret(await importPrivate(dataKey), await importPublic(ephPublic))
    return epochKey(secret, ephPublic, userPublicKey)
}

export async function seal(key: CryptoKey, epochId: number, aad: string, text: string): Promise<Sealed> {
    const nonce = crypto.getRandomValues(new Uint8Array(NONCE_BYTES))
    const additionalData = new TextEncoder().encode(aad)
    const ct = new Uint8Array(await subtle().encrypt({ name: "AES-GCM", iv: nonce, additionalData }, key, new TextEncoder().encode(text)))
    const out = new Uint8Array(NONCE_BYTES + ct.length)
    out.set(nonce)
    out.set(ct, NONCE_BYTES)
    return { e: epochId, d: toBase64url(out) }
}

/** Throws when the key, the aad or the ciphertext is wrong. */
export async function open(key: CryptoKey, aad: string, sealed: Sealed): Promise<string> {
    const bytes = fromBase64url(sealed.d)
    if (bytes.length < NONCE_BYTES + 16) throw new Error("sealed text is too short")
    const additionalData = new TextEncoder().encode(aad)
    const plain = await subtle().decrypt({ name: "AES-GCM", iv: bytes.slice(0, NONCE_BYTES), additionalData }, key, bytes.slice(NONCE_BYTES))
    return new TextDecoder().decode(plain)
}

/** Binds a message's ciphertext to its row, so a body copied to another row fails to open. */
export const messageAad = (chatId: string, eventId: string) => `msg:${chatId}:${eventId}`
export const draftAad = (draftId: string) => `draft:${draftId}`

// ---- Files (attachments). The same epoch key as text, but in pieces, so a large file is opened as a
// stream without holding it in memory: the Worker has 128 MB, a file can be 100 MB.
//
// A sealed file is: "CCF1" || prefix(8 random bytes) || piece*. Each piece is up to FILE_PIECE bytes of the
// file sealed with AES-256-GCM (ciphertext || tag); every piece but the last is full, and an empty file is
// one empty piece. A piece's nonce is prefix || its index, and its additional data is the file's aad, the
// index and whether it is the last. So pieces cannot be reordered, dropped from the end or moved to another
// file without failing to open.

export const FILE_PIECE = 1024 * 1024
const FILE_MAGIC = new Uint8Array([0x43, 0x43, 0x46, 0x31])
const FILE_HEADER = FILE_MAGIC.length + 8
const TAG_BYTES = 16
const SEALED_PIECE = FILE_PIECE + TAG_BYTES

/** The size a file of `size` bytes has once sealed. */
export function sealedFileSize(size: number): number {
    return FILE_HEADER + size + Math.max(1, Math.ceil(size / FILE_PIECE)) * TAG_BYTES
}

function pieceParams(prefix: Uint8Array, aad: Uint8Array, index: number, last: boolean) {
    if (index > 0xffffffff) throw new Error("file is too large")
    const iv = new Uint8Array(NONCE_BYTES)
    iv.set(prefix)
    new DataView(iv.buffer).setUint32(8, index)
    const additionalData = new Uint8Array(aad.length + 6)
    additionalData.set(aad)
    // A zero byte ends the aad, so no aad can be mistaken for another one followed by an index.
    new DataView(additionalData.buffer).setUint32(aad.length + 1, index)
    additionalData[aad.length + 5] = last ? 1 : 0
    return { name: "AES-GCM", iv, additionalData }
}

/** Seals a whole file held in memory. */
export async function sealBytes(key: CryptoKey, aad: string, file: Uint8Array<ArrayBuffer>): Promise<Uint8Array<ArrayBuffer>> {
    const aadBytes = new TextEncoder().encode(aad)
    const prefix = crypto.getRandomValues(new Uint8Array(8))
    const out = new Uint8Array(sealedFileSize(file.length))
    out.set(FILE_MAGIC)
    out.set(prefix, FILE_MAGIC.length)
    const pieces = Math.max(1, Math.ceil(file.length / FILE_PIECE))
    let at = FILE_HEADER
    for (let i = 0; i < pieces; i++) {
        const piece = file.subarray(i * FILE_PIECE, (i + 1) * FILE_PIECE)
        const ct = new Uint8Array(await subtle().encrypt(pieceParams(prefix, aadBytes, i, i === pieces - 1), key, piece))
        out.set(ct, at)
        at += ct.length
    }
    return out
}

/**
 * Opens a sealed file as it arrives: reads the sealed bytes, in pieces of any size, and gives the file.
 * The returned stream fails when the key, the aad or any byte is wrong, and when the file was cut short. What
 * was read before a failure is genuine, but the file is whole only if the stream ends without one.
 */
export function openBytesStream(key: CryptoKey, aad: string, sealed: ReadableStream<Uint8Array>): ReadableStream<Uint8Array<ArrayBuffer>> {
    const aadBytes = new TextEncoder().encode(aad)
    const reader = sealed.getReader()
    let buffer = new Uint8Array(0)
    let prefix: Uint8Array | null = null
    let index = 0
    const take = (n: number) => {
        const head = buffer.slice(0, n)
        buffer = buffer.slice(n)
        return head
    }
    const openPiece = async (ct: Uint8Array<ArrayBuffer>, last: boolean) => new Uint8Array(await subtle().decrypt(pieceParams(prefix!, aadBytes, index++, last), key, ct))
    /** The next piece of the file, or null at its end. */
    async function next(): Promise<Uint8Array<ArrayBuffer> | null> {
        for (;;) {
            if (!prefix && buffer.length >= FILE_HEADER) {
                const header = take(FILE_HEADER)
                if (!FILE_MAGIC.every((b, i) => header[i] === b)) throw new Error("not a sealed file")
                prefix = header.slice(FILE_MAGIC.length)
            }
            // A full piece is the last one only if nothing follows it, which is known when more arrives or the bytes end.
            if (prefix && buffer.length > SEALED_PIECE) return openPiece(take(SEALED_PIECE), false)
            const { done, value } = await reader.read()
            if (done) {
                if (!prefix || buffer.length < TAG_BYTES) throw new Error("sealed file is cut short")
                const last = await openPiece(take(buffer.length), true)
                prefix = null
                return last
            }
            const joined = new Uint8Array(buffer.length + value.length)
            joined.set(buffer)
            joined.set(value, buffer.length)
            buffer = joined
        }
    }
    let ended = false
    return new ReadableStream({
        async pull(controller) {
            try {
                if (ended) return controller.close()
                const piece = await next()
                if (piece === null) return controller.close()
                controller.enqueue(piece)
                // The last piece was just given: nothing more to read.
                if (!prefix) {
                    ended = true
                    controller.close()
                }
            } catch (err) {
                controller.error(err)
                await reader.cancel().catch(() => {})
            }
        },
        cancel: (reason) => reader.cancel(reason),
    })
}

/** Opens a whole sealed file held in memory. Throws like openBytesStream. */
export async function openBytes(key: CryptoKey, aad: string, sealed: Uint8Array<ArrayBuffer>): Promise<Uint8Array<ArrayBuffer>> {
    if (sealed.length < FILE_HEADER + TAG_BYTES) throw new Error("sealed file is cut short")
    if (!FILE_MAGIC.every((b, i) => sealed[i] === b)) throw new Error("not a sealed file")
    const aadBytes = new TextEncoder().encode(aad)
    const prefix = sealed.subarray(FILE_MAGIC.length, FILE_HEADER)
    const body = sealed.subarray(FILE_HEADER)
    const pieces = Math.ceil(body.length / SEALED_PIECE)
    const out = new Uint8Array(body.length - pieces * TAG_BYTES)
    for (let i = 0; i < pieces; i++) {
        const ct = body.subarray(i * SEALED_PIECE, (i + 1) * SEALED_PIECE)
        if (ct.length < TAG_BYTES) throw new Error("sealed file is cut short")
        out.set(new Uint8Array(await subtle().decrypt(pieceParams(prefix, aadBytes, i, i === pieces - 1), key, ct)), i * FILE_PIECE)
    }
    return out
}

/** Binds a file's ciphertext to its message and to which copy of it this is (the file itself or a preview). */
export const attachmentAad = (chatId: string, eventId: string, variant: string) => `att:${chatId}:${eventId}:${variant}`

/** Binds a voice message's transcript to its message. */
export const transcriptAad = (chatId: string, eventId: string) => `vtx:${chatId}:${eventId}`

/** Binds a wrapped per-login key to its owner, account and key version. */
export const loginKeyAad = (ownerId: string, network: string, loginId: string, version: number) => `login-key:${ownerId}:${network}:${loginId}:${version}`

const INVITE_INFO = new TextEncoder().encode("connectchats/share-invite/v1")

async function inviteAesKey(secret: string): Promise<CryptoKey> {
    const ikm = await subtle().importKey("raw", fromBase64url(secret), "HKDF", false, ["deriveKey"])
    return subtle().deriveKey({ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(), info: INVITE_INFO }, ikm, { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"])
}

/** A random 256-bit secret (base64url) carried in an invite link's fragment (#k=...), never sent to the server. */
export function generateShareSecret(): string {
    return toBase64url(crypto.getRandomValues(new Uint8Array(32)))
}

/** Wraps a key string for a recipient's X25519 public key: "<ephPublic>.<nonce||ct>". */
export async function wrapKeyForPublicKey(recipientPublicKey: string, aad: string, keyText: string): Promise<string> {
    const { ephPublic, key } = await newEpoch(recipientPublicKey)
    const sealed = await seal(key, 0, aad, keyText)
    return `${ephPublic}.${sealed.d}`
}

/** Unwraps a key string wrapped by wrapKeyForPublicKey using the recipient's X25519 private data key. */
export async function unwrapKeyWithPrivateKey(recipientDataKey: string, aad: string, wrapped: string): Promise<string> {
    const dot = wrapped.indexOf(".")
    if (dot <= 0 || dot === wrapped.length - 1) throw new Error("malformed wrapped key")
    const ephPublic = wrapped.slice(0, dot)
    const d = wrapped.slice(dot + 1)
    const pub = await publicKeyOf(recipientDataKey)
    const key = await openEpoch(recipientDataKey, pub, ephPublic)
    return open(key, aad, { e: 0, d })
}

/** Wraps a key string with an invite link's random secret (AES-256-GCM). */
export async function wrapKeyWithSecret(secret: string, aad: string, keyText: string): Promise<string> {
    const key = await inviteAesKey(secret)
    const sealed = await seal(key, 0, aad, keyText)
    return sealed.d
}

/** Unwraps a key string wrapped by wrapKeyWithSecret. */
export async function unwrapKeyWithSecret(secret: string, aad: string, wrapped: string): Promise<string> {
    const key = await inviteAesKey(secret)
    return open(key, aad, { e: 0, d: wrapped })
}
