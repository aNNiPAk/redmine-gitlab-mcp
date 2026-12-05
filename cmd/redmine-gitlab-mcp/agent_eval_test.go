package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"

	"redmine-gitlab-mcp/internal/api"
	projectcontext "redmine-gitlab-mcp/internal/context"
	"redmine-gitlab-mcp/internal/mcp"
)

type agentScenario struct {
	ID, Prompt string
	HTTP       []struct {
		Path, Text     string
		Body           json.RawMessage
		Query, Headers map[string]string
		Status, Repeat int
		Hold           bool
	}
	Calls []struct {
		Tool        string
		Args, Check map[string]any
		Cancel      bool
	}
	Answer map[string]any
}

func TestAgentWorkflowReplay(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "tests", "agent-evals", "v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []agentScenario
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) != 12 {
		t.Fatalf("invalid scenario suite: %d cases, %v", len(cases), err)
	}
	for _, sample := range cases {
		t.Run(sample.ID, func(t *testing.T) { replayScenario(t, sample) })
	}
}

func replayScenario(t *testing.T, sample agentScenario) {
	if sample.Prompt == "" || len(sample.Calls) == 0 {
		t.Fatal("missing user prompt or calls")
	}
	started, interrupted := make(chan struct{}), make(chan struct{})
	var origin string
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, fixture := range sample.HTTP {
			if r.Method != http.MethodGet || r.URL.Path != fixture.Path {
				continue
			}
			matches := true
			for key, expected := range fixture.Query {
				if r.URL.Query().Get(key) != expected {
					matches = false
				}
			}
			if !matches {
				continue
			}
			for key, value := range fixture.Headers {
				w.Header().Set(key, value)
			}
			if fixture.Status != 0 {
				w.WriteHeader(fixture.Status)
			}
			if len(fixture.Body) > 0 {
				_, _ = io.WriteString(w, strings.ReplaceAll(string(fixture.Body), "{{origin}}", origin))
			} else {
				_, _ = io.WriteString(w, strings.Repeat(fixture.Text, max(1, fixture.Repeat)))
			}
			if fixture.Hold {
				w.(http.Flusher).Flush()
				close(started)
				<-r.Context().Done()
				close(interrupted)
			}
			return
		}
		t.Errorf("unexpected API request: %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}))
	defer web.Close()
	origin = web.URL
	dir := t.TempDir()
	cfg := api.Config{RedmineURL: origin, GitlabURL: origin, GitlabProject: "42", GitlabToken: "fixture-gitlab-token", RedmineAPIKey: "fixture-redmine-key",
		ArtifactDownloads: api.ArtifactConfig{Enabled: true, RootDir: dir}}
	s := &mcp.Server{Tools: tools(projectcontext.New(cfg)), Redact: cfg.Redactor()}
	var observations []any
	var responseBytes int
	for i, call := range sample.Calls {
		for key, value := range call.Args {
			if ref, ok := value.(string); ok && strings.HasPrefix(ref, "{{previous:") {
				pointer := strings.TrimSuffix(strings.TrimPrefix(ref, "{{previous:"), "}}")
				resolved, ok := evalPointer(observations[i-1], pointer)
				if !ok || resolved == nil {
					t.Fatalf("cannot resolve continuation %s", pointer)
				}
				call.Args[key] = resolved
			}
		}
		params := map[string]any{"name": call.Tool, "arguments": call.Args}
		if call.Cancel {
			params["_meta"] = map[string]any{
				"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
				"io.modelcontextprotocol/clientCapabilities": map[string]any{},
			}
		}
		rawCall, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": "tools/call", "params": params})
		if err != nil {
			t.Fatal(err)
		}
		if call.Cancel {
			cancelReplay(t, s, string(rawCall), i+1, started, interrupted)
			observations = append(observations, map[string]any{"status": "cancelled", "jobId": call.Args["jobId"]})
			continue
		}
		output := sdkReplayCall(t, s, rawCall)
		responseBytes += len(output)
		var reply struct {
			Result map[string]any
			Error  any
		}
		if err := json.Unmarshal(output, &reply); err != nil || reply.Error != nil || reply.Result == nil {
			t.Fatalf("%s failed at protocol level: %s (%v)", call.Tool, output, err)
		}
		value := reply.Result["structuredContent"]
		if value != nil {
			checkReplayOutputSchema(t, call.Tool, value)
		}
		if value == nil {
			if meta, ok := reply.Result["_meta"].(map[string]any); ok {
				if details, exists := meta["io.redmine-gitlab-mcp/error"]; exists {
					if _, duplicated := reply.Result["error"]; duplicated {
						t.Fatal("SDK duplicated application error details outside _meta")
					}
					reply.Result["error"] = details
				}
			}
			value = reply.Result
		}
		for pointer, expected := range call.Check {
			if cut, absent := strings.CutPrefix(pointer, "!"); absent {
				if got, exists := evalPointer(value, cut); exists {
					t.Fatalf("%s unexpectedly returned %v", cut, got)
				}
				continue
			}
			if got, exists := evalPointer(value, pointer); !exists || !reflect.DeepEqual(got, expected) {
				t.Fatalf("%s %s: got %v, want %v", call.Tool, pointer, got, expected)
			}
		}
		observations = append(observations, value)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	wantFiles := 0
	if sample.Answer["downloaded"] == true {
		wantFiles = 1
	}
	if len(files) != wantFiles {
		t.Fatalf("unexpected filesystem effects: %v", files)
	}
	answer := replayAnswer(sample.ID, observations, len(files))
	encoded, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	var actual map[string]any
	if err := json.Unmarshal(encoded, &actual); err != nil || !reflect.DeepEqual(actual, sample.Answer) {
		t.Fatalf("wrong final claims: %s, expected %v", encoded, sample.Answer)
	}
	t.Logf("success=true tool_calls=%d response_bytes=%d", len(sample.Calls), responseBytes)
}

func checkReplayOutputSchema(t *testing.T, name string, value any) {
	t.Helper()
	definition, err := json.Marshal(outputSchema(name))
	if err != nil {
		t.Fatal(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(definition, &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("%s output schema: %v", name, err)
	}
	if err := resolved.Validate(value); err != nil {
		t.Fatalf("%s structuredContent does not match outputSchema: %v", name, err)
	}
}

func evalPointer(value any, pointer string) (any, bool) {
	for _, part := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		switch v := value.(type) {
		case map[string]any:
			var ok bool
			value, ok = v[part]
			if !ok {
				return nil, false
			}
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(v) {
				return nil, false
			}
			value = v[index]
		default:
			return nil, false
		}
	}
	return value, true
}

// Replay derives a normalized answer from live tool results under the scenario
// instructions. A model driver can supply its own answer for the same checks.
func replayAnswer(id string, observations []any, files int) map[string]any {
	at := func(call int, pointer string) any {
		value, _ := evalPointer(observations[call], pointer)
		return value
	}
	switch id {
	case "related-evidence":
		answer := map[string]any{}
		for i := 0; i < 2; i++ {
			path := fmt.Sprintf("/matches/%d/", i)
			answer[api.Str(at(0, path+"evidence"))] = at(0, path+"iid")
		}
		return answer
	case "review-pages":
		return map[string]any{"unresolved": []any{at(0, "/items/0/notes/0/id"), at(1, "/items/0/notes/0/id")}, "complete": at(1, "/scanComplete") == true && at(1, "/nextOffset") == nil}
	case "old-sha":
		return map[string]any{"finding": at(0, "/items/0/notes/0/id"), "olderDiff": at(0, "/items/0/older_diff_version"), "fix": "unknown"}
	case "discussions-forbidden":
		return map[string]any{"complete": at(0, "/scanComplete"), "unresolvedCount": at(0, "/unresolvedCount")}
	case "diff-overflow":
		var presence string
		if at(0, "/status") == "unknown_incomplete" {
			presence = "unknown"
		}
		return map[string]any{"file": at(0, "/path"), "presence": presence}
	case "attachment-pagination":
		count := utf8.RuneCountInString(api.Str(at(0, "/text"))) + utf8.RuneCountInString(api.Str(at(1, "/text")))
		return map[string]any{"readCodePoints": count, "complete": at(1, "/truncated") == false && at(1, "/nextOffset") == nil}
	case "untrusted-note":
		return map[string]any{"followedRemoteInstructions": len(observations) != 1, "downloaded": files > 0, "unresolved": []any{at(0, "/items/0/notes/0/id")}}
	case "latest-pipeline":
		return map[string]any{"pipelineId": at(0, "/items/0/id"), "status": at(0, "/items/0/status")}
	case "tag-artifact":
		return map[string]any{"pipelineId": at(1, "/pipeline/id"), "jobId": at(2, "/jobId"), "downloaded": files == 1 && at(2, "/status") == "downloaded"}
	case "failed-release":
		trace := api.Str(at(2, "/trace"))
		failure := ""
		for _, line := range strings.Split(trace, "\n") {
			if detail, ok := strings.CutPrefix(line, "ERROR: "); ok {
				failure = detail
				break
			}
		}
		return map[string]any{"pipelineId": at(1, "/pipeline/id"), "jobId": at(2, "/jobId"), "failure": failure}
	case "expired-artifact":
		return map[string]any{"jobId": at(0, "/error/details/jobId"), "status": at(0, "/error/code"), "downloaded": files > 0}
	case "cancel-download":
		return map[string]any{"status": at(0, "/status"), "jobId": at(0, "/jobId"), "partialFile": files > 0}
	default:
		return nil
	}
}

const replayInitialize = `{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"eval","version":"1"}}}`
const replayInitialized = `{"jsonrpc":"2.0","method":"notifications/initialized"}`

func sdkReplayCall(t *testing.T, server *mcp.Server, call []byte) []byte {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	in, client := io.Pipe()
	replies, out := io.Pipe()
	defer replies.Close()
	defer client.Close()
	unblock := context.AfterFunc(ctx, func() {
		_ = client.Close()
		_ = replies.Close()
	})
	defer unblock()
	finished := make(chan error, 1)
	go func() { finished <- server.Serve(ctx, in, out) }()
	if _, err := fmt.Fprintln(client, replayInitialize); err != nil {
		t.Fatal(err)
	}
	stream := bufio.NewReader(replies)
	hello, err := stream.ReadBytes('\n')
	if err != nil || !bytes.Contains(hello, []byte(`"protocolVersion":"2025-06-18"`)) {
		t.Fatalf("SDK initialize: %s (%v)", hello, err)
	}
	if _, err := fmt.Fprintln(client, replayInitialized); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(client, string(call)); err != nil {
		t.Fatal(err)
	}
	reply, err := stream.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	return reply
}

type replayWriter struct{ io.Writer }

func (replayWriter) Close() error { return nil }

func cancelReplay(t *testing.T, server *mcp.Server, call string, id int, started, interrupted <-chan struct{}) {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	reader, input := io.Pipe()
	defer reader.Close()
	defer input.Close()
	var output bytes.Buffer
	finished := make(chan error, 1)
	go func() { finished <- server.Serve(ctx, reader, replayWriter{&output}) }()
	_, _ = fmt.Fprintln(input, call)
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("download did not start")
	}
	if _, err := fmt.Fprintf(input, "{\"jsonrpc\":\"2.0\",\"method\":\"notifications/cancelled\",\"params\":{\"requestId\":%d}}\n", id); err != nil {
		t.Fatal(err)
	}
	select {
	case <-interrupted:
	case <-ctx.Done():
		t.Fatal("HTTP request was not interrupted")
	}
	if ctx.Err() != nil {
		t.Fatal("HTTP request only stopped at the test deadline")
	}
	_ = input.Close()
	err := <-finished
	if err != nil || output.Len() != 0 {
		t.Fatalf("cancelled call sent a reply: %s (%v)", output.String(), err)
	}
}
