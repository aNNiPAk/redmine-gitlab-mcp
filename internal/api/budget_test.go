package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestOperationBudgetCountsAttemptsAndBytes(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/retry" {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, "123456")
	}))
	defer server.Close()
	client := NewClient(server.URL, "", "PRIVATE-TOKEN")
	ctx := WithBudget(context.Background(), 2, 20)
	if _, err := client.Bytes(ctx, "retry", 20); !errors.Is(err, ErrBudgetExceeded) || requests.Load() != 2 {
		t.Fatalf("retry budget: requests=%d error=%v", requests.Load(), err)
	}
	ctx = WithBudget(context.Background(), 5, 10)
	if data, err := client.Bytes(ctx, "file", 20); err != nil || len(data) != 6 {
		t.Fatalf("first response: %q, %v", data, err)
	}
	if data, err := client.Bytes(ctx, "file", 20); !errors.Is(err, ErrBudgetExceeded) || data != nil {
		t.Fatalf("byte budget: %q, %v", data, err)
	}
}
