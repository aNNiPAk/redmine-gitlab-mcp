package projectcontext

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"redmine-gitlab-mcp/internal/api"
)

func TestSnapshotRejectsChangedReviewAndDiff(t *testing.T) {
	var changed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, "/api/v4/projects/42/merge_requests/9") {
		case "":
			fmt.Fprint(w, `{"sha":"abc1234"}`)
		case "/discussions":
			fmt.Fprintf(w, `[{"id":"a","notes":[{"id":1,"resolvable":true,"resolved":%t}]},{"id":"b","notes":[{"id":2,"resolvable":true,"resolved":false}]}]`, changed.Load())
		case "/changes":
			head := "abc1234"
			if changed.Load() {
				head = "def5678"
			}
			fmt.Fprintf(w, `{"sha":%q,"changes":[]}`, head)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := New(api.Config{GitlabURL: server.URL, GitlabProject: "42"})
	ctx := context.Background()
	review, err := s.Review(ctx, "!9", 0, 1, false, false)
	token := api.Str(api.Map(review)["snapshotToken"])
	if err != nil || token == "" || api.Map(review)["nextOffset"] != 1 {
		t.Fatalf("first page: %v, %v", review, err)
	}
	if _, err := s.ReviewSnapshot(ctx, "!9", 1, 1, false, false, token); err != nil {
		t.Fatalf("stable continuation: %v", err)
	}
	diff, err := s.MRDiff(ctx, "!9", "", 0)
	if err != nil || api.Map(diff)["headSha"] != "abc1234" || api.Map(diff)["sourceSha"] != "abc1234" {
		t.Fatalf("first diff: %v, %v", diff, err)
	}
	changed.Store(true)
	if _, err := s.ReviewSnapshot(ctx, "!9", 1, 1, false, false, token); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatalf("stale review did not detect change: %v", err)
	}
	if _, err := s.MRDiffAtHead(ctx, "!9", "", 0, "abc1234"); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatalf("stale diff did not detect change: %v", err)
	}
}
