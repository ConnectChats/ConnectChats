import { describe, expect, it } from "vitest"
import {
    draftAad,
    generateDataKeyPair,
    generateShareSecret,
    loginKeyAad,
    messageAad,
    newEpoch,
    seal,
    unwrapKeyWithPrivateKey,
    unwrapKeyWithSecret,
    wrapKeyForPublicKey,
    wrapKeyWithSecret,
} from "../crypto.ts"
import { SealedTextError, textOpener } from "../worker/opener.ts"

describe("worker/opener", () => {
    it("opens texts of several epochs with the data key", async () => {
        const { publicKey, dataKey } = await generateDataKeyPair()
        const first = await newEpoch(publicKey)
        const second = await newEpoch(publicKey)
        const epochs = { "1": first.ephPublic, "2": second.ephPublic }
        const open = textOpener(dataKey)
        expect(await open(epochs, messageAad("chat", "$a"), await seal(first.key, 1, messageAad("chat", "$a"), "hello"))).toBe("hello")
        expect(await open(epochs, draftAad("d1"), await seal(second.key, 2, draftAad("d1"), "a draft"))).toBe("a draft")
    })

    it("opens shared login epochs via extra key ring and wraps/unwraps keys", async () => {
        const owner = await generateDataKeyPair()
        const recipient = await generateDataKeyPair()
        const login = await generateDataKeyPair()
        const aad = loginKeyAad("owner-1", "whatsapp", "login-1", 1)

        // Wrap for invite secret, then re-wrap for recipient public key
        const secret = generateShareSecret()
        const forInvite = await wrapKeyWithSecret(secret, aad, login.dataKey)
        const recoveredFromInvite = await unwrapKeyWithSecret(secret, aad, forInvite)
        expect(recoveredFromInvite).toBe(login.dataKey)
        await expect(unwrapKeyWithSecret(generateShareSecret(), aad, forInvite)).rejects.toThrow()

        const forRecipient = await wrapKeyForPublicKey(recipient.publicKey, aad, recoveredFromInvite)
        const recipientLoginKey = await unwrapKeyWithPrivateKey(recipient.dataKey, aad, forRecipient)
        expect(recipientLoginKey).toBe(login.dataKey)
        await expect(unwrapKeyWithPrivateKey(owner.dataKey, aad, forRecipient)).rejects.toThrow()

        const ownEpoch = await newEpoch(recipient.publicKey)
        const sharedEpoch = await newEpoch(login.publicKey)
        const epochs = { "1": ownEpoch.ephPublic, "2": sharedEpoch.ephPublic }
        const epochKeys = { "2": "login-key-1" }

        const open = textOpener(recipient.dataKey, { byId: { "login-key-1": recipientLoginKey }, epochKeys })
        expect(await open(epochs, messageAad("c1", "$1"), await seal(ownEpoch.key, 1, messageAad("c1", "$1"), "own msg"))).toBe("own msg")
        expect(await open(epochs, messageAad("c2", "$2"), await seal(sharedEpoch.key, 2, messageAad("c2", "$2"), "shared msg"))).toBe("shared msg")
    })

    it("fails without the data key, with another user's key, for another row and for an unknown epoch", async () => {
        const { publicKey, dataKey } = await generateDataKeyPair()
        const other = await generateDataKeyPair()
        const epoch = await newEpoch(publicKey)
        const epochs = { "1": epoch.ephPublic }
        const sealed = await seal(epoch.key, 1, messageAad("chat", "$a"), "hello")
        await expect(textOpener(undefined)(epochs, messageAad("chat", "$a"), sealed)).rejects.toBeInstanceOf(SealedTextError)
        await expect(textOpener(other.dataKey)(epochs, messageAad("chat", "$a"), sealed)).rejects.toBeInstanceOf(SealedTextError)
        await expect(textOpener(dataKey)(epochs, messageAad("chat", "$b"), sealed)).rejects.toBeInstanceOf(SealedTextError)
        await expect(textOpener(dataKey)({}, messageAad("chat", "$a"), sealed)).rejects.toBeInstanceOf(SealedTextError)
    })

    it("the failure carries no text", async () => {
        const error = await textOpener(undefined)({}, "aad", { e: 1, d: "" }).catch((err: unknown) => err)
        expect(String(error)).toBe("SealedTextError: A stored text could not be opened with this data key")
    })
})
