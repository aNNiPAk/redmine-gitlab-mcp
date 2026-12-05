package mcp

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestConcurrentCallsCancelAndKeepStdioResponsive(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	reader, input := io.Pipe()
	defer reader.Close()
	defer input.Close()
	started, cancelled := make(chan struct{}, 1), make(chan struct{})
	var calls atomic.Int32
	s := Server{MaxConcurrent: 1, Tools: []Tool{{
		Name: "slow", Schema: Schema(nil, nil),
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			calls.Add(1)
			started <- struct{}{}
			<-ctx.Done()
			close(cancelled)
			return nil, ctx.Err()
		},
	}}}
	var out bytes.Buffer
	written := make(chan string, 45)
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, reader, bufferOutput{&out, written}) }()
	_, _ = fmt.Fprintln(input, `{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	_, _ = fmt.Fprintln(input, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	_, _ = fmt.Fprintln(input, `{"jsonrpc":"2.0","id":"slow","method":"tools/call","params":{"name":"slow"}}`)
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("slow handler did not start")
	}
	for i := 1; i <= 40; i++ {
		_, _ = fmt.Fprintf(input, "{\"jsonrpc\":\"2.0\",\"id\":%d,\"method\":\"tools/call\",\"params\":{\"name\":\"slow\"}}\n", i)
	}
	_, _ = fmt.Fprintln(input, `{"jsonrpc":"2.0","id":"ping","method":"ping"}`)
	var busy int
	var ping bool
	for !ping || busy < 40 {
		select {
		case line := <-written:
			if strings.Contains(line, "Server busy") {
				busy++
			}
			if strings.Contains(line, `"id":"ping"`) {
				ping = true
			}
		case <-ctx.Done():
			t.Fatalf("stdio stalled with %d overload responses and ping=%t", busy, ping)
		}
	}
	_, _ = fmt.Fprintln(input, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"\u0073low"}}`)
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("cancellation did not reach handler")
	}
	_ = input.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || strings.Count(out.String(), "Server busy") != 40 ||
		!strings.Contains(out.String(), `"id":"ping"`) {
		t.Fatalf("unexpected calls or replies: %d, %s", calls.Load(), out.String())
	}
}

type bufferOutput struct {
	*bytes.Buffer
	written chan<- string
}

func (bufferOutput) Close() error { return nil }
func (w bufferOutput) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	w.written <- string(p)
	return n, err
}
