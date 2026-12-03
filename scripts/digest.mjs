#!/usr/bin/env node
// Prints the digest of this checkout's code: one SHA-256 over the files a service runs (crypto.ts and every
// .ts file directly in gateway/ and worker/). The services report the same digest of the copy they run, so it
// can be compared with a checkout of any commit. Usage: node scripts/digest.mjs
import { createHash } from "node:crypto"
import { readdir, readFile } from "node:fs/promises"
import { fileURLToPath } from "node:url"

const sha256 = (data) => createHash("sha256").update(data).digest("hex")

/** `root` is the directory that holds crypto.ts. */
export async function digest(root) {
    const files = ["crypto.ts"]
    for (const dir of ["gateway", "worker"]) {
        for (const name of await readdir(new URL(`${dir}/`, root))) if (name.endsWith(".ts")) files.push(`${dir}/${name}`)
    }
    files.sort()
    const lines = []
    for (const path of files) lines.push(`${path}\0${sha256(await readFile(new URL(path, root)))}\n`)
    return sha256(lines.join(""))
}

if (process.argv[1] === fileURLToPath(import.meta.url)) console.log(await digest(new URL("../", import.meta.url)))
