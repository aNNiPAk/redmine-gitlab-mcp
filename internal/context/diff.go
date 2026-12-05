package projectcontext

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"redmine-gitlab-mcp/internal/api"
	"redmine-gitlab-mcp/internal/refs"
)

func selectedDiff(files any, path string) ([]map[string]any, bool, error) {
	a, ok := files.([]any)
	if !ok {
		return nil, false, fmt.Errorf("GitLab вернул некорректный diff")
	}
	selected := []map[string]any{}
	malformed := false
	for _, item := range a {
		f, ok := item.(map[string]any)
		if !ok || (api.Str(f["old_path"]) == "" && api.Str(f["new_path"]) == "") {
			malformed = true
			continue
		}
		if path == "" || api.Str(f["old_path"]) == path || api.Str(f["new_path"]) == path {
			selected = append(selected, f)
		}
	}
	return selected, malformed, nil
}
func diffReason(files []map[string]any, overflow, timeout bool) string {
	switch {
	case timeout:
		return "compare_timeout"
	case overflow:
		return "server_truncated"
	}
	for _, file := range files {
		if api.Bool(file["collapsed"]) || api.Bool(file["too_large"]) {
			return "server_truncated"
		}
		if api.Str(file["diff"]) == "" {
			return "diff_unavailable"
		}
	}
	return ""
}

func diffCompleteness(result map[string]any, files []map[string]any, path, reason string) error {
	setCompleteness(result, reason)
	if path != "" && len(files) == 0 {
		if reason == "" {
			return fmt.Errorf("файл не найден в diff: %s", path)
		}
		result["status"] = "unknown_incomplete"
	}
	return nil
}
func diffSummary(files []map[string]any) []any {
	list := []any{}
	for _, f := range files {
		list = append(list, map[string]any{"old_path": f["old_path"], "new_path": f["new_path"], "new_file": api.Bool(f["new_file"]), "deleted_file": api.Bool(f["deleted_file"]), "renamed_file": api.Bool(f["renamed_file"]), "diff_empty": api.Str(f["diff"]) == ""})
	}
	return list
}
func renderDiff(files []map[string]any) string {
	parts := []string{}
	for _, f := range files {
		diff := api.Str(f["diff"])
		if diff == "" {
			diff = "(diff отсутствует: бинарный файл либо ограничение GitLab)"
		}
		parts = append(parts, fmt.Sprintf("=== %s -> %s ===\n%s", api.Str(f["old_path"]), api.Str(f["new_path"]), diff))
	}
	return strings.Join(parts, "\n\n")
}
func (s *Service) MRDiff(ctx context.Context, reference, path string, offset int) (any, error) {
	return s.MRDiffAtHead(ctx, reference, path, offset, "")
}

