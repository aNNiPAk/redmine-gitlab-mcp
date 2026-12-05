package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestInvalidRequestsAndRecovery(t *testing.T) {
	input := "\n{\n" +
		"{\"jsonrpc\":\"1.0\",\"method\":\"ping\",\"id\":1}\n" +
		"{\"jsonrpc\":\"2.0\",\"method\":\"ping\",\"id\":true}\n" +
		"{\"jsonrpc\":\"2.0\",\"method\":\"ping\",\"id\":2,\"params\":42}\n" +
		"{\"jsonrpc\":\"2.0\",\"method\":\"ping\"}\n" +
		strings.Repeat("x", maxMessageBytes+1) + "\n" +
		"{\"jsonrpc\":\"2.0\",\"method\":\"unknown\",\"id\":3}\n" +
		"{\"jsonrpc\":\"2.0\",\"method\":\"ping\",\"id\":4}"
	var out bytes.Buffer
	if err := (&Server{}).Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&out)
	for _, code := range []int{-32700, -32600, -32600, -32602, -32600, -32601, 0} {
		var reply struct {
			ID    json.RawMessage
			Error struct{ Code int }
		}
		if err := decoder.Decode(&reply); err != nil || reply.Error.Code != code {
			t.Fatalf("want code %d, got %+v (%v)", code, reply, err)
		}
		if (code == -32700 || code == -32600) && string(reply.ID) != "null" {
			t.Fatalf("invalid request must have null response ID: %s", reply.ID)
		}
	}
	if decoder.More() {
		t.Fatal("unexpected response")
	}
}

func FuzzDecodeRequest(f *testing.F) {
	f.Add(`{"jsonrpc":"2.0","method":"ping","id":1}`)
	f.Add("{")
	f.Fuzz(func(t *testing.T, input string) {
		req, problem := decodeRequest([]byte(strings.TrimSpace(input)))
		if problem == nil && (req.JSONRPC != "2.0" || req.Method == "") {
			t.Fatalf("accepted invalid request: %+v", req)
		}
	})
}

func TestInvalidToolArguments(t *testing.T) {
	called := 0
	s := Server{Tools: []Tool{{
		Name: "test",
		Schema: Schema([]string{"id"}, map[string]any{
			"id":     map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
			"offset": map[string]any{"type": "integer", "minimum": 0},
			"mode":   map[string]any{"type": "string", "enum": []string{"summary", "full"}},
		}),
		Handler: func(context.Context, map[string]any) (any, error) {
			called++
			return nil, nil
		},
	}}}
	for _, args := range []string{
		`{}`, `null`, `[]`, `{"id":1,"refesh":true}`, `{"id":1.5}`, `{"id":"1"}`,
		`{"id":0}`, `{"id":101}`, `{"id":1,"offset":-1}`, `{"id":1,"mode":"invalid"}`,
		`{"id":1.00000000000000001}`, `{"id":1e999999999}`,
	} {
		var out bytes.Buffer
		input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"test","arguments":` + args + `}}`
		if err := s.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `"code":-32602`) {
			t.Errorf("arguments %s: %s", args, out.String())
		}
	}
	if called != 0 {
		t.Fatal("invalid arguments reached the handler")
	}
	const input = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"test","arguments":{"id":1.0e1}}}`
	if err := s.Serve(context.Background(), strings.NewReader(input), io.Discard); err != nil || called != 1 {
		t.Fatalf("integral exponent rejected: %v", err)
	}
}

func TestJSONRPCStdio(t *testing.T) {
	s := Server{Version: "1.0.0", Tools: []Tool{{Name: "echo", Description: "echo", Schema: Schema([]string{"value"}, map[string]any{"value": Field("string", "value")}), Handler: func(_ context.Context, args map[string]any) (any, error) {
		return map[string]any{"result": args["value"]}, nil
	}}}}
	requests := strings.Join([]string{`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"test","version":"1"}}}`, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"value":"привет"}}}`, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"missing"}}`}, "\n") + "\n"
	var out bytes.Buffer
	if err := s.Serve(context.Background(), strings.NewReader(requests), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 replies, got %d: %s", len(lines), out.String())
	}
	var r map[string]any
	if e := json.Unmarshal([]byte(lines[0]), &r); e != nil {
		t.Fatal(e)
	}
	result := r["result"].(map[string]any)
	if result["protocolVersion"] != "2025-06-18" {
		t.Fatal("bad negotiation")
	}
	if e := json.Unmarshal([]byte(lines[1]), &r); e != nil {
		t.Fatal(e)
	}
	tools := r["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 1 {
		t.Fatal("missing tools")
	}
	for _, line := range lines[2:] {
		var reply map[string]any
		if err := json.Unmarshal([]byte(line), &reply); err != nil {
			t.Fatal(err)
		}
		switch reply["id"] {
		case float64(3):
			content := reply["result"].(map[string]any)["content"].([]any)
			if !strings.Contains(content[0].(map[string]any)["text"].(string), "привет") {
				t.Fatal("missing echo content")
			}
		case float64(4):
			if reply["error"] == nil {
				t.Fatal("unknown tool didn't error")
			}
		default:
			t.Fatalf("unexpected reply: %v", reply)
		}
	}
}

