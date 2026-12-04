// Helper for sealfile_test.go: opens with crypto.ts what the Go API sealed, the way the Worker does.
import { createHash } from "node:crypto"
import { readFileSync } from "node:fs"
import { generateDataKeyPair, open, openBytes, openEpoch } from "../../../crypto.ts"

const input = JSON.parse(process.argv[2])
let out
if (input.op === "keys") {
    out = await generateDataKeyPair()
} else if (input.op === "open") {
    const epochKey = await openEpoch(input.dataKey, input.publicKey, input.ephPublic)
    out = []
    for (const file of input.files) {
        try {
            // The file's own key is sealed for the user under the same aad as the file.
            const raw = Buffer.from(await open(epochKey, file.aad, { e: 1, d: file.keyCt }), "base64url")
            const fileKey = await crypto.subtle.importKey("raw", raw, { name: "AES-GCM" }, false, ["decrypt"])
            const opened = await openBytes(fileKey, file.openAad ?? file.aad, new Uint8Array(readFileSync(file.path)))
            out.push({ size: opened.length, sha256: createHash("sha256").update(opened).digest("hex") })
        } catch (err) {
            out.push({ error: String(err instanceof Error ? err.name : err) })
        }
    }
}
process.stdout.write(JSON.stringify(out))