func (s *Service) MRDiffAtHead(ctx context.Context, reference, path string, offset int, expectedHead string) (any, error) {
	iid, project, base, e := s.mrLocation(ctx, reference)
	if e != nil {
		return nil, e
	}
	data, e := doc(ctx, s.API.Gitlab, base+"/changes", expectedHead != "")
	if e != nil {
		return nil, e
	}
	head := api.Str(api.Map(data["diff_refs"])["head_sha"])
	source := api.Str(data["sha"])
	if head == "" {
		head = source
	}
	if expectedHead != "" {
		if head == "" {
			return nil, ErrSnapshotUnavailable
		}
		if !strings.EqualFold(head, expectedHead) {
			return nil, ErrSnapshotChanged
		}
	}
	rawFiles := data["changes"]
	reason := ""
	if rawFiles == nil {
		rawFiles = []any{}
		reason = "missing_changes"
	}
	files, malformed, e := selectedDiff(rawFiles, path)
	if e != nil {
		return nil, e
	}
	overflow := api.Bool(data["overflow"])
	if reason == "" || overflow {
		reason = diffReason(files, overflow, false)
	}
	if reason == "" && malformed {
		reason = "invalid_diff_entries"
	}
	result := map[string]any{"reference": reference, "project": project, "iid": iid, "path": nilIfEmpty(path), "overflow": overflow, "note": "При серверном усечении diff используйте локальный Git и SHA коммитов"}
	result["headSha"], result["sourceSha"] = nilIfEmpty(head), nilIfEmpty(source)
	if e := diffCompleteness(result, files, path, reason); e != nil {
		return nil, e
	}
	part, e := s.diffPage(files, offset, result["status"] == "unknown_incomplete")
	if e != nil {
		return nil, e
	}
	result["offset"], result["totalLength"], result["nextOffset"], result["diff"] = part["offset"], part["totalLength"], part["nextOffset"], part["text"]
	return result, nil
}
func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func (s *Service) CommitDiff(ctx context.Context, sha, project, reference, path, mode string, offset int, refresh bool) (any, error) {
	sha, e := refs.ValidSHA(sha)
	if e != nil {
		return nil, e
	}
	id, e := s.mrProject(ctx, project, reference)
	if e != nil {
		return nil, e
	}
	prefix := fmt.Sprintf("api/v4/projects/%s/repository/commits/%s", id, sha)
	obj, _, e := s.API.Gitlab.JSON(ctx, prefix+"/diff", refresh)
	if e != nil {
		return nil, e
	}
	files, malformed, e := selectedDiff(obj, path)
	if e != nil {
		return nil, e
	}
	meta, me := safeSection("commit_details", func() (map[string]any, error) { return doc(ctx, s.API.Gitlab, prefix, refresh) })
	summary := diffSummary(files)
	var content map[string]any
	errors := failures(me)
	res := map[string]any{"sha": sha, "project": id, "reference": nilIfEmpty(reference), "mode": mode, "path": nilIfEmpty(path), "title": meta["title"], "message": meta["message"], "committed_date": meta["committed_date"], "partial": len(errors) > 0, "errors": errors, "changed_files_count": len(summary), "changed_files": summary[:min(len(summary), 200)], "filesPreviewTruncated": len(summary) > 200, "note": "GitLab 11.11.3 может ограничивать diff на сервере; отсутствие файла не доказывает, что его не меняли"}
	reason := diffReason(files, false, false)
	if reason == "" && malformed {
		reason = "invalid_diff_entries"
	}
	if path != "" && len(files) == 0 {
		if reason == "" {
			reason = "diff_completeness_unknown"
		}
	} else if reason == "" && me != nil {
		reason = "api_error"
	}
	_ = diffCompleteness(res, files, path, reason)
	if mode == "full" {
		content, e = s.diffPage(files, offset, res["status"] == "unknown_incomplete")
		if e != nil {
			return nil, e
		}
	}
	if content != nil {
		res["offset"] = content["offset"]
		res["totalLength"] = content["totalLength"]
		res["nextOffset"] = content["nextOffset"]
		res["diff"] = content["text"]
	}
	return res, nil
}
func (s *Service) Compare(ctx context.Context, from, to, project, reference, path string, straight bool, mode string, offset int, refresh bool) (any, error) {
	from, e := refs.ValidSHA(from)
	if e != nil {
		return nil, e
	}
	to, e = refs.ValidSHA(to)
	if e != nil {
		return nil, e
	}
	id, e := s.mrProject(ctx, project, reference)
	if e != nil {
		return nil, e
	}
	query := url.Values{"from": {from}, "to": {to}, "straight": {fmt.Sprintf("%t", straight)}}
	data, e := doc(ctx, s.API.Gitlab, fmt.Sprintf("api/v4/projects/%s/repository/compare?%s", id, query.Encode()), refresh)
	if e != nil {
		return nil, e
	}
	rawFiles := data["diffs"]
	timedOut := api.Bool(data["compare_timeout"])
	overflow := api.Bool(data["overflow"])
	if rawFiles == nil && (timedOut || overflow) {
		rawFiles = []any{}
	}
	files, malformed, e := selectedDiff(rawFiles, path)
	if e != nil {
		return nil, e
	}
	summary := diffSummary(files)
	commits := api.Objects(data["commits"])
	preview := []any{}
	for i, c := range commits {
		if i >= 50 {
			break
		}
		preview = append(preview, commitSummary(c))
	}
	var latest any
	if c := api.Map(data["commit"]); len(c) > 0 {
		latest = commitSummary(c)
	}
	res := map[string]any{"from": from, "to": to, "project": id, "reference": nilIfEmpty(reference), "straight": straight, "mode": mode, "path": nilIfEmpty(path), "compare_timeout": api.Bool(data["compare_timeout"]), "compare_same_ref": api.Bool(data["compare_same_ref"]), "latest_commit": latest, "commits_count": len(commits), "commits": preview, "commitsPreviewTruncated": len(commits) > 50, "changed_files_count": len(summary), "changed_files": summary[:min(len(summary), 200)], "filesPreviewTruncated": len(summary) > 200, "note": "compare_timeout и ограничения сервера GitLab могут делать diff неполным"}
	reason := diffReason(files, overflow, timedOut)
	if reason == "" && malformed {
		reason = "invalid_diff_entries"
	}
	if e := diffCompleteness(res, files, path, reason); e != nil {
		return nil, e
	}
	if mode == "full" {
		part, e := s.diffPage(files, offset, res["status"] == "unknown_incomplete")
		if e != nil {
			return nil, e
		}
		res["offset"] = part["offset"]
		res["totalLength"] = part["totalLength"]
		res["nextOffset"] = part["nextOffset"]
		res["diff"] = part["text"]
	}
	return res, nil
}
func (s *Service) diffPage(files []map[string]any, offset int, unavailable bool) (map[string]any, error) {
	if unavailable {
		return map[string]any{"offset": offset, "totalLength": 0, "nextOffset": nil, "text": ""}, nil
	}
	return Slice(s.redact(renderDiff(files)), offset, DiffChunk)
}
func (s *Service) PipelineJobs(ctx context.Context, reference string, pipelineID, page int) (any, error) {
	return s.ProjectPipelineJobs(ctx, "", reference, pipelineID, page, false)
}

func (s *Service) ProjectPipelineJobs(ctx context.Context, project, reference string, pipelineID, page int, refresh bool) (any, error) {
	project, e := s.mrProject(ctx, project, reference)
	if e != nil {
		return nil, e
	}
	p, e := s.API.GLPage(ctx, fmt.Sprintf("api/v4/projects/%s/pipelines/%d/jobs", project, pipelineID), page, 50, refresh)
	if e != nil {
		return nil, e
	}
	jobs := []any{}
	for _, j := range p.Items {
		jobs = append(jobs, api.Pick(j, "id", "name", "stage", "status", "created_at", "finished_at", "web_url"))
	}
	return map[string]any{"reference": reference, "project": project, "pipelineId": pipelineID, "page": page, "nextPage": nullableInt(p.Next), "jobs": jobs}, nil
}
func (s *Service) JobTrace(ctx context.Context, reference string, jobID, offset int) (any, error) {
	return s.ProjectJobTrace(ctx, "", reference, jobID, offset, "full", false)
}
