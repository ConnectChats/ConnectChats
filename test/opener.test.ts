import { describe, expect, it } from "vitest"
import { draftAad, generateDataKeyPair, messageAad, newEpoch, seal } from "../crypto.ts"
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
