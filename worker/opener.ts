import { type Epochs, open, openEpoch, publicKeyOf, type Sealed } from "../crypto.ts"

/** Thrown when a sealed text does not open with the user's data key. Carries no text. */
export class SealedTextError extends Error {
    constructor() {
        super("A stored text could not be opened with this data key")
        this.name = "SealedTextError"
    }
}

export interface ExtraKeyRing {
    /** Per-login data keys (X25519 PKCS#8 base64url), keyed by login_key_id. */
    byId?: Record<string, string>
    /** Optional mapping from epoch id (as text) to login_key_id. Absent epochs use the user's own dataKey. */
    epochKeys?: Record<string, string>
}

/**
 * Opens sealed texts with a user's data key (and optional per-login shared keys). Each epoch's key is derived once
 * and kept for as long as the returned function is: make one per request, so no key outlives the request it served.
 *
 * `epochs` comes with the sealed texts: the ephemeral public key of each epoch they were sealed with.
 * `aad` is what the text was bound to when it was sealed (messageAad, draftAad and the others in crypto.ts).
 */
export function textOpener(
    dataKey: string | undefined,
    extra?: ExtraKeyRing,
): (epochs: Epochs, aad: string, sealed: Sealed, epochKeys?: Record<string, string>) => Promise<string> {
    const keys = new Map<number, Promise<CryptoKey>>()
    const publicKeys = new Map<string, Promise<string>>()

    function publicOf(dk: string): Promise<string> {
        let p = publicKeys.get(dk)
        if (!p) {
            p = publicKeyOf(dk)
            publicKeys.set(dk, p)
        }
        return p
    }

    return async function openText(epochs, aad, sealed, callEpochKeys) {
        const epochStr = String(sealed.e)
        const keyId = callEpochKeys?.[epochStr] ?? extra?.epochKeys?.[epochStr]
        const dk = keyId ? extra?.byId?.[keyId] : dataKey
        if (!dk) throw new SealedTextError()
        let key = keys.get(sealed.e)
        if (!key) {
            const ephPublic = epochs[epochStr]
            if (!ephPublic) throw new SealedTextError()
            key = publicOf(dk).then((pub) => openEpoch(dk, pub, ephPublic))
            keys.set(sealed.e, key)
        }
        try {
            return await open(await key, aad, sealed)
        } catch {
            throw new SealedTextError()
        }
    }
}
