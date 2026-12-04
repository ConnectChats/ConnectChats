// Helper for seal_test.go: runs crypto.ts on the test's input.
import { generateDataKeyPair, newEpoch, open, openEpoch, seal } from "../../../crypto.ts"

const input = JSON.parse(process.argv[2])
const b64url = (bytes) => Buffer.from(bytes).toString("base64url")
let out
if (input.op === "keys") {
    const pair = await generateDataKeyPair()
    // The raw private key is the last 32 bytes of the PKCS#8 form.
    out = { ...pair, privateRaw: b64url(Buffer.from(pair.dataKey, "base64url").subarray(-32)) }
} else if (input.op === "open") {
    const key = await openEpoch(input.dataKey, input.publicKey, input.ephPublic)
    out = { text: await open(key, input.aad, { e: 1, d: input.d }) }
} else if (input.op === "seal") {
    const epoch = await newEpoch(input.publicKey)
    out = { ephPublic: epoch.ephPublic, d: (await seal(epoch.key, 1, input.aad, input.text)).d }
}
process.stdout.write(JSON.stringify(out))
