//go:debug x509negativeserial=1

// Command ds-mcp is a multi-engine data-source MCP server.
package main

import (
	_ "embed"
	"os"

	"github.com/stubbedev/ds-mcp/internal/cli"
)

//go:embed package.json
var manifest []byte

func main() {
	os.Exit(cli.Main(manifest))
}
