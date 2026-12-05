package api

import (
	"context"
	"errors"
	"io"
	"sync"
)

var ErrBudgetExceeded = errors.New("HTTP operation budget exceeded")

type budgetKey struct{}

type httpBudget struct {
	mu       sync.Mutex
	requests int
	bytes    int64
}

func WithBudget(ctx context.Context, requests int, bytes int64) context.Context {
	return context.WithValue(ctx, budgetKey{}, &httpBudget{requests: requests, bytes: bytes})
}

func takeRequest(ctx context.Context) error {
	b, _ := ctx.Value(budgetKey{}).(*httpBudget)
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.requests <= 0 {
		return ErrBudgetExceeded
	}
	b.requests--
	return nil
}

type budgetReader struct {
	io.Reader
	budget *httpBudget
}

func (r budgetReader) Read(p []byte) (int, error) {
	b := r.budget
	b.mu.Lock()
	allowed := int(min(int64(len(p)), b.bytes))
	if allowed == 0 && len(p) > 0 {
		b.mu.Unlock()
		return 0, ErrBudgetExceeded
	}
	b.bytes -= int64(allowed)
	b.mu.Unlock()
	n, err := r.Reader.Read(p[:allowed])
	b.mu.Lock()
	b.bytes += int64(allowed - n)
	b.mu.Unlock()
	return n, err
}

func readWithinBudget(ctx context.Context, r io.Reader) io.Reader {
	if b, ok := ctx.Value(budgetKey{}).(*httpBudget); ok {
		return budgetReader{Reader: r, budget: b}
	}
	return r
}
