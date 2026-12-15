// Command connectchats is ConnectChats you host yourself: it links your WhatsApp, Telegram and Slack, stores
// their messages sealed with go/seal, and serves them to your AI app over MCP. A dashboard, signed in with a
// passkey, connects each app.
//
// Configuration, all from the environment:
//
//	DATABASE_URL        Postgres connection string (required)
//	ENCRYPTION_SECRET   wraps the data key and connector credentials; at least 16 characters; to change it, set
//	                    PREVIOUS_ENCRYPTION_SECRET to the one before (required)
//	PREVIOUS_ENCRYPTION_SECRET
//	                    the ENCRYPTION_SECRET before a change: the next start moves what it wrapped to the new one
//	ACCESS_TOKEN        authorizes AI apps at /mcp, and makes the dashboard's first passkey (or a new one when all
//	                    are lost); at least 16 characters (required)
//	TELEGRAM_API_ID     from https://my.telegram.org; with TELEGRAM_API_HASH, enables the Telegram connector
//	TELEGRAM_API_HASH
//	PUBLIC_URL          the instance's URL, for the addresses the dashboard shows (RENDER_EXTERNAL_URL and
//	                    APP_URL are read when it is not set; otherwise the request's host is used)
//	PORT                8080 when not set
//	SEARCH_SCAN         how many of the newest messages search_messages opens, 5000 when not set
//	BRIDGES_DIR         where the bridge-<network> programs are; "bridges" beside this binary when not set
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		slog.Error("connectchats", "err", err)
		os.Exit(1)
	}
}

func env(names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(os.Getenv(n)); v != "" {
			return v
		}
	}
	return ""
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbURL, secret, token := env("DATABASE_URL"), env("ENCRYPTION_SECRET"), env("ACCESS_TOKEN")
	if dbURL == "" {
		return errors.New("DATABASE_URL is not set")
	}
	if err := checkSecrets(secret, token); err != nil {
		return err
	}
	publicURL := strings.TrimRight(env("PUBLIC_URL", "RENDER_EXTERNAL_URL", "APP_URL"), "/")
	port := env("PORT")
	if port == "" {
		port = "8080"
	}
	scan, _ := strconv.Atoi(env("SEARCH_SCAN"))
	if scan <= 0 {
		scan = 5000
	}

	db, err := connect(ctx, dbURL)
	if err != nil {
		return err
	}
	defer db.Close()
	store, err := openStoreRotating(ctx, db, secret, env("PREVIOUS_ENCRYPTION_SECRET"))
	if err != nil {
		return err
	}
	auth, err := NewAuth(token, secret)
	if err != nil {
		return err
	}

	whatsapp, err := NewWhatsApp(ctx, store, dbURL)
	if err != nil {
		return err
	}
	go whatsapp.Start(ctx)
	slack := NewSlack(store)
	go slack.Run(ctx)
	var telegram *Telegram
	if id, _ := strconv.Atoi(env("TELEGRAM_API_ID")); id != 0 && env("TELEGRAM_API_HASH") != "" {
		telegram = NewTelegram(id, env("TELEGRAM_API_HASH"), store)
		go telegram.Run(ctx)
	}

	dir := env("BRIDGES_DIR")
	if dir == "" {
		exe, _ := os.Executable()
		dir = filepath.Join(filepath.Dir(exe), "bridges")
	}
	bridges := FindBridges(dir, dbURL, store)
	bridges.Run(ctx)
	dash := &Dashboard{bridges: bridges, auth: auth, passkeys: NewPasskeys(store, auth, publicURL), store: store, whatsapp: whatsapp, telegram: telegram, slack: slack, publicURL: publicURL}
	srv := &http.Server{Addr: ":" + port, Handler: routes(store, dash, token, scan), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	slog.Info("listening", "port", port, "telegram", telegram != nil, "bridges", len(bridges.All()))
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// placeholders are values that earlier versions of the DigitalOcean deploy template (.do/deploy.template.yaml)
// filled in for the two secrets. They are public, so an instance that runs with one has no secret at all.
var placeholders = []string{"replace-with-a-long-random-secret", "replace-with-a-long-random-token"}

func isPlaceholder(v string) bool { return slices.Contains(placeholders, strings.ToLower(v)) }

// checkSecrets refuses a missing or short ENCRYPTION_SECRET or ACCESS_TOKEN, and a public placeholder.
func checkSecrets(secret, token string) error {
	switch {
	case len(secret) < 16:
		return errors.New("ENCRYPTION_SECRET must be set, at least 16 characters")
	case len(token) < 16:
		return errors.New("ACCESS_TOKEN must be set, at least 16 characters")
	case isPlaceholder(secret):
		return errors.New("ENCRYPTION_SECRET is a public placeholder: set a long random value, such as the output of " +
			"`openssl rand -hex 32`. If this instance already stores messages, also set PREVIOUS_ENCRYPTION_SECRET to " +
			"the placeholder, so they move to the new secret")
	case isPlaceholder(token):
		return errors.New("ACCESS_TOKEN is a public placeholder: set a long random value, such as the output of " +
			"`openssl rand -hex 32`, and give your AI app the new one")
	}
	return nil
}

// connect waits for the database, which on a fresh deploy may come up after the app.
func connect(ctx context.Context, url string) (*pgxpool.Pool, error) {
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	for attempt := 1; ; attempt++ {
		ping, cancel := context.WithTimeout(ctx, 5*time.Second)
		err = db.Ping(ping)
		cancel()
		if err == nil {
			return db, nil
		}
		if attempt == 30 || ctx.Err() != nil {
			db.Close()
			return nil, err
		}
		slog.Info("waiting for the database", "err", err)
		time.Sleep(2 * time.Second)
	}
}

// routes gives every endpoint: the MCP endpoint for AI apps, the dashboard, and a health check.
func routes(store *Store, dash *Dashboard, token string, scan int) http.Handler {
	mux := http.NewServeMux()
	server := newMCPServer(store, scan)
	mcpHandler := requireToken(token, mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	mux.Handle("/mcp", mcpHandler)
	mux.Handle("/mcp/{token}", mcpHandler)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := store.db.Ping(r.Context()); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
	dash.Routes(mux)

	// The dashboard's forms refuse cross-site posts; AI apps calling /mcp are not browsers on this site.
	csrf := http.NewCrossOriginProtection()
	guarded := csrf.Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/") {
			mux.ServeHTTP(w, r)
			return
		}
		guarded.ServeHTTP(w, r)
	})
}
