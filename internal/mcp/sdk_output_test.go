package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

func TestSDKStdioSerializesToolReplyAndFrameError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	in, client := io.Pipe()
	replies, output := io.Pipe()
	defer client.Close()
	defer replies.Close()
	unblock := context.AfterFunc(ctx, func() {
		_ = client.Close()
		_ = replies.Close()
	})
	defer unblock()

	firstHalf := make(chan struct{})
	release := make(chan struct{})
	writer := &splitToolReply{WriteCloser: output, ctx: ctx, firstHalf: firstHalf, release: release}
	server := &Server{Tools: []Tool{{
		Name:   "test",
		Schema: Schema(nil, nil),
		Handler: func(context.Context, map[string]any) (any, error) {
			return map[string]any{"trace": strings.Repeat("x", 4096)}, nil
		},
	}}}
	done := make(chan error, 1)
	go func() { done <- server.ServeSDK(ctx, in, writer) }()
	lines := make(chan []byte, 4)
	go func() {
		defer close(lines)
		stream := bufio.NewReader(replies)
		for {
			line, err := stream.ReadBytes('\n')
			if err != nil {
				return
			}
			select {
			case lines <- line:
			case <-ctx.Done():
				return
			}
		}
	}()
	send := func(message string) {
		t.Helper()
		if _, err := fmt.Fprintln(client, message); err != nil {
			t.Fatal(err)
		}
	}
	type reply struct {
		ID     json.RawMessage
		Result json.RawMessage
		Error  *struct{ Code int }
	}
	read := func() reply {
		t.Helper()
		select {
		case line := <-lines:
			var value reply
			if err := json.Unmarshal(line, &value); err != nil {
				t.Fatalf("stdout line isn't a complete JSON reply (%d bytes): %v", len(line), err)
			}
			return value
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return reply{}
		}
	}

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	if hello := read(); string(hello.ID) != "1" || len(hello.Result) == 0 {
		t.Fatal("SDK initialization failed")
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"test"}}`)
	select {
	case <-firstHalf:
	case <-ctx.Done():
		t.Fatal("tool reply never started writing")
	}
	send("{bad")

	// With the tool reply intentionally paused mid-line, a competing frame
	// error must wait for the SDK's write to finish.
	select {
	case line := <-lines:
		t.Fatalf("stdout emitted a line while the tool reply was still incomplete: %d bytes", len(line))
	case <-time.After(50 * time.Millisecond):
		close(release)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if result := read(); string(result.ID) != "2" || len(result.Result) == 0 || result.Error != nil {
		t.Fatal("missing tool reply")
	}
	if failure := read(); string(failure.ID) != "null" || failure.Error == nil || failure.Error.Code != -32700 {
		t.Fatal("missing parse-error reply")
	}
	_ = client.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type splitToolReply struct {
	io.WriteCloser
	ctx       context.Context
	firstHalf chan struct{}
	release   <-chan struct{}
}

func (w *splitToolReply) Write(p []byte) (int, error) {
	var envelope struct{ ID json.RawMessage }
	if json.Unmarshal(p, &envelope) != nil || string(envelope.ID) != "2" {
		return w.WriteCloser.Write(p)
	}
	first, err := w.WriteCloser.Write(p[:len(p)/2])
	if err != nil {
		return first, err
	}
	close(w.firstHalf)
	select {
	case <-w.release:
		rest, err := w.WriteCloser.Write(p[first:])
		return first + rest, err
	case <-w.ctx.Done():
		return first, w.ctx.Err()
	}
}
