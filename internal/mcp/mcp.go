// Package mcp serves the quota snapshot over stdio.
package mcp

import (
	"context"

	"github.com/mariandotg/riserva/internal/quota"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

const toolName = "get_quota"

// Serve runs one MCP server on stdin and stdout until the client disconnects.
func Serve(ctx context.Context, providers []quota.Provider) error {
	return NewServer(providers).Run(ctx, &sdkmcp.StdioTransport{})
}

// NewServer is the MCP server with the get_quota tool.
func NewServer(providers []quota.Provider) *sdkmcp.Server {
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "riserva", Version: "v1"}, nil)
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        toolName,
		Description: "Percent of each AI subscription plan already used (Claude, Codex, Cursor) and when each usage window resets. Reports only; does not choose a provider.",
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ struct{}) (*sdkmcp.CallToolResult, quota.Snapshot, error) {
		snap := quota.Collect(ctx, quota.FetchTimeout, providers)
		raw, err := snap.JSON()
		if err != nil {
			return nil, quota.Snapshot{}, err
		}
		return &sdkmcp.CallToolResult{
			Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: string(raw)}},
		}, snap, nil
	})
	return server
}
