package main

// The main process keeps whatsmeow's tables in the public schema, and the bridges keep theirs in schemas of their
// own (the Messenger bridge has whatsmeow tables too). mautrix's database helper asks whether a table or a column
// exists through information_schema without naming a schema, so it would see a bridge's tables and skip making
// its own. The connection below adds "in the current schema" to those questions, and changes nothing else.
// The same as bridgekit/schemadb.go.

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

var infoSchema = regexp.MustCompile(`(?i)(information_schema\.(?:tables|columns)\s+WHERE\s+)`)

func scoped(query string) string {
	return infoSchema.ReplaceAllString(query, "${1}table_schema = current_schema() AND ")
}

// openSchemaDB opens the database at url (whose search_path names the bridge's schema) for database/sql.
func openSchemaDB(url string) (*sql.DB, error) {
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(schemaConnector{stdlib.GetConnector(*cfg)}), nil
}

type schemaConnector struct{ driver.Connector }

func (c schemaConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &schemaConn{conn.(*stdlib.Conn)}, nil
}

type schemaConn struct{ *stdlib.Conn }

func (c *schemaConn) Prepare(query string) (driver.Stmt, error) { return c.Conn.Prepare(scoped(query)) }
func (c *schemaConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	return c.Conn.PrepareContext(ctx, scoped(query))
}
func (c *schemaConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.ExecContext(ctx, scoped(query), args)
}
func (c *schemaConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.Conn.QueryContext(ctx, scoped(query), args)
}
