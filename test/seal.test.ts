import { describe, expect, it } from "vitest"
import { attachmentAad, draftAad, generateDataKeyPair, newEpoch, open, openBytes, openEpoch, transcriptAad } from "../crypto.ts"
import { sealAttachmentName, sealDraft, sealFile, sealTranscript } from "../gateway/seal.ts"
import { importFileKey, linkRecordName, linkToken, newLinkToken, openLinkRecord, sealLinkRecord } from "../worker/files.ts"
import { base64url } from "../worker/session.ts"

async function user() {
    const { publicKey, dataKey } = await generateDataKeyPair()
    const { ephPublic, key } = await newEpoch(publicKey)
    return { epoch: { id: 7, key }, opened: await openEpoch(dataKey, publicKey, ephPublic) }
}

describe("gateway/seal", () => {
    it("each kind of text opens only as what it was sealed as", async () => {
        const { epoch, opened } = await user()
        const draft = await sealDraft(epoch, "d1", "a draft")
        const name = await sealAttachmentName(epoch, "chat", "$a", "photo.jpg")
        const heard = await sealTranscript(epoch, "chat", "$a", "what was said")
        expect(draft.e).toBe(7)
        expect(await open(opened, draftAad("d1"), draft)).toBe("a draft")
        expect(await open(opened, attachmentAad("chat", "$a", "name"), name)).toBe("photo.jpg")
        expect(await open(opened, transcriptAad("chat", "$a"), heard)).toBe("what was said")
        await expect(open(opened, transcriptAad("chat", "$a"), name)).rejects.toThrow()
        await expect(open(opened, draftAad("d2"), draft)).rejects.toThrow()
    })

    it("a file is sealed with a key of its own, which only the user's key opens", async () => {
        const { epoch, opened } = await user()
        const body = new Uint8Array([1, 2, 3, 4, 5])
        const aad = attachmentAad("chat", "$a", "original")
        const { sealed, keyCt } = await sealFile(epoch, "chat", "$a", "original", body)
        expect(Buffer.from(sealed).includes(Buffer.from(body))).toBe(false)
        const fileKey = await importFileKey(await open(opened, aad, { e: epoch.id, d: keyCt }))
        expect(await openBytes(fileKey, aad, sealed)).toEqual(body)
        // The same file sealed again has another key.
        const again = await sealFile(epoch, "chat", "$a", "original", body)
        const otherKey = await importFileKey(await open(opened, aad, { e: epoch.id, d: again.keyCt }))
        await expect(openBytes(otherKey, aad, sealed)).rejects.toThrow()
    })
})

describe("worker/files links", () => {
    it("a link's record opens with its token and no other", async () => {
        const token = newLinkToken()
        const stored = await sealLinkRecord(token, { objectKey: "attachments/x" })
        expect(stored).not.toContain("attachments")
        expect(await openLinkRecord(token, stored)).toEqual({ objectKey: "attachments/x" })
        await expect(openLinkRecord(newLinkToken(), stored)).rejects.toThrow()
        expect(await linkRecordName(token)).not.toContain(base64url(token))
    })

    it("only a 32-byte token is a link token", () => {
        expect(linkToken(base64url(newLinkToken()))).toHaveLength(32)
        expect(linkToken(base64url(new Uint8Array(16)))).toBeNull()
        expect(linkToken("not base64url!")).toBeNull()
    })
})
