import { expect, it } from "vitest"
import { coreDigest } from "../gateway/version.ts"
// @ts-expect-error a plain script, without types
import { digest } from "../scripts/digest.mjs"

it("a service reports the digest the script prints for the same files", async () => {
    const reported = await coreDigest()
    expect(reported).toMatch(/^[0-9a-f]{64}$/)
    expect(reported).toBe(await digest(new URL("../", import.meta.url)))
})
