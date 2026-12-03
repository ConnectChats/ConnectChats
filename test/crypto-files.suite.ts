// The tests of crypto.ts, as a function of the test runner: the same tests run here under Node and, called from
// the services that use this module, in the runtimes they run in (Node and workerd).
import { attachmentAad, FILE_PIECE, generateDataKeyPair, newEpoch, openBytes, openBytesStream, openEpoch, sealBytes, sealedFileSize } from "../crypto.ts"
import type { Runner } from "./runner.ts"

export function cryptoFilesSuite({ describe, it, expect }: Runner): void {
    const AAD = attachmentAad("chat", "$ev", "original")

    /** Bytes that differ from piece to piece, so a swapped piece would show. */
    function file(size: number): Uint8Array<ArrayBuffer> {
        const bytes = new Uint8Array(size)
        for (let i = 0; i < size; i++) bytes[i] = (i * 31 + (i >> 16)) & 0xff
        return bytes
    }

    async function keys() {
        const { publicKey, dataKey } = await generateDataKeyPair()
        const epoch = await newEpoch(publicKey)
        return { seal: epoch.key, open: await openEpoch(dataKey, publicKey, epoch.ephPublic) }
    }

    const same = (a: Uint8Array, b: Uint8Array) => a.length === b.length && a.every((v, i) => v === b[i])

    describe("crypto files", () => {
        it("a file of any size opens to itself with the data key, at the size foretold", async () => {
            const k = await keys()
            for (const size of [0, 1, 1000, FILE_PIECE - 1, FILE_PIECE, FILE_PIECE + 1, 2 * FILE_PIECE, 2 * FILE_PIECE + 12345]) {
                const plain = file(size)
                const sealed = await sealBytes(k.seal, AAD, plain)
                expect(sealed.length).toBe(sealedFileSize(size))
                expect(same(await openBytes(k.open, AAD, sealed), plain)).toBe(true)
            }
        })

        it("the sealed file shows none of the file and differs each time", async () => {
            const k = await keys()
            const plain = new Uint8Array(new TextEncoder().encode("climbing on saturday ".repeat(50)))
            const a = await sealBytes(k.seal, AAD, plain)
            const b = await sealBytes(k.seal, AAD, plain)
            expect(new TextDecoder().decode(a)).not.toContain("climbing")
            expect(same(a, b)).toBe(false)
        })

        it("opens as a stream whatever the size of the pieces it arrives in", async () => {
            const k = await keys()
            const plain = file(2 * FILE_PIECE + 777)
            const sealed = await sealBytes(k.seal, AAD, plain)
            for (const step of [1 << 16, FILE_PIECE + 16, 3 * FILE_PIECE]) {
                const source = new ReadableStream<Uint8Array>({
                    start(controller) {
                        for (let at = 0; at < sealed.length; at += step) controller.enqueue(sealed.subarray(at, at + step))
                        controller.close()
                    },
                })
                const opened = new Uint8Array(await new Response(openBytesStream(k.open, AAD, source)).arrayBuffer())
                expect(same(opened, plain)).toBe(true)
            }
        })

        it("fails for another key, another aad, a changed byte or a wrong header", async () => {
            const k = await keys()
            const other = await keys()
            const sealed = await sealBytes(k.seal, AAD, file(FILE_PIECE + 10))
            await expect(openBytes(other.open, AAD, sealed)).rejects.toThrow()
            await expect(openBytes(k.open, attachmentAad("chat", "$ev", "preview"), sealed)).rejects.toThrow()
            await expect(openBytes(k.open, attachmentAad("chat", "$other", "original"), sealed)).rejects.toThrow()
            for (const at of [20, sealed.length - 1]) {
                const changed = sealed.slice()
                changed[at] ^= 1
                await expect(openBytes(k.open, AAD, changed)).rejects.toThrow()
            }
            const renamed = sealed.slice()
            renamed[0] = 0x58
            await expect(openBytes(k.open, AAD, renamed)).rejects.toThrow("not a sealed file")
        })

        it("fails when the file is cut short, also exactly between two pieces", async () => {
            const k = await keys()
            const sealed = await sealBytes(k.seal, AAD, file(2 * FILE_PIECE))
            const firstPieceEnd = 12 + FILE_PIECE + 16
            for (const length of [0, 5, 12, firstPieceEnd, sealed.length - 1]) {
                await expect(openBytes(k.open, AAD, sealed.slice(0, length))).rejects.toThrow()
            }
        })

        it("a stream of a file cut short fails at its end, after the pieces that were whole", async () => {
            const k = await keys()
            const sealed = await sealBytes(k.seal, AAD, file(2 * FILE_PIECE))
            const cut = new ReadableStream<Uint8Array>({
                start(controller) {
                    controller.enqueue(sealed.subarray(0, sealed.length - 40))
                    controller.close()
                },
            })
            const reader = openBytesStream(k.open, AAD, cut).getReader()
            expect((await reader.read()).value?.length).toBe(FILE_PIECE)
            await expect(reader.read()).rejects.toThrow()
        })

        it("fails when pieces are swapped or one is repeated", async () => {
            const k = await keys()
            const sealed = await sealBytes(k.seal, AAD, file(3 * FILE_PIECE))
            const piece = FILE_PIECE + 16
            const first = sealed.slice(12, 12 + piece)
            const second = sealed.slice(12 + piece, 12 + 2 * piece)
            const swapped = sealed.slice()
            swapped.set(second, 12)
            swapped.set(first, 12 + piece)
            await expect(openBytes(k.open, AAD, swapped)).rejects.toThrow()
            const repeated = sealed.slice()
            repeated.set(first, 12 + piece)
            await expect(openBytes(k.open, AAD, repeated)).rejects.toThrow()
        })
    })
}
