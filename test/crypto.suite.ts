// The tests of crypto.ts, as a function of the test runner: the same tests run here under Node and, called from
// the services that use this module, in the runtimes they run in (Node and workerd).
import { draftAad, generateDataKeyPair, keyMatches, messageAad, newEpoch, open, openEpoch, publicKeyOf, seal } from "../crypto.ts"
import type { Runner } from "./runner.ts"

export function cryptoSuite({ describe, it, expect, vi }: Runner): void {
    describe("crypto", () => {
        it("seal then open returns the text", async () => {
            const { publicKey } = await generateDataKeyPair()
            const { key } = await newEpoch(publicKey)
            const long = "Grüße 🧗‍♀️ ".repeat(400).slice(0, 4000)
            for (const text of ["meet at noon", "", long]) {
                const sealed = await seal(key, 7, messageAad("chat", "$ev"), text)
                expect(sealed.e).toBe(7)
                expect(await open(key, messageAad("chat", "$ev"), sealed)).toBe(text)
            }
        })

        it("openEpoch with the data key derives the key newEpoch made", async () => {
            const { publicKey, dataKey } = await generateDataKeyPair()
            const epoch = await newEpoch(publicKey)
            const sealed = await seal(epoch.key, 1, draftAad("d1"), "hello")
            const opened = await openEpoch(dataKey, publicKey, epoch.ephPublic)
            expect(await open(opened, draftAad("d1"), sealed)).toBe("hello")
            // And the other way round.
            const back = await seal(opened, 1, draftAad("d1"), "reply")
            expect(await open(epoch.key, draftAad("d1"), back)).toBe("reply")
        })

        it("open fails with a different aad", async () => {
            const { publicKey } = await generateDataKeyPair()
            const { key } = await newEpoch(publicKey)
            const sealed = await seal(key, 1, messageAad("chat-a", "$1"), "secret")
            await expect(open(key, messageAad("chat-a", "$2"), sealed)).rejects.toThrow()
            await expect(open(key, messageAad("chat-b", "$1"), sealed)).rejects.toThrow()
        })

        it("open fails with another user's data key", async () => {
            const alice = await generateDataKeyPair()
            const bob = await generateDataKeyPair()
            const epoch = await newEpoch(alice.publicKey)
            const sealed = await seal(epoch.key, 1, draftAad("d"), "secret")
            const wrong = await openEpoch(bob.dataKey, alice.publicKey, epoch.ephPublic)
            await expect(open(wrong, draftAad("d"), sealed)).rejects.toThrow()
        })

        it("open fails when one byte of d is changed", async () => {
            const { publicKey } = await generateDataKeyPair()
            const { key } = await newEpoch(publicKey)
            const sealed = await seal(key, 1, draftAad("d"), "secret")
            const i = 20
            const flipped = sealed.d[i] === "A" ? "B" : "A"
            const d = sealed.d.slice(0, i) + flipped + sealed.d.slice(i + 1)
            await expect(open(key, draftAad("d"), { e: 1, d })).rejects.toThrow()
        })

        it("two seals of the same text differ", async () => {
            const { publicKey } = await generateDataKeyPair()
            const { key } = await newEpoch(publicKey)
            const a = await seal(key, 1, draftAad("d"), "same")
            const b = await seal(key, 1, draftAad("d"), "same")
            expect(a.d).not.toBe(b.d)
        })

        it("keyMatches is true for a pair and false across pairs", async () => {
            const one = await generateDataKeyPair()
            const two = await generateDataKeyPair()
            expect(await keyMatches(one.dataKey, one.publicKey)).toBe(true)
            expect(await keyMatches(one.dataKey, two.publicKey)).toBe(false)
            expect(await keyMatches("not a key", one.publicKey)).toBe(false)
        })

        it("publicKeyOf gives the public half of a data key", async () => {
            const one = await generateDataKeyPair()
            const two = await generateDataKeyPair()
            expect(await publicKeyOf(one.dataKey)).toBe(one.publicKey)
            expect(await publicKeyOf(two.dataKey)).toBe(two.publicKey)
            await expect(publicKeyOf("not a key")).rejects.toThrow()
        })

        it("ephemeral and probe private keys are not extractable; only the data key pair is", async () => {
            const generate = vi.spyOn(crypto.subtle, "generateKey")
            try {
                const { publicKey, dataKey } = await generateDataKeyPair()
                expect(generate.mock.calls.map((c: unknown[]) => c[1])).toEqual([true])
                generate.mockClear()
                await newEpoch(publicKey)
                await keyMatches(dataKey, publicKey)
                expect(generate.mock.calls.map((c: unknown[]) => c[1])).toEqual([false, false])
            } finally {
                generate.mockRestore()
            }
        })

        it("uses base64url without padding", async () => {
            const { publicKey, dataKey } = await generateDataKeyPair()
            const { key, ephPublic } = await newEpoch(publicKey)
            const sealed = await seal(key, 1, draftAad("d"), "x")
            for (const s of [publicKey, dataKey, ephPublic, sealed.d]) expect(s).toMatch(/^[A-Za-z0-9_-]+$/)
        })
    })
}
