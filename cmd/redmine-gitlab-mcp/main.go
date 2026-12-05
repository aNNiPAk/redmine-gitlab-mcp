package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"redmine-gitlab-mcp/internal/api"
	projectcontext "redmine-gitlab-mcp/internal/context"
	"redmine-gitlab-mcp/internal/mcp"
	"redmine-gitlab-mcp/internal/setup"
	"redmine-gitlab-mcp/internal/version"
	"strings"
	"syscall"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "setup" {
		binary, err := os.Executable()
		if err == nil {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			err = setup.Run(ctx, os.Args[2:], binary, api.DefaultConfigPath(), os.Stdin, os.Stdout, os.Stderr)
			stop()
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	configPath := flag.String("config", api.DefaultConfigPath(), "Path to config.local.json")
	doctor := flag.Bool("doctor", false, "Check Redmine and GitLab API connectivity")
	ver := flag.Bool("version", false, "Print version")
	flag.Parse()
	if *ver {
		fmt.Println(version.Version)
		return
	}
	cfg, e := api.LoadConfig(*configPath)
	if e != nil {
		fmt.Fprintln(os.Stderr, "Configuration:", e)
		os.Exit(1)
	}
	for _, endpoint := range []struct{ name, value string }{{"redmineUrl", cfg.RedmineURL}, {"gitlabUrl", cfg.GitlabURL}} {
		u, _ := url.Parse(endpoint.value)
		if u.Scheme == "http" && !strings.EqualFold(u.Hostname(), "localhost") && u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" {
			fmt.Fprintln(os.Stderr, "WARNING:", endpoint.name, "uses HTTP without TLS; API tokens are transmitted in plaintext")
		}
	}
	service := projectcontext.New(cfg)
	if configMayExposeSecrets(*configPath) {
		fmt.Fprintln(os.Stderr, "WARNING: configuration permissions allow access by other users")
	}
	redact := cfg.Redactor()
	if *doctor {
		result, e := service.Doctor(context.Background())
		if e != nil {
			fmt.Fprintln(os.Stderr, redact(e.Error()))
			os.Exit(1)
		}
		b, _ := json.MarshalIndent(result, "", "  ")
		fmt.Println(redact(string(b)))
		if result["ok"] != true {
			os.Exit(1)
		}
		return
	}
	server := &mcp.Server{Version: version.Version, Tools: tools(service), MaxConcurrent: cfg.MaxConcurrentTools, Redact: redact}
	fmt.Fprintln(os.Stderr, "Redmine GitLab MCP", version.Version, "ready (stdio, read-only)")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	e = server.Run(ctx)
	if e != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "MCP:", e)
		os.Exit(1)
	}
}
func tool(name, desc string, required []string, props map[string]any, handler func(context.Context, map[string]any) (any, error)) mcp.Tool {
	readOnly := name != "download_job_artifact"
	return mcp.Tool{Name: name, Description: desc, Schema: mcp.Schema(required, props),
		OutputSchema: outputSchema(name),
		Annotations:  map[string]any{"readOnlyHint": readOnly, "destructiveHint": false, "idempotentHint": readOnly, "openWorldHint": true},
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			result, err := handler(api.WithBudget(ctx, 64, 64<<20), args)
			if errors.Is(err, projectcontext.ErrSnapshotChanged) {
				return nil, &mcp.ToolError{Code: "snapshot_changed", Message: err.Error(), SuggestedAction: "Start again from offset 0 with refresh enabled where available."}
			}
			if errors.Is(err, projectcontext.ErrSnapshotUnavailable) {
				return nil, &mcp.ToolError{Code: "snapshot_unavailable", Message: err.Error(), Retryable: true, Partial: true, IncompleteReason: "snapshot_unavailable", SuggestedAction: "Start again from offset 0 and verify the source version."}
			}
			if errors.Is(err, api.ErrBudgetExceeded) {
				return nil, &mcp.ToolError{Code: "budget_exceeded", Message: err.Error(), Partial: true, IncompleteReason: "budget_exceeded", SuggestedAction: "Narrow the request or retrieve one page at a time."}
			}
			var remote *api.HTTPError
			if errors.As(err, &remote) {
				code := "upstream_error"
				action := "Check remote service availability."
				switch remote.Status {
				case 401, 403:
					code, action = "forbidden", "Check credentials and access to the project or issue."
				case 404:
					code, action = "not_found_or_inaccessible", "Verify the identifier and your access to it."
				}
				return nil, &mcp.ToolError{Code: code, Message: fmt.Sprintf("Remote API request failed (HTTP status %d)", remote.Status), Retryable: remote.Retryable, SuggestedAction: action, Details: map[string]any{"status": remote.Status}}
			}
			return result, err
		}}
}
func sField(desc string) any { return mcp.Field("string", desc) }
func bField(desc string) any { return mcp.Field("boolean", desc) }
func nField(minimum int, desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": minimum, "description": desc}
}
func positive(name string, a map[string]any, def int, required bool) (int, error) {
	return mcp.Positive(name, a, def, required)
}
func nonNegative(name string, a map[string]any, def int) (int, error) {
	return mcp.NonNegative(name, a, def)
}
func stringField(name string, a map[string]any, required bool) (string, error) {
	return mcp.String(name, a, required)
}
func boolField(name string, a map[string]any, def bool) (bool, error) { return mcp.Bool(name, a, def) }
func modeField(a map[string]any) (string, error)                      { return mcp.Mode(a) }
func checkLimit(n, maximum int) error {
	if n > maximum {
		return fmt.Errorf("limit не должен превышать %d", maximum)
	}
	return nil
}
func tools(s *projectcontext.Service) []mcp.Tool {
	t := []mcp.Tool{}
	t = append(t, tool("get_issue", "Read Redmine #ID, latest journal entries in summary; full mode pages all entries", []string{"id"}, map[string]any{"id": nField(1, "Redmine issue ID"), "mode": map[string]any{"type": "string", "enum": []string{"summary", "full"}}, "journalOffset": nField(0, "Full journal offset, default 0"), "journalLimit": map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "Full journal page size, default 30"}, "refresh": bField("Bypass cache")}, func(ctx context.Context, a map[string]any) (any, error) {
		id, e := positive("id", a, 0, true)
		if e != nil {
			return nil, e
		}
		mode, e := modeField(a)
		if e != nil {
			return nil, e
		}
		offset, e := nonNegative("journalOffset", a, 0)
		if e != nil {
			return nil, e
		}
		limit, e := positive("journalLimit", a, 30, false)
		if e != nil {
			return nil, e
		}
		if e = checkLimit(limit, 100); e != nil {
			return nil, e
		}
		refresh, e := boolField("refresh", a, false)
		if e != nil {
			return nil, e
		}
		return s.Issue(ctx, id, mode, offset, limit, refresh)
	}))
	t = append(t, tool("get_issue_attachment", "Read text attachment from Redmine up to 512 KiB", []string{"id"}, map[string]any{"id": nField(1, "Attachment numeric ID"), "offset": nField(0, "Offset in Unicode code points, default 0. Continue with nextOffset.")}, func(ctx context.Context, a map[string]any) (any, error) {
		id, e := positive("id", a, 0, true)
		if e != nil {
			return nil, e
		}
		offset, e := nonNegative("offset", a, 0)
		if e != nil {
			return nil, e
		}
		return s.IssueAttachmentPage(ctx, id, offset)
	}))
	t = append(t, tool("get_merge_request", "Read MR !9999, theme!9999 or GitLab MR URL, summary/full; partial=true on noncritical API failure", []string{"reference"}, map[string]any{"reference": sField("!9999, theme!9999 or GitLab MR URL"), "mode": map[string]any{"type": "string", "enum": []string{"summary", "full"}}, "discussionPage": nField(1, "Discussion page default 1"), "commitsPage": nField(1, "Commits page default 1"), "refresh": bField("Bypass cache")}, func(ctx context.Context, a map[string]any) (any, error) {
		ref, e := stringField("reference", a, true)
		if e != nil {
			return nil, e
		}
		mode, e := modeField(a)
		if e != nil {
			return nil, e
		}
		dp, e := positive("discussionPage", a, 1, false)
		if e != nil {
			return nil, e
		}
		cp, e := positive("commitsPage", a, 1, false)
		if e != nil {
			return nil, e
		}
		r, e := boolField("refresh", a, false)
		if e != nil {
			return nil, e
		}
		return s.MergeRequest(ctx, ref, mode, dp, cp, r)
	}))
	t = append(t, tool("get_mr_review", "Read MR review, unresolved discussions, linkedDiscussions, commitReferences; paginate with nextOffset", []string{"reference"}, map[string]any{"reference": sField("!9999, theme!9999 or GitLab MR URL"), "offset": nField(0, "Review offset"), "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "description": "Page size default 20"}, "includeResolved": bField("Include resolved discussions"), "refresh": bField("Bypass cache"), "expectedSnapshotToken": sField("Use snapshotToken from the previous page to detect changes")}, func(ctx context.Context, a map[string]any) (any, error) {
		ref, e := stringField("reference", a, true)
		if e != nil {
			return nil, e
		}
		off, e := nonNegative("offset", a, 0)
		if e != nil {
			return nil, e
		}
		limit, e := positive("limit", a, 20, false)
		if e != nil {
			return nil, e
		}
		if e = checkLimit(limit, 50); e != nil {
			return nil, e
		}
		include, e := boolField("includeResolved", a, false)
		if e != nil {
			return nil, e
		}
		r, e := boolField("refresh", a, false)
		if e != nil {
			return nil, e
		}
		expected, _ := stringField("expectedSnapshotToken", a, false)
		return s.ReviewSnapshot(ctx, ref, off, limit, include, r, expected)
	}))
	t = append(t, tool("get_mr_discussion", "Return entire thread by !9999#note_99999, theme!9999#note_99999 or full GitLab URL; nonrecursive", []string{"reference"}, map[string]any{"reference": sField("MR comment link"), "refresh": bField("Bypass cache")}, func(ctx context.Context, a map[string]any) (any, error) {
		ref, e := stringField("reference", a, true)
		if e != nil {
			return nil, e
		}
		r, e := boolField("refresh", a, false)
		if e != nil {
			return nil, e
		}
		return s.Discussion(ctx, ref, r)
	}))
	t = append(t, tool("find_related_merge_requests", "Bounded search GitLab MR titles/descriptions referencing Redmine issue", []string{"issueId"}, map[string]any{"issueId": nField(1, "Redmine issue ID"), "project": sField("Optional GitLab project alias"), "refresh": bField("Bypass cache")}, func(ctx context.Context, a map[string]any) (any, error) {
		id, e := positive("issueId", a, 0, true)
		if e != nil {
			return nil, e
		}
		project, e := stringField("project", a, false)
		if e != nil {
			return nil, e
		}
		r, e := boolField("refresh", a, false)
		if e != nil {
			return nil, e
		}
		return s.FindRelated(ctx, id, project, r)
	}))
	t = append(t, tool("get_merge_request_diff", "Read MR diff with optional path filter and 16000-character chunks", []string{"reference"}, map[string]any{"reference": sField("!9999, theme!9999 or GitLab MR URL"), "path": sField("Optional file path"), "offset": nField(0, "Diff text offset"), "expectedHeadSha": sField("Expected headSha from a prior diff or review")}, func(ctx context.Context, a map[string]any) (any, error) {
		ref, e := stringField("reference", a, true)
		if e != nil {
			return nil, e
		}
		path, e := stringField("path", a, false)
		if e != nil {
			return nil, e
		}
		offset, e := nonNegative("offset", a, 0)
		if e != nil {
			return nil, e
		}
		expected, _ := stringField("expectedHeadSha", a, false)
		return s.MRDiffAtHead(ctx, ref, path, offset, expected)
	}))
	t = append(t, tool("get_commit_diff", "Get a commit diff by SHA, optionally project or reference, path, summary/full, chunk offset", []string{"sha"}, map[string]any{"sha": sField("7-40 hex SHA"), "project": sField("Project alias or ID"), "reference": sField("MR reference instead of project"), "path": sField("Optional file path"), "mode": map[string]any{"type": "string", "enum": []string{"summary", "full"}}, "offset": nField(0, "Chunk offset"), "refresh": bField("Bypass cache")}, func(ctx context.Context, a map[string]any) (any, error) {
		sha, e := stringField("sha", a, true)
		if e != nil {
			return nil, e
		}
		project, e := stringField("project", a, false)
		if e != nil {
			return nil, e
		}
		ref, e := stringField("reference", a, false)
		if e != nil {
			return nil, e
		}
		path, e := stringField("path", a, false)
		if e != nil {
			return nil, e
		}
		mode, e := modeField(a)
		if e != nil {
			return nil, e
		}
		offset, e := nonNegative("offset", a, 0)
		if e != nil {
			return nil, e
		}
		r, e := boolField("refresh", a, false)
		if e != nil {
			return nil, e
		}
		return s.CommitDiff(ctx, sha, project, ref, path, mode, offset, r)
	}))
	t = append(t, tool("compare_commits", "Compare two commit SHAs; straight=true means from..to", []string{"from", "to"}, map[string]any{"from": sField("7-40 hex SHA"), "to": sField("7-40 hex SHA"), "project": sField("Project alias or ID"), "reference": sField("MR reference instead of project"), "path": sField("Optional file path"), "straight": bField("Default true; false uses merge-base"), "mode": map[string]any{"type": "string", "enum": []string{"summary", "full"}}, "offset": nField(0, "Chunk offset"), "refresh": bField("Bypass cache")}, func(ctx context.Context, a map[string]any) (any, error) {
		from, e := stringField("from", a, true)
		if e != nil {
			return nil, e
		}
		to, e := stringField("to", a, true)
		if e != nil {
			return nil, e
		}
		project, e := stringField("project", a, false)
		if e != nil {
			return nil, e
		}
		ref, e := stringField("reference", a, false)
		if e != nil {
			return nil, e
		}
		path, e := stringField("path", a, false)
		if e != nil {
			return nil, e
		}
		straight, e := boolField("straight", a, true)
		if e != nil {
			return nil, e
		}
		mode, e := modeField(a)
		if e != nil {
			return nil, e
		}
		offset, e := nonNegative("offset", a, 0)
		if e != nil {
			return nil, e
		}
		r, e := boolField("refresh", a, false)
		if e != nil {
			return nil, e
		}
		return s.Compare(ctx, from, to, project, ref, path, straight, mode, offset, r)
	}))
	t = append(t, tool("get_pipeline_jobs", "List jobs for a GitLab pipeline ID", []string{"pipelineId"}, map[string]any{"project": sField("Project ID, path or alias"), "reference": sField("MR reference instead of project"), "pipelineId": nField(1, "Pipeline numeric ID"), "page": nField(1, "Page default 1"), "refresh": bField("Bypass cache")}, func(ctx context.Context, a map[string]any) (any, error) {
		ref, e := stringField("reference", a, false)
		if e != nil {
			return nil, e
		}
		id, e := positive("pipelineId", a, 0, true)
		if e != nil {
			return nil, e
		}
		p, e := positive("page", a, 1, false)
		if e != nil {
			return nil, e
		}
		project, _ := stringField("project", a, false)
		refresh, _ := boolField("refresh", a, false)
		return s.ProjectPipelineJobs(ctx, project, ref, id, p, refresh)
	}))
	t = append(t, tool("get_job_trace", "Read a CI log. Use errors, summary or tail for compact output.", []string{"jobId"}, map[string]any{"project": sField("Project ID, path or alias"), "reference": sField("MR reference instead of project"), "jobId": nField(1, "CI job numeric ID"), "offset": nField(0, "Unicode code point offset for full view"), "view": map[string]any{"type": "string", "enum": []string{"full", "tail", "errors", "summary"}, "default": "full"}, "refresh": bField("Bypass trace cache")}, func(ctx context.Context, a map[string]any) (any, error) {
		ref, e := stringField("reference", a, false)
		if e != nil {
			return nil, e
		}
		id, e := positive("jobId", a, 0, true)
		if e != nil {
			return nil, e
		}
		offset, e := nonNegative("offset", a, 0)
		if e != nil {
			return nil, e
		}
		project, _ := stringField("project", a, false)
		refresh, _ := boolField("refresh", a, false)
		view, _ := stringField("view", a, false)
		if view == "" {
			view = "full"
		}
		return s.ProjectJobTrace(ctx, project, ref, id, offset, view, refresh)
	}))
	t = append(t, pipelineTools(s)...)
	download := tool("download_job_artifact", "Save a GitLab job artifact locally when enabled by the operator. Get user confirmation before calling.", []string{"jobId"}, map[string]any{
		"project":        sField("GitLab project ID, path or alias"),
		"jobId":          nField(1, "CI job ID"),
		"artifactPath":   sField("Relative file path inside the archive. Omit to download the ZIP."),
		"expectedSha256": sField("Optional expected SHA-256 digest as 64 hex digits. A mismatch prevents saving the file."),
	}, func(ctx context.Context, a map[string]any) (any, error) {
		project, _ := stringField("project", a, false)
		id, _ := positive("jobId", a, 0, true)
		path, _ := stringField("artifactPath", a, false)
		expected, _ := stringField("expectedSha256", a, false)
		result, err := s.DownloadArtifactVerified(ctx, project, id, path, expected)
		if err != nil {
			return nil, err
		}
		details := api.Map(result)
		if status := api.Str(details["status"]); status != "downloaded" {
			action := "Check the job ID, artifact path and download configuration."
			var reason any
			if status == "budget_exceeded" {
				reason = status
			}
			return nil, &mcp.ToolError{Code: status, Message: "Artifact download: " + status, Retryable: status == "download_failed", Partial: reason != nil, IncompleteReason: reason, SuggestedAction: action, Details: details}
		}
		return result, nil
	})
	download.Timeout = s.API.Cfg.ArtifactDownloads.Timeout()
	return append(t, download)
}
