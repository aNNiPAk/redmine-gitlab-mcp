package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	official "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSDKStdioDiscoveryAndFrameErrors(t *testing.T) {
	for _, sample := range []struct {
		name, invalid string
	}{
		{"invalid-json", "{bad"},
		{"oversized", `{"jsonrpc":"2.0","method":"ping","params":{"padding":"` + strings.Repeat("x", maxMessageBytes) + `"}}`},
	} {
		t.Run(sample.name, func(t *testing.T) {
			ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			in, input := io.Pipe()
			replies, out := io.Pipe()
			defer input.Close()
			defer replies.Close()
			unblock := context.AfterFunc(ctx, func() {
				_ = input.Close()
				_ = replies.Close()
			})
			defer unblock()
			done := make(chan error, 1)
			go func() { done <- (&Server{Version: "1.1.1"}).ServeSDK(ctx, in, out) }()
			const request = `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`
			if _, err := fmt.Fprintln(input, request); err != nil {
				t.Fatal(err)
			}
			stream := bufio.NewReader(replies)
			line, err := stream.ReadBytes('\n')
			if err != nil {
				t.Fatal(err)
			}
			var reply struct {
				Result struct {
					ResultType, CacheScope string
					SupportedVersions      []string
				}
			}
			if err := json.Unmarshal(line, &reply); err != nil || reply.Result.ResultType != "complete" ||
				reply.Result.CacheScope != "private" || len(reply.Result.SupportedVersions) != 5 {
				t.Fatalf("modern discovery: %s (%v)", line, err)
			}
			_, _ = fmt.Fprintln(input, sample.invalid)
			_ = input.Close()
			if err := <-done; err == nil || ctx.Err() != nil {
				t.Fatalf("expected SDK to close the stream with a frame error, got %v (context: %v)", err, ctx.Err())
			}
		})
	}
}

func TestSDKToolContracts(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server := &Server{Version: "1.1.1", Redact: strings.NewReplacer("fixture-secret", "[redacted]").Replace,
		Tools: []Tool{{
			Name:         "test",
			Schema:       Schema([]string{"id"}, map[string]any{"id": map[string]any{"type": "integer", "minimum": 1}}),
			OutputSchema: map[string]any{"type": "object"},
			Annotations:  map[string]any{"readOnlyHint": true},
			Handler: func(_ context.Context, args map[string]any) (any, error) {
				if args["id"] == 2 {
					return nil, &ToolError{Code: "forbidden", Message: "Access denied fixture-secret"}
				}
				return map[string]any{"id": args["id"], "text": "fixture-secret"}, nil
			},
		}},
	}
	serverTransport, clientTransport := official.NewInMemoryTransports()
	session, err := server.sdkServer().Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	client := official.NewClient(&official.Implementation{Name: "test", Version: "1"}, nil)
	peer, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	list, err := peer.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 1 || list.Tools[0].OutputSchema == nil ||
		list.Tools[0].Annotations == nil || !list.Tools[0].Annotations.ReadOnlyHint {
		t.Fatalf("unexpected tool list: %+v, %v", list, err)
	}
	result, err := peer.CallTool(ctx, &official.CallToolParams{Name: "test", Arguments: map[string]any{"id": int64(9007199254740993)}})
	if err != nil || result.IsError || result.StructuredContent == nil ||
		!strings.Contains(result.Content[0].(*official.TextContent).Text, "9007199254740993") ||
		!strings.Contains(result.Content[0].(*official.TextContent).Text, "[redacted]") {
		t.Fatalf("unexpected tool result: %+v, %v", result, err)
	}
	result, err = peer.CallTool(ctx, &official.CallToolParams{Name: "test", Arguments: map[string]any{"id": 2}})
	if err != nil || !result.IsError || result.Meta["io.redmine-gitlab-mcp/error"] == nil ||
		strings.Contains(result.Content[0].(*official.TextContent).Text, "fixture-secret") {
		t.Fatalf("unexpected tool error: %+v, %v", result, err)
	}
	_, err = peer.CallTool(ctx, &official.CallToolParams{Name: "test", Arguments: map[string]any{"id": 1, "refesh": true}})
	var rpcErr *jsonrpc.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32602 {
		t.Fatalf("invalid arguments: %v", err)
	}
}
