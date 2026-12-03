import { describe, expect, it } from "vitest"
import { generateDataKeyPair } from "../crypto.ts"
import { fromBase64url } from "../worker/session.ts"
import { unwrapServerKey, wrapServerKey } from "../worker/server-key.ts"

const SECRET = "server-key-secret-0123456789abcdef"

describe("worker/server-key", () => {
    it("opens the data key it wrapped, for the same account and secret", async () => {
        const { dataKey } = await generateDataKeyPair()
        const wrapped = await wrapServerKey(SECRET, "usr_a", dataKey)
        expect(await unwrapServerKey(SECRET, "usr_a", wrapped)).toBe(dataKey)
    })

    it("opens nothing for another account, another secret or a changed byte", async () => {
        const { dataKey } = await generateDataKeyPair()
        const wrapped = await wrapServerKey(SECRET, "usr_a", dataKey)
        expect(await unwrapServerKey(SECRET, "usr_b", wrapped)).toBeNull()
        expect(await unwrapServerKey(`${SECRET}x`, "usr_a", wrapped)).toBeNull()
        const bytes = fromBase64url(wrapped)
        bytes[bytes.length - 1] ^= 1
        const tampered = btoa(String.fromCharCode(...bytes)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "")
        expect(await unwrapServerKey(SECRET, "usr_a", tampered)).toBeNull()
        expect(await unwrapServerKey(SECRET, "usr_a", "not base64!")).toBeNull()
    })

    it("wraps the same key differently each time and never holds it in a readable form", async () => {
        const { dataKey } = await generateDataKeyPair()
        const first = await wrapServerKey(SECRET, "usr_a", dataKey)
        const second = await wrapServerKey(SECRET, "usr_a", dataKey)
        expect(first).not.toBe(second)
        expect(first).not.toContain(dataKey)
        expect(fromBase64url(first).length).toBe(12 + fromBase64url(dataKey).length + 16)
    })
})
