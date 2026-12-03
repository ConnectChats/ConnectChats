import { type Epochs, newEpoch } from "../crypto.ts"
import type { Sql } from "./db.ts"

/**
 * What a caller is told when the account has no data key. The Worker goes by the reason beside it ("key_missing"),
 * never by these words; they are for whoever reads them raw.
 */
export const NO_KEY_MESSAGE = "Your account is not fully set up yet. Sign out and sign in again, then retry."

/** The user has no data key yet: nothing can be stored for them until their sign-in hands it over. */
export class NoKeyError extends Error {
    code = "no_key"
    constructor() {
        super(NO_KEY_MESSAGE)
        this.name = "NoKeyError"
    }
}

interface Epoch {
    id: number
    key: CryptoKey
    startedAt: number
}

/**
 * The epoch each user's new text is sealed with. The AES key stays in memory only, so a new epoch
 * starts on every gateway start and after maxAgeMs.
 */
export class EpochStore {
    private sql: Sql
    private maxAgeMs: number
    private epochs = new Map<string, Epoch>()
    private creating = new Map<string, Promise<Epoch>>()
    // Bumped by forget, so an epoch made from the old key while the key changed is not kept.
    private generation = new Map<string, number>()

    constructor(sql: Sql, maxAgeMs: number) {
        this.sql = sql
        this.maxAgeMs = maxAgeMs
    }

    async current(userId: string): Promise<{ id: number; key: CryptoKey }> {
        const epoch = this.epochs.get(userId)
        if (epoch && Date.now() - epoch.startedAt < this.maxAgeMs) return epoch
        let pending = this.creating.get(userId)
        if (!pending) {
            const made: Promise<Epoch> = this.create(userId).finally(() => {
                if (this.creating.get(userId) === made) this.creating.delete(userId)
            })
            pending = made
            this.creating.set(userId, made)
        }
        return pending
    }

    /** Drops the user's epoch, after their key changed. */
    forget(userId: string): void {
        this.epochs.delete(userId)
        this.creating.delete(userId)
        this.generation.set(userId, (this.generation.get(userId) ?? 0) + 1)
    }

    private async create(userId: string): Promise<Epoch> {
        const generation = this.generation.get(userId) ?? 0
        const [user] = await this.sql`select data_public_key from users where user_id = ${userId}`
        if (!user?.data_public_key) throw new NoKeyError()
        const publicKey = user.data_public_key as string
        const { ephPublic, key } = await newEpoch(publicKey)
        // Only while the key is still the one the epoch was made for.
        const [row] = await this.sql`
            insert into key_epochs (user_id, eph_public)
            select user_id, ${ephPublic} from users where user_id = ${userId} and data_public_key = ${publicKey}
            returning id`
        if (!row) throw new NoKeyError()
        const epoch = { id: Number(row.id), key, startedAt: Date.now() }
        if ((this.generation.get(userId) ?? 0) === generation) this.epochs.set(userId, epoch)
        return epoch
    }
}

/** The ephemeral public keys of the given epochs of one user, for a response that contains sealed text. */
export async function epochsFor(sql: Sql, userId: string, ids: Iterable<number | string>): Promise<Epochs> {
    const unique = [...new Set([...ids].map(String))]
    if (unique.length === 0) return {}
    const rows = await sql`select id, eph_public from key_epochs where user_id = ${userId} and id = any(${unique}::bigint[])`
    return Object.fromEntries(rows.map((r) => [String(r.id), r.eph_public as string]))
}
