package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/mariandotg/riserva/internal/mcp"
	"github.com/mariandotg/riserva/internal/provider"
	"github.com/mariandotg/riserva/internal/quota"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, defaultProviders))
}

func defaultProviders() []quota.Provider {
	return []quota.Provider{provider.NewClaude(), provider.NewCodex(), provider.NewCursor()}
}

func run(args []string, stdout, stderr io.Writer, load func() []quota.Provider) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: riserva status [--json] | riserva mcp")
		return 2
	}
	switch args[0] {
	case "status":
		asJSON := false
		for _, arg := range args[1:] {
			if arg == "--json" {
				asJSON = true
				continue
			}
			fmt.Fprintln(stderr, "usage: riserva status [--json]")
			return 2
		}
		snap := quota.Collect(context.Background(), quota.FetchTimeout, load())
		if asJSON {
			raw, err := snap.JSON()
			if err != nil {
				fmt.Fprintln(stderr, "json")
				return 1
			}
			_, _ = stdout.Write(raw)
			return 0
		}
		_, _ = io.WriteString(stdout, snap.Text())
		return 0
	case "mcp":
		if len(args) != 1 {
			fmt.Fprintln(stderr, "usage: riserva mcp")
			return 2
		}
		if err := mcp.Serve(context.Background(), load()); err != nil {
			fmt.Fprintln(stderr, "mcp: server stopped")
			return 1
		}
		return 0
	default:
		fmt.Fprintln(stderr, "usage: riserva status [--json] | riserva mcp")
		return 2
	}
}