func TestModernMCP2026(t *testing.T) {
	s := Server{Version: "1.0.0", Tools: []Tool{{Name: "read", Description: "read", Schema: Schema(nil, map[string]any{}),
		OutputSchema: map[string]any{"type": "object"}, Annotations: map[string]any{"readOnlyHint": true},
		Handler: func(_ context.Context, a map[string]any) (any, error) { return map[string]any{"ok": true}, nil }}}}
	meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":{"name":"copilot","version":"1"}}`
	requests := `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{` + meta + `}}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{` + meta + `}}` + "\n" + `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read","arguments":{},` + meta + `}}` + "\n"
	var out bytes.Buffer
	if e := s.Serve(context.Background(), strings.NewReader(requests), &out); e != nil {
		t.Fatal(e)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("wrong response count %s", out.String())
	}
	for _, line := range lines {
		var r map[string]any
		if e := json.Unmarshal([]byte(line), &r); e != nil {
			t.Fatal(e)
		}
		result := r["result"].(map[string]any)
		if result["resultType"] != "complete" {
			t.Fatal("modern resultType missing")
		}
		if result["_meta"] == nil {
			t.Fatal("serverInfo missing")
		}
	}
	var list map[string]any
	_ = json.Unmarshal([]byte(lines[1]), &list)
	res := list["result"].(map[string]any)
	if res["cacheScope"] != "private" || res["ttlMs"] != float64(0) {
		t.Fatal("cache hints required for modern tools/list")
	}
	entry := res["tools"].([]any)[0].(map[string]any)
	if entry["outputSchema"] == nil || entry["annotations"].(map[string]any)["readOnlyHint"] != true {
		t.Fatal("missing tool metadata")
	}
	var call map[string]any
	_ = json.Unmarshal([]byte(lines[2]), &call)
	reply := call["result"].(map[string]any)
	if reply["structuredContent"].(map[string]any)["ok"] != true || reply["content"] == nil {
		t.Fatal("missing compatible output")
	}
}

func TestStructuredToolFailureLegacy(t *testing.T) {
	s := Server{Tools: []Tool{{Name: "test", Handler: func(context.Context, map[string]any) (any, error) {
		return nil, &ToolError{Code: "forbidden", Message: "Access denied", SuggestedAction: "Check project access."}
	}}}}
	var out bytes.Buffer
	if err := s.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"test"}}`), &out); err != nil {
		t.Fatal(err)
	}
	var r struct {
		Result struct {
			IsError bool
			Error   ToolError
			Content []struct{ Text string }
		}
		Error any
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Error != nil || !r.Result.IsError || r.Result.Error.Code != "forbidden" ||
		len(r.Result.Content) != 1 || r.Result.Content[0].Text != "Access denied" {
		t.Fatalf("unexpected failure response: %s (%v)", out.String(), err)
	}
}

func TestRedactsSecretsInBothToolRepresentations(t *testing.T) {
	const secret = "secret-quoted\"token"
	s := Server{Redact: strings.NewReplacer(secret, "[redacted]").Replace, Tools: []Tool{{
		Name: "test", OutputSchema: map[string]any{"type": "object"},
		Handler: func(context.Context, map[string]any) (any, error) {
			return map[string]any{"comments": []string{"sensitive " + secret}}, nil
		},
	}}}
	var out bytes.Buffer
	if err := s.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"test"}}`), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "secret-quoted") || strings.Count(out.String(), "[redacted]") != 2 {
		t.Fatal("redaction failed")
	}
}
