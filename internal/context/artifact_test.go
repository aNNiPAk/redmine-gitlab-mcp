package projectcontext

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"redmine-gitlab-mcp/internal/api"
)

func TestArtifactDownload(t *testing.T) {
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		dir = filepath.Join(dir, "MiXeD-CaSe")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		dir = filepath.Join(filepath.Dir(dir), "mixed-case")
	}
	var externalHits atomic.Int32
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		externalHits.Add(1)
	}))
	defer external.Close()
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/api/v4/projects/42/jobs/")
		parts := strings.Split(p, "/")
		if len(parts) == 1 {
			fmt.Fprintf(w, `{"id":%s,"pipeline":{"id":17}}`, parts[0])
			return
		}
		switch p {
		case "1/artifacts", "1/artifacts/bin/build ü.txt":
			fmt.Fprint(w, "artifact contents")
		case "2/artifacts":
			w.(http.Flusher).Flush()
			fmt.Fprint(w, strings.Repeat("x", 65))
		case "3/artifacts":
			w.(http.Flusher).Flush()
			fmt.Fprint(w, "unfinished")
			w.(http.Flusher).Flush()
			close(started)
			<-r.Context().Done()
		case "4/artifacts":
			http.Redirect(w, r, external.URL, http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	cfg := api.Config{GitlabURL: server.URL, GitlabProject: "42", GitlabToken: "test-secret", ArtifactDownloads: api.ArtifactConfig{Enabled: true, RootDir: dir, MaxBytes: 64}}
	s := New(cfg)
	ctx := context.Background()
	paths := map[string]bool{}
	for _, path := range []string{"", "", "bin/build ü.txt"} {
		expected := fmt.Sprintf("%X", sha256.Sum256([]byte("artifact contents")))
		data, err := s.DownloadArtifactVerified(ctx, "", 1, path, expected)
		res := api.Map(data)
		if err != nil || res["status"] != "downloaded" || res["sha256"] != fmt.Sprintf("%x", sha256.Sum256([]byte("artifact contents"))) {
			t.Fatalf("download: %v, %v", res, err)
		}
		saved := api.Str(res["savedPath"])
		if paths[saved] || filepath.Dir(saved) != dir {
			t.Fatalf("unsafe or reused path: %q", saved)
		}
		paths[saved] = true
		body, err := os.ReadFile(saved)
		if err != nil || string(body) != "artifact contents" {
			t.Fatalf("file: %q, %v", body, err)
		}
	}
	for _, sample := range []struct {
		id           int
		path, status string
	}{
		{1, "../escape", "invalid_artifact_path"}, {1, "C:\\escape", "invalid_artifact_path"},
		{1, "/absolute", "invalid_artifact_path"}, {1, "a/%2e%2e/b", "invalid_artifact_path"},
		{2, "", "too_large"}, {4, "", "download_failed"}, {5, "", "expired_or_missing"},
	} {
		data, err := s.DownloadArtifact(ctx, "", sample.id, sample.path)
		if err != nil || api.Map(data)["status"] != sample.status || api.Map(data)["savedPath"] != nil {
			t.Fatalf("want %s, got %v, %v", sample.status, data, err)
		}
	}
	if externalHits.Load() != 0 {
		t.Fatal("external redirect was followed")
	}
	if data, err := s.DownloadArtifactVerified(ctx, "", 1, "", strings.Repeat("0", 64)); err != nil ||
		api.Map(data)["status"] != "checksum_mismatch" || api.Map(data)["savedPath"] != nil {
		t.Fatalf("digest mismatch: %v, %v", data, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { <-started; cancel() }()
	data, err := s.DownloadArtifact(ctx, "", 3, "")
	if err != nil || api.Map(data)["status"] != "cancelled" {
		t.Fatalf("cancel: %v, %v", data, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != len(paths) {
		t.Fatalf("unexpected files after failed transfers: %v, %v", files, err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err == nil {
		cfg.ArtifactDownloads.RootDir = alias
		data, err := New(cfg).DownloadArtifact(context.Background(), "", 1, "")
		if err != nil || api.Map(data)["status"] != "download_failed" {
			t.Fatalf("accepted symlink as root: %v, %v", data, err)
		}
	}
}

func FuzzArtifactPath(f *testing.F) {
	for _, seed := range []string{"bin/release.zip", "../escape", "C:\\escape", "docs/файл.txt", "%2e%2e"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		escaped, err := artifactPath(raw)
		if err == nil {
			for _, part := range strings.Split(escaped, "/") {
				if part == "." || part == ".." || strings.ContainsAny(part, "\\:") {
					t.Fatalf("unsafe escaped segment %q", part)
				}
			}
		}
	})
}
