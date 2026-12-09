// Package bridgekit runs one mautrix bridge's network connector for ConnectChats self-hosted. Each chat app is
// a small program (selfhost/bridges/<network>) that calls Run with its connector; the main process starts
// them, and drives sign-in through the HTTP API in api.go.
//
// The connectors are mautrix's, unchanged, and AGPL-3.0: so is every program that links one, and this package.
package bridgekit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"syscall"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	"gopkg.in/yaml.v3"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"
)

// ownerMXID is the instance's owner as the bridge sees them: the one user every login belongs to.
const ownerMXID = id.UserID("@owner:" + serverName)

type Options struct {
	// Network is the chat app's short name, as chats are named: discord, signal, instagram…
	Network   string
	Connector bridgev2.NetworkConnector
	// Configure adjusts the connector's configuration after its defaults are loaded, when it needs to.
	Configure func(config any)
}

// Run starts the bridge and serves its API until the process is told to stop.
func Run(opts Options) {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)).With("bridge", opts.Network))
	if err := run(opts); err != nil {
		slog.Error("bridge stopped", "err", err)
		os.Exit(1)
	}
}

var schemaName = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

func run(opts Options) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dbURL, token, listen := os.Getenv("DATABASE_URL"), os.Getenv("BRIDGE_TOKEN"), os.Getenv("BRIDGE_LISTEN")
	if dbURL == "" || len(token) < 16 || listen == "" {
		return errors.New("DATABASE_URL, BRIDGE_TOKEN and BRIDGE_LISTEN are set by the main process")
	}
	if !schemaName.MatchString(opts.Network) {
		return fmt.Errorf("bad network name %q", opts.Network)
	}

	br, sk, err := startBridge(ctx, opts, dbURL)
	if err != nil {
		return err
	}
	defer br.StopWithTimeout(10 * time.Second)

	api := &api{br: br, sink: sk, token: token, logins: map[string]*loginSession{}}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: api.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	slog.Info("bridge ready", "listen", ln.Addr().String())
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func withSearchPath(dbURL, schema string) (string, error) {
	u, err := url.Parse(dbURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func bridgeConfig() *bridgeconfig.BridgeConfig {
	return &bridgeconfig.BridgeConfig{
		CommandPrefix:         "!cc",
		PrivateChatPortalMeta: true,
		Permissions: bridgeconfig.PermissionConfig{
			serverName: {SendEvents: true, Commands: true, Login: true, Admin: true},
		},
		Backfill: bridgeconfig.BackfillConfig{
			Enabled:            true,
			MaxInitialMessages: 50,
			MaxCatchupMessages: 500,
			Threads:            bridgeconfig.BackfillThreadsConfig{MaxInitialMessages: 50},
		},
	}
}

// startBridge opens the databases, loads the connector's configuration and starts the bridge.
func startBridge(ctx context.Context, opts Options, dbURL string) (*bridgev2.Bridge, *sink, error) {
	st, err := openStore(ctx, dbURL)
	if err != nil {
		return nil, nil, err
	}
	// The bridge keeps its own tables in a schema of its own: the connectors' table names (whatsmeow's, for one)
	// may be the same as the main process's or another bridge's.
	schema := "bridge_" + opts.Network
	if _, err := st.db.Exec(ctx, `create schema if not exists `+schema); err != nil {
		return nil, nil, err
	}
	bridgeURL, err := withSearchPath(dbURL, schema)
	if err != nil {
		return nil, nil, err
	}
	rawDB, err := openSchemaDB(bridgeURL)
	if err != nil {
		return nil, nil, err
	}
	db, err := dbutil.NewWithDB(rawDB, "postgres")
	if err != nil {
		return nil, nil, err
	}

	example, data, _ := opts.Connector.GetConfig()
	if data != nil && example != "" {
		if err := yaml.Unmarshal([]byte(example), data); err != nil {
			return nil, nil, fmt.Errorf("connector config: %w", err)
		}
	}
	if opts.Configure != nil {
		opts.Configure(data)
	}

	log := zerolog.New(zerolog.ConsoleWriter{Out: os.Stderr, NoColor: true, TimeFormat: time.RFC3339}).With().Timestamp().Str("bridge", opts.Network).Logger().Level(zerolog.InfoLevel)
	sk := newSink(opts.Network, st)
	br := bridgev2.NewBridge(networkid.BridgeID(opts.Network), db, log, bridgeConfig(), sk, opts.Connector, commands.NewProcessor)
	if err := br.Start(ctx); err != nil {
		return nil, nil, err
	}
	return br, sk, nil
}
