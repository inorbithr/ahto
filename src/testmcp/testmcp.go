// Package testmcp is the one way tests open an MCP client session over streamable HTTP.
package testmcp

import (
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Session opens an MCP session on an endpoint (query included, such as ".../mcp?tools=full")
// and closes it when the test ends. A nil hc is the default HTTP client.
func Session(t testing.TB, endpoint string, hc *http.Client) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: endpoint, DisableStandaloneSSE: true, HTTPClient: hc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}
