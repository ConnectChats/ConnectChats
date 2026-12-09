// Command bridge-discord is the Discord bridge of ConnectChats self-hosted: the upstream connector, unchanged, run by
// bridgekit, which seals what it receives into the instance's database. AGPL-3.0, as the connector is.
package main

import (
	"go.mau.fi/mautrix-discord/pkg/connector"

	"github.com/ConnectChats/ConnectChats/selfhost/bridgekit"
)

func main() {
	bridgekit.Run(bridgekit.Options{Network: "discord", Connector: &connector.DiscordConnector{}})
}
