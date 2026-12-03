import type postgres from "postgres"

/** A postgres.js connection. The caller makes it; nothing here opens one or knows a database's address. */
export type Sql = postgres.Sql

/** A piece of SQL to put inside a larger statement. */
export type SqlFragment = postgres.PendingQuery<postgres.Row[]>
