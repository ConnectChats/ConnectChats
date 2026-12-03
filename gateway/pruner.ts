import type { Sql, SqlFragment } from "./db.ts"
import type { PruneSpec } from "./prune-tables.ts"

/** What the pruner needs from the service it runs in. */
export interface PrunerDeps {
    /** The gateway's own database: the queue of events to blank (prune_queue), and the users and their imports. */
    sql: Sql
    config: {
        /** How often the pruner runs. */
        pruneIntervalMs: number
        /** How long a user's history import must have been quiet before the bridge's copy of it is deleted. */
        historyRetentionMs: number
        /** How long a bridge's retry buffer keeps a row. */
        bufferRetentionMs: number
    }
    /** Deletes one media file (an mxc:// address) from Synapse and from where the gateway kept it. */
    removeMedia: (mxc: string) => Promise<void>
    /** A subquery giving the time a user's import on a network last moved, or null. */
    importActivity: (sql: Sql, userId: string, network: string) => SqlFragment
    /** Which of a network's bridge tables keep message text (prune-tables.ts). */
    pruneSpec: (network: string) => PruneSpec
    log: (msg: string, fields?: Record<string, unknown>) => void
    /** A failure's code, never its message: a database's message can quote row data. */
    errorCode: (err: unknown) => string
}

export interface JanitorDbs {
    // Synapse's database as cc_janitor (select and update on event_json).
    synapse: Sql
    // Each bridge's database as cc_janitor, for bridges that have one.
    bridges: { network: string; sql: Sql }[]
}

const BATCH = 500
// A message sent through ConnectChats is blanked after this long even if the bridge never reported on it.
const HOLD_LIMIT = "24 hours"
// Updated and deleted rows stay on disk as dead tuples until vacuum. Autovacuum gets to a large table late,
// so the pruner vacuums the tables it changed, at most this often (VACUUM never blocks reads or writes).
const VACUUM_EVERY_MS = 600_000
// jsonb cannot hold a NUL character, so one event with \u0000 in its JSON failed the whole batch on every run and
// stopped the queue. The escape is removed before the cast, unless its backslash is itself escaped (\\u0000 is text).
const NUL_ESCAPE = String.raw`(?<!\\)((\\\\)*)\\u0000`
// The gateway's /health fails after this many failed runs in a row (one minute at the 10 s interval), so
// a pruner that cannot reach Synapse or a bridge, or lacks its grants, is never silent for long.
export const PRUNER_FAILED_RUNS = 6

/**
 * Removes the plain-text copies of messages that Synapse and the bridges keep, once the gateway has
 * stored them sealed: blanks the event content in Synapse's event_json (as Synapse itself does when it
 * censors a redacted event), deletes the message's media, and deletes the bridge's leftover history rows.
 */
export class Pruner {
    private deps: PrunerDeps
    private dbs: JanitorDbs
    private timer: NodeJS.Timeout | undefined
    private running = false
    private dirty = new Map<Sql, Set<string>>()
    private lastVacuum = 0
    private stepFailed = false
    // Vacuum runs at most every VACUUM_EVERY_MS, so its failure counts against every run until it succeeds.
    private vacuumFailing = false
    private failedRuns = 0
    private succeeded = false

    constructor(deps: PrunerDeps, dbs: JanitorDbs) {
        this.deps = deps
        this.dbs = dbs
    }

    async runOnce(): Promise<{ events: number; media: number; history: number }> {
        this.stepFailed = false
        const { log } = this.deps
        try {
            const { events, media } = await this.pruneEvents()
            let history = 0
            for (const bridge of this.dbs.bridges) history += await this.pruneBridge(bridge.network, bridge.sql)
            await this.vacuum()
            if (events || media || history) log("pruned", { events, media, history })
            this.record(!this.stepFailed && !this.vacuumFailing)
            return { events, media, history }
        } catch (err) {
            this.record(false)
            throw err
        }
    }

    /** "ok" after a successful last run; "not run yet" or "failing" otherwise. `outage` once PRUNER_FAILED_RUNS failed in a row. */
    health(): { state: "ok" | "not run yet" | "failing"; outage: boolean } {
        const state = this.failedRuns ? "failing" : this.succeeded ? "ok" : "not run yet"
        return { state, outage: this.failedRuns >= PRUNER_FAILED_RUNS }
    }

    private record(ok: boolean) {
        if (ok) {
            this.failedRuns = 0
            this.succeeded = true
        } else {
            this.failedRuns++
        }
    }

    start(): void {
        if (this.running) return
        this.running = true
        const { log, errorCode } = this.deps
        const tick = async () => {
            try {
                await this.runOnce()
            } catch (err) {
                log("prune_failed", { error: errorCode(err) })
            }
            if (this.running) this.timer = setTimeout(tick, this.deps.config.pruneIntervalMs)
        }
        this.timer = setTimeout(tick, this.deps.config.pruneIntervalMs)
    }

    stop(): void {
        this.running = false
        clearTimeout(this.timer)
    }

