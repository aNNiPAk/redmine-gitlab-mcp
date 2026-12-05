package projectcontext

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"redmine-gitlab-mcp/internal/api"
)

func TestProjectJobTraceViews(t *testing.T) {
	var traceReads atomic.Int32
	trace := strings.Repeat("normal\r\n", 220) + "before\r\n\x1b[31mERROR: сбой\x1b[0m\r\nafter\r\nERROR: сбой\r\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v4/projects/42/jobs/22":
			fmt.Fprint(w, `{"id":22,"status":"failed"}`)
		case "/api/v4/projects/42/jobs/22/trace":
			traceReads.Add(1)
			fmt.Fprint(w, trace)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := New(api.Config{GitlabURL: server.URL, GitlabProject: "42"})
	ctx := context.Background()
	for _, mode := range []string{"full", "tail", "errors", "summary"} {
		data, err := s.ProjectJobTrace(ctx, "42", "", 22, 0, mode, false)
		if err != nil {
			t.Fatal(err)
		}
		res := api.Map(data)
		switch mode {
		case "full":
			if res["trace"] != trace {
				t.Fatal("full trace changed original text")
			}
		case "tail":
			lines := strings.Split(api.Str(res["trace"]), "\n")
			if len(lines) != 200 || lines[199] != "ERROR: сбой" {
				t.Fatal("unexpected tail")
			}
		case "errors":
			if res["trace"] != "before\nERROR: сбой\nafter\nERROR: сбой" {
				t.Fatalf("unexpected error context: %q", res["trace"])
			}
		case "summary":
			if res["trace"] != nil || res["matchingLines"] != 2 || res["logMayChange"] != false {
				t.Fatalf("unexpected summary: %v", res)
			}
		}
	}
	if traceReads.Load() != 1 {
		t.Fatal("terminal trace was fetched more than once")
	}
	if _, err := s.ProjectJobTrace(ctx, "42", "", 22, 0, "tail", true); err != nil || traceReads.Load() != 2 {
		t.Fatalf("refresh failed: %v", err)
	}
	if _, err := s.ProjectJobTrace(ctx, "42", "!1", 22, 0, "tail", false); err == nil {
		t.Fatal("accepted both project and reference")
	}
	if _, err := s.ProjectJobTrace(ctx, "43", "", 22, 0, "tail", false); err == nil {
		t.Fatal("accepted inaccessible trace")
	}
}

func TestProjectPipelineQueries(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/api/v4/projects/42/pipelines":
			if q.Get("page") != "1" || q.Get("per_page") != "10" {
				t.Error("unexpected pagination:", q)
			}
			ref := q.Get("ref")
			switch ref {
			case "develop", "release/2.5":
				if q.Get("scope") != "branches" || q.Get("status") != "failed" {
					t.Error("unexpected branch filters:", q)
				}
			case "v2.5.1":
				if q.Get("scope") != "tags" {
					t.Error("unexpected tag filters:", q)
				}
			default:
				t.Error("unexpected ref:", ref)
			}
			w.Header().Set("X-Next-Page", "2")
			fmt.Fprintf(w, `[{"id":18,"ref":%q,"status":"failed"},null,{"id":17}]`, ref)
		case "/api/v4/projects/42/pipelines/18":
			fmt.Fprint(w, `{"id":18,"ref":"develop","status":"failed"}`)
		case "/api/v4/projects/42/pipelines/18/jobs":
			if q.Get("page") == "2" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("X-Next-Page", "2")
			fmt.Fprint(w, `[{"id":22,"name":"build","status":"failed","artifacts_file":{"filename":"build.zip","size":50}},null]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := New(api.Config{GitlabURL: server.URL, GitlabProject: "42", GitlabProjects: map[string]string{"build": "42"}})
	ctx := context.Background()
	for _, sample := range []struct{ ref, kind, status string }{
		{"develop", "branch", "failed"}, {"release/2.5", "branch", "failed"}, {"v2.5.1", "tag", ""},
	} {
		data, err := s.ListPipelines(ctx, "build", sample.ref, sample.kind, sample.status, 1, 10, true)
		res := api.Map(data)
		if err != nil || res["nextPage"] != 2 || res["partial"] != true {
			t.Fatalf("list pipelines: %v, %v", res, err)
		}
		items := api.Objects(res["items"])
		if len(items) != 1 || items[0]["ref"] != sample.ref || items[0]["tag"] != nil || items[0]["created_at"] != nil {
			t.Fatalf("unexpected pipeline items: %v", items)
		}
	}
	data, err := s.Pipeline(ctx, "", 18, 1, 50, false)
	if err != nil || api.Map(data)["nextJobsPage"] != 2 || api.Map(data)["jobsComplete"] != false || api.Map(data)["incompleteReason"] != "invalid_job_list" {
		t.Fatalf("pipeline jobs: %v, %v", data, err)
	}
	data, err = s.Pipeline(ctx, "", 18, 2, 50, false)
	if err != nil || api.Map(data)["partial"] != true || api.Map(data)["jobsComplete"] != false {
		t.Fatalf("jobs access failure: %v, %v", data, err)
	}
	data, err = s.Pipeline(api.WithBudget(ctx, 1, 1000), "", 18, 2, 50, true)
	if err != nil || api.Map(data)["incompleteReason"] != "budget_exceeded" || api.Map(data)["partial"] != true {
		t.Fatalf("jobs budget: %v, %v", data, err)
	}
	if _, err := s.Pipeline(ctx, "43", 18, 1, 50, false); err == nil {
		t.Fatal("accepted a pipeline from the wrong project")
	}
}
