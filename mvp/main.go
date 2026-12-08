// Command connectchats is a minimal ConnectChats you deploy yourself: a Telegram bot stores the messages of the
// chats it is in, sealed with go/seal, and an MCP endpoint lets an AI app list, read and search them.
//
// Configuration, all from the environment:
//
//	DATABASE_URL        Postgres connection string (required)
//	ENCRYPTION_SECRET   wraps the data key; at least 16 characters; never change it (required)
//	ACCESS_TOKEN        what an AI app presents to the MCP endpoint; at least 16 characters (required)
//	TELEGRAM_BOT_TOKEN  from @BotFather; without it the instance runs with no connector
//	PUBLIC_URL          the instance's https URL; set, Telegram delivers by webhook, otherwise the bot polls
//	                    (RENDER_EXTERNAL_URL and APP_URL are read when it is not set)
//	PORT                8080 when not set
//	SEARCH_SCAN         how many of the newest messages search_messages opens, 5000 when not set
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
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
		if v := os.Getenv(n); v != "" {
			return v
		}
	}
	return ""
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbURL, secret, token := env("DATABASE_URL"), env("ENCRYPTION_SECRET"), env("ACCESS_TOKEN")
	switch {
	case dbURL == "":
		return errors.New("DATABASE_URL is not set")
	case len(secret) < 16:
		return errors.New("ENCRYPTION_SECRET must be set, at least 16 characters")
	case len(token) < 16:
		return errors.New("ACCESS_TOKEN must be set, at least 16 characters")
	}
	publicURL := env("PUBLIC_URL", "RENDER_EXTERNAL_URL", "APP_URL")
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
	store, err := OpenStore(ctx, db, secret)
	if err != nil {
		return err
	}

	var tg *Telegram
	if botToken := env("TELEGRAM_BOT_TOKEN"); botToken != "" {
		tg = NewTelegram(botToken, token, store, publicURL, secret)
		go tg.Run(ctx)
	} else {
		slog.Warn("TELEGRAM_BOT_TOKEN is not set: no messages will arrive")
	}
	mux := routes(store, tg, token, publicURL, scan)

	srv := &http.Server{Addr: ":" + port, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	slog.Info("listening", "port", port, "public_url", publicURL)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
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

// routes gives every endpoint of the instance. tg is nil when no bot token is set.
func routes(store *Store, tg *Telegram, token, publicURL string, scan int) *http.ServeMux {
	mux := http.NewServeMux()
	if tg != nil {
		mux.HandleFunc("POST /telegram/webhook", tg.Webhook)
	}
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
	mux.HandleFunc("GET /{$}", statusHandler(store, tg, publicURL))
	return mux
}