    private async pruneEvents(): Promise<{ events: number; media: number }> {
        const { sql, removeMedia, log, errorCode } = this.deps
        const rows = await sql`
            select event_id, media_mxcs from prune_queue
            where not held or created_at < now() - ${HOLD_LIMIT}::interval
            order by created_at limit ${BATCH}`
        if (!rows.length) return { events: 0, media: 0 }
        const ids = rows.map((r) => r.event_id as string)
        try {
            await this.dbs.synapse`
                update event_json
                set json = jsonb_set(regexp_replace(json, ${NUL_ESCAPE}, ${String.raw`\1`}, 'g')::jsonb, '{content}', '{}'::jsonb)::text
                where event_id = any(${ids}::text[])`
        } catch (err) {
            log("prune_failed", { step: "events", eventIds: ids, error: errorCode(err) })
            this.stepFailed = true
            return { events: 0, media: 0 }
        }
        this.markDirty(this.dbs.synapse, "event_json")

        // Media only after the text is gone, so a retry always starts from the blanking.
        const done: string[] = []
        let media = 0
        for (const row of rows) {
            try {
                for (const mxc of row.media_mxcs as string[]) {
                    await removeMedia(mxc)
                    media++
                }
                done.push(row.event_id)
            } catch (err) {
                log("prune_failed", { step: "media", eventId: row.event_id, error: errorCode(err) })
            }
        }
        if (done.length) await sql`delete from prune_queue where event_id = any(${done}::text[])`
        return { events: done.length, media }
    }

    /** Deletes the bridge's history import rows of users whose import is over, and old buffer rows (prune-tables.ts). */
    private async pruneBridge(network: string, bridge: Sql): Promise<number> {
        const { config, log, errorCode } = this.deps
        const spec = this.deps.pruneSpec(network)
        try {
            const nowMs = Date.now()
            // Whether a user's import is over, asked once per user in a run.
            const quietUsers = new Map<string, boolean>()
            let deleted = 0
            for (const h of spec.history) {
                const sameBridge = h.bridgeIdColumn ? bridge`and l.bridge_id = h.${bridge(h.bridgeIdColumn)}` : bridge``
                const logins = await bridge`
                    select distinct l.user_mxid from ${bridge(h.table)} h
                    join user_login l on l.id = h.${bridge(h.loginColumn)} ${sameBridge}`
                const quiet: string[] = []
                for (const { user_mxid } of logins) {
                    if (!quietUsers.has(user_mxid)) quietUsers.set(user_mxid, await this.importQuiet(network, user_mxid))
                    if (quietUsers.get(user_mxid)) quiet.push(user_mxid)
                }
                if (!quiet.length) continue
                // A row inserted moments ago may belong to a chat the bridge has not backfilled yet.
                const insertedBefore = Math.floor((nowMs - config.historyRetentionMs) / 1000)
                const settled = h.insertedColumn ? bridge`and h.${bridge(h.insertedColumn)} < ${insertedBefore}` : bridge``
                const res = await bridge`
                    delete from ${bridge(h.table)} h using user_login l
                    where l.id = h.${bridge(h.loginColumn)} ${sameBridge}
                        and l.user_mxid = any(${quiet}::text[]) ${settled}`
                deleted += res.count
                if (res.count) this.markDirty(bridge, h.table)
            }
            const bufferedBefore = nowMs - config.bufferRetentionMs
            for (const b of spec.buffers) {
                const res = await bridge`delete from ${bridge(b.table)} where ${bridge(b.timeColumn)} < ${bufferedBefore}`
                deleted += res.count
                if (res.count) this.markDirty(bridge, b.table)
            }
            return deleted
        } catch (err) {
            log("prune_failed", { step: "bridge", network, error: errorCode(err) })
            this.stepFailed = true
            return 0
        }
    }

    /** True once the user's import on the network has been quiet for historyRetentionMs, or the user is gone. */
    private async importQuiet(network: string, mxid: string): Promise<boolean> {
        const { sql, config, importActivity } = this.deps
        const [user] = await sql`select user_id from users where matrix_user_id = ${mxid}`
        if (!user) return true
        // The import's own activity, plus linking: the history arrives
        // in the bridge's database before any of it reaches the gateway.
        const [row] = await sql`
            select coalesce(greatest(
                (select ${importActivity(sql, user.user_id, network)}),
                (select linked_at from network_settings where user_id = ${user.user_id} and network = ${network})
            ) < now() - ${config.historyRetentionMs} * interval '1 millisecond', true) as quiet`
        return row.quiet
    }

    private markDirty(db: Sql, table: string) {
        let tables = this.dirty.get(db)
        if (!tables) this.dirty.set(db, (tables = new Set()))
        tables.add(table)
    }

    private async vacuum() {
        const { log, errorCode } = this.deps
        if (!this.dirty.size || Date.now() - this.lastVacuum < VACUUM_EVERY_MS) return
        this.lastVacuum = Date.now()
        let failed = false
        for (const [db, tables] of this.dirty) {
            for (const table of tables) {
                try {
                    // The table's name goes in as an identifier, quoted by the driver, never as text.
                    await db`vacuum ${db(table)}`
                    tables.delete(table)
                } catch (err) {
                    log("vacuum_failed", { table, error: errorCode(err) })
                    failed = true
                }
            }
            if (!tables.size) this.dirty.delete(db)
        }
        // The plain text also sits in the WAL segments written when it arrived. Starting a new segment and
        // checkpointing lets Postgres delete the old ones (Postgres runs with wal_recycle=off, so they are not reused).
        // One cluster serves every database, so Synapse's connection is enough.
        try {
            await this.dbs.synapse`select pg_switch_wal()`
            await this.dbs.synapse`checkpoint`
        } catch (err) {
            log("checkpoint_failed", { error: errorCode(err) })
            failed = true
        }
        this.vacuumFailing = failed
    }
}
