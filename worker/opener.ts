import { type Epochs, open, openEpoch, publicKeyOf, type Sealed } from "../crypto.ts"

/** Thrown when a sealed text does not open with the user's data key. Carries no text. */
export class SealedTextError extends Error {
    constructor() {
        super("A stored text could not be opened with this data key")
        this.name = "SealedTextError"
    }
}

/**
 * Opens sealed texts with a user's data key. Each epoch's key is derived once and kept for as long as the
 * returned function is: make one per request, so no key outlives the request it served.
 *
 * `epochs` comes with the sealed texts: the ephemeral public key of each epoch they were sealed with.
 * `aad` is what the text was bound to when it was sealed (messageAad, draftAad and the others in crypto.ts).
 */
export function textOpener(dataKey: string | undefined): (epochs: Epochs, aad: string, sealed: Sealed) => Promise<string> {
    const keys = new Map<number, Promise<CryptoKey>>()
    let publicKey: Promise<string> | undefined

    return async function openText(epochs, aad, sealed) {
        if (!dataKey) throw new SealedTextError()
        let key = keys.get(sealed.e)
        if (!key) {
            const ephPublic = epochs[String(sealed.e)]
            if (!ephPublic) throw new SealedTextError()
            publicKey ??= publicKeyOf(dataKey)
            key = publicKey.then((pub) => openEpoch(dataKey, pub, ephPublic))
            keys.set(sealed.e, key)
        }
        try {
            return await open(await key, aad, sealed)
        } catch {
            throw new SealedTextError()
        }
    }
}
