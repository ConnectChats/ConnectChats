// digest prints the digest of this checkout's Go code: the value a ConnectChats service built from this
// commit reports at GET /health/core. Usage, in go/: go run ./cmd/digest
package main

import (
	"fmt"

	core "github.com/ConnectChats/ConnectChats/go"
)

func main() { fmt.Println(core.Digest()) }
