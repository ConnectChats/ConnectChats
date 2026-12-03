import { createHash } from "node:crypto"
import { readdir, readFile } from "node:fs/promises"

const sha256 = (data: string | Uint8Array) => createHash("sha256").update(data).digest("hex")

/**
 * The digest of the copy of this code the process runs, read from the files it was started from: the same
 * digest scripts/digest.mjs prints for a checkout. A service reports it so it can be compared with a commit of
 * the public repository. It is the service's own word: a changed service could report any digest.
 */
export async function coreDigest(): Promise<string> {
    const root = new URL("../", import.meta.url)
    const files = ["crypto.ts"]
    for (const dir of ["gateway", "worker"]) {
        for (const name of await readdir(new URL(`${dir}/`, root))) if (name.endsWith(".ts")) files.push(`${dir}/${name}`)
    }
    files.sort()
    const lines: string[] = []
    for (const path of files) lines.push(`${path}\0${sha256(await readFile(new URL(path, root)))}\n`)
    return sha256(lines.join(""))
}
