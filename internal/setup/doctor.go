package setup

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (m manager) doctor(ctx context.Context) error {
	info, err := os.Stat(m.binary)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("local MCP binary is unavailable")
	}
	fmt.Fprintf(m.out, "Binary: %q\nServer config: %q\n", m.binary, m.config)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, m.binary, "--config", m.config)
	cmd.Stderr = io.Discard
	client := mcp.NewClient(&mcp.Implementation{Name: "redmine-gitlab-mcp-setup", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{
		Command: cmd, TerminateDuration: time.Second, MaxLineLength: 4 * 1024 * 1024,
	}, nil)
	if err != nil {
		return fmt.Errorf("local MCP handshake failed; check the server configuration and credential environment")
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		return fmt.Errorf("local MCP tools/list failed")
	}
	for _, tool := range tools.Tools {
		if tool.Name == "get_issue" {
			fmt.Fprintln(m.out, "Local MCP handshake and tools/list succeeded.")
			return nil
		}
	}
	return fmt.Errorf("the local MCP server did not advertise get_issue")
}
