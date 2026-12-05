package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"sync"
)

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
		var problem map[string]any
		switch {
		case oversized:
			problem = rpcError(-32600, "Request exceeds 4 MiB")
		case len(line) == 0:
			continue
		case !json.Valid(line):
			problem = rpcError(-32700, "Parse error")
		default:
			r.pending = append(line, '\n')
			continue
		}
		if err := json.NewEncoder(r.output).Encode(response(nil, nil, problem)); err != nil {
			return 0, err
		}
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func (r *sdkFrames) Close() error { return r.input.Close() }
