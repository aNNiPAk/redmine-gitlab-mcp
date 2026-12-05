package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"sync"
)

const maxMessageBytes = 4 * 1024 * 1024

func readMessage(reader *bufio.Reader) ([]byte, bool, error) {
	var line []byte
	oversized := false
	for {
		part, err := reader.ReadSlice('\n')
		if !oversized {
			if len(line)+len(part) > maxMessageBytes {
				oversized = true
				line = nil
			} else {
				line = append(line, part...)
			}
		}
		if err != bufio.ErrBufferFull {
			return line, oversized, err
		}
	}
}

// sdkOutput serializes the SDK's replies with errors produced while reading
// frames. Closing the underlying stream must be able to interrupt a write.
type sdkOutput struct {
	io.WriteCloser
	mu sync.Mutex
}

func (w *sdkOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.WriteCloser.Write(p)
}

type sdkFrames struct {
	input   io.ReadCloser
	reader  *bufio.Reader
	output  io.Writer
	pending []byte
	eof     bool
}

func (r *sdkFrames) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 {
		if r.eof {
			return 0, io.EOF
		}
		line, oversized, err := readMessage(r.reader)
		if err != nil && err != io.EOF {
			return 0, err
		}
		r.eof = err == io.EOF
		line = bytes.TrimSpace(line)
		var code int
		var message string
		switch {
		case oversized:
			code, message = -32600, "Request exceeds 4 MiB"
		case len(line) == 0:
			continue
		case !json.Valid(line):
			code, message = -32700, "Parse error"
		default:
			r.pending = append(line, '\n')
			continue
		}
		failure := map[string]any{"jsonrpc": "2.0", "id": nil,
			"error": map[string]any{"code": code, "message": message}}
		if err := json.NewEncoder(r.output).Encode(failure); err != nil {
			return 0, err
		}
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func (r *sdkFrames) Close() error { return r.input.Close() }
