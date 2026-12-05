package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestInvalidToolArguments(t *testing.T) {
	schema := Schema([]string{"id"}, map[string]any{
		"id":     map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
		"offset": map[string]any{"type": "integer", "minimum": 0},
		"mode":   map[string]any{"type": "string", "enum": []string{"summary", "full"}},
	})
	for _, args := range []string{
		`{}`, `null`, `[]`, `{"id":1,"refesh":true}`, `{"id":1.5}`, `{"id":"1"}`,
		`{"id":0}`, `{"id":101}`, `{"id":1,"offset":-1}`, `{"id":1,"mode":"invalid"}`,
		`{"id":1.00000000000000001}`, `{"id":1e999999999}`,
	} {
		if _, err := decodeArguments(schema, json.RawMessage(args)); err == nil {
			t.Errorf("accepted invalid arguments: %s", args)
		}
	}
	if args, err := decodeArguments(schema, json.RawMessage(`{"id":1.0e1}`)); err != nil || args["id"] != 10 {
		t.Fatalf("integral exponent rejected: %v (%v)", args, err)
	}
}

func FuzzDecodeRequest(f *testing.F) {
	f.Add(`{"jsonrpc":"2.0","method":"ping","id":1}`)
	f.Add("{")
	f.Add("\n{}\n")
	f.Fuzz(func(t *testing.T, input string) {
		source := io.NopCloser(strings.NewReader(input))
		var failures bytes.Buffer
		frames := &sdkFrames{input: source, reader: bufio.NewReader(source), output: &failures}
		valid, err := io.ReadAll(frames)
		if err != nil {
			t.Fatal(err)
		}
		for _, data := range [][]byte{valid, failures.Bytes()} {
			for _, line := range bytes.Split(bytes.TrimSpace(data), []byte{'\n'}) {
				if len(line) > 0 && !json.Valid(line) {
					t.Fatal("frame filter emitted invalid JSON")
				}
			}
		}
	})
}
