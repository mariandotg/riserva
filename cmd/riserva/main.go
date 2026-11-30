package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/mariandotg/riserva/internal/cache"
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
		fmt.Fprintln(stderr, "usage: riserva status [--json] [--live] | riserva fetch | riserva line | riserva mcp")
		return 2
	}
	switch args[0] {
	case "status":
		asJSON := false
		live := false
		for _, arg := range args[1:] {
			switch arg {
			case "--json":
				asJSON = true
			case "--live":
				live = true
			default:
				fmt.Fprintln(stderr, "usage: riserva status [--json] [--live]")
				return 2
			}
		}
		snap := cache.Load(context.Background(), live, load)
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
	case "fetch":
		if len(args) != 1 {
			fmt.Fprintln(stderr, "usage: riserva fetch")
			return 2
		}
		snap := quota.Collect(context.Background(), quota.FetchTimeout, load())
		if err := cache.Write(snap); err != nil {
			fmt.Fprintf(stderr, "fetch: %v\n", err)
			return 1
		}
		return 0
	case "line":
		if len(args) != 1 {
			fmt.Fprintln(stderr, "usage: riserva line")
			return 2
		}
		_, _ = io.WriteString(stdout, cache.Show(time.Now()))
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
		fmt.Fprintln(stderr, "usage: riserva status [--json] [--live] | riserva fetch | riserva line | riserva mcp")
		return 2
	}
}
