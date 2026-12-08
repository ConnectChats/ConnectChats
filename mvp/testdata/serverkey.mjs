// Opens a data key the Go side wrapped, with the service's own worker/server-key.ts, and prints the public key
// that the opened PKCS#8 belongs to. Run by TestDataKeyAgainstWorker.
import { unwrapServerKey } from "../../worker/server-key.ts"
import { fromBase64url, base64url } from "../../worker/session.ts"

const { secret, userId, wrapped } = JSON.parse(process.argv[2])
const pkcs8 = await unwrapServerKey(secret, userId, wrapped)
if (!pkcs8) {
    console.log(JSON.stringify({ publicKey: null }))
} else {
    const key = await crypto.subtle.importKey("pkcs8", fromBase64url(pkcs8), { name: "X25519" }, true, ["deriveBits"])
    const jwk = await crypto.subtle.exportKey("jwk", key)
    console.log(JSON.stringify({ publicKey: base64url(fromBase64url(jwk.x)) }))
}
