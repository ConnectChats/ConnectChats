module github.com/ConnectChats/ConnectChats/selfhost/bridges/discord

go 1.26.0

replace (
	github.com/ConnectChats/ConnectChats/go => ../../../go
	github.com/ConnectChats/ConnectChats/selfhost/bridgekit => ../../bridgekit
)

require (
	github.com/ConnectChats/ConnectChats/selfhost/bridgekit v0.0.0
	go.mau.fi/mautrix-discord v0.7.6-0.20261201153149-6f7c75271e9e
)

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/ConnectChats/ConnectChats/go v0.0.0 // indirect
	github.com/andybalholm/brotli v1.2.4 // indirect
	github.com/bwmarrin/discordgo v0.27.0 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/coreos/go-systemd/v22 v22.7.0 // indirect
	github.com/google/go-querystring v1.2.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/icholy/digest v1.2.0 // indirect
	github.com/imroc/req/v3 v3.57.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.13.0 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	github.com/klauspost/compress v1.20.0 // indirect
	github.com/mattn/go-colorable v0.1.14 // indirect
	github.com/mattn/go-isatty v0.0.21 // indirect
	github.com/petermattis/goid v0.0.0-20261109124353-7cfa343ad0ab // indirect
	github.com/quic-go/qpack v0.6.0 // indirect
	github.com/quic-go/quic-go v0.61.0 // indirect
	github.com/refraction-networking/utls v1.8.2 // indirect
	github.com/rs/xid v1.6.0 // indirect
	github.com/rs/zerolog v1.35.1 // indirect
	github.com/skip2/go-qrcode v0.0.0-20200617195104-da1b6568686e // indirect
	github.com/tidwall/gjson v1.20.0 // indirect
	github.com/tidwall/match v1.2.0 // indirect
	github.com/tidwall/pretty v1.3.0 // indirect
	github.com/tidwall/sjson v1.2.5 // indirect
	github.com/yuin/goldmark v1.8.7 // indirect
	go.mau.fi/util v0.11.2-0.20261123232031-42f343a1bef8 // indirect
	go.mau.fi/zeroconfig v0.2.0 // indirect
	golang.org/x/crypto v0.59.0 // indirect
	golang.org/x/exp v0.0.0-20261113113407-e3970619a1a4 // indirect
	golang.org/x/net v0.62.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	gopkg.in/natefinch/lumberjack.v2 v2.2.1 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
	maunium.net/go/mautrix v0.33.1-0.20261124181705-cd9fbdda8ed9 // indirect
)

// As upstream (go.mau.fi/mautrix-discord@v0.7.6-0.20261201153149-6f7c75271e9e) replaces them.
replace github.com/bwmarrin/discordgo => github.com/beeper/discordgo v0.0.0-20261126143814-70c4d319d690

replace github.com/imroc/req/v3 => github.com/beeper/req/v3 v3.0.0-20260925135712-b49593750e56
