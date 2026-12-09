// Command bridge-line is the LINE bridge of ConnectChats self-hosted: the upstream connector, unchanged, run by
// bridgekit, which seals what it receives into the instance's database. AGPL-3.0, as the connector is.
package main

import (
	"github.com/beeper/line/pkg/connector"

	"github.com/ConnectChats/ConnectChats/selfhost/bridgekit"
)

func main() {
	bridgekit.Run(bridgekit.Options{Network: "line", Connector: &connector.LineConnector{}})
}
