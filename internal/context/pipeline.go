package projectcontext

import (
	"context"
	"fmt"
	"net/url"

	"redmine-gitlab-mcp/internal/api"
)

func (s *Service) ListPipelines(ctx context.Context, project, ref, refType, status string, page, limit int, refresh bool) (any, error) {
	id, err := s.API.Project(ctx, project)
	if err != nil {
		return nil, err
	}
	query := url.Values{}
	if ref != "" {
		query.Set("ref", ref)
	}
	if status != "" {
		query.Set("status", status)
	}
	switch refType {
	case "branch":
		query.Set("scope", "branches")
	case "tag":
		query.Set("scope", "tags")
	}
	rel := fmt.Sprintf("api/v4/projects/%s/pipelines", id)
	if len(query) > 0 {
		rel += "?" + query.Encode()
	}
	pipelines, err := s.API.GLPage(ctx, rel, page, limit, refresh)
	if err != nil {
		return nil, err
	}
	items := make([]any, 0, len(pipelines.Items))
	incomplete := pipelines.InvalidItems > 0
	for _, row := range pipelines.Items {
		tag, tagKnown := row["tag"].(bool)
		if intFrom(row["id"]) <= 0 || api.Str(row["ref"]) == "" || api.Str(row["status"]) == "" ||
			(ref != "" && row["ref"] != ref) || (status != "" && row["status"] != status) ||
			(tagKnown && ((refType == "branch" && tag) || (refType == "tag" && !tag))) {
			incomplete = true
			continue
		}
		item := api.Pick(row, "id", "status", "ref", "sha", "web_url")
		item["tag"] = nil
		if tagKnown {
			item["tag"] = tag
		}
		item["created_at"] = row["created_at"]
		items = append(items, item)
	}
	errors := []api.Failure{}
	reason := ""
	if incomplete {
		reason = "invalid_pipeline_list"
		errors = append(errors, errMap("pipelines", fmt.Errorf("GitLab returned incomplete or inconsistent pipeline entries")))
	}
	result := map[string]any{"project": id, "ref": nilIfEmpty(ref), "refType": refType, "items": items, "nextPage": nullableInt(pipelines.Next), "errors": errors}
	setCompleteness(result, reason)
	return result, nil
}

func (s *Service) Pipeline(ctx context.Context, project string, pipelineID, page, limit int, refresh bool) (any, error) {
	id, err := s.API.Project(ctx, project)
	if err != nil {
		return nil, err
	}
	base := fmt.Sprintf("api/v4/projects/%s/pipelines/%d", id, pipelineID)
	data, err := doc(ctx, s.API.Gitlab, base, refresh)
	if err != nil {
		return nil, err
	}
	if intFrom(data["id"]) != pipelineID || api.Str(data["status"]) == "" || api.Str(data["ref"]) == "" {
		return nil, fmt.Errorf("GitLab returned incomplete pipeline details")
	}
	p, failure := safeSection("jobs", func() (api.Page, error) {
		return s.API.GLPage(ctx, base+"/jobs", page, limit, refresh)
	})
	jobs := make([]any, 0, len(p.Items))
	errors := failures(failure)
	reason := ""
	if failure != nil {
		reason = "api_error"
	} else if p.InvalidItems > 0 {
		reason = "invalid_job_list"
	}
	for _, row := range p.Items {
		if intFrom(row["id"]) <= 0 || api.Str(row["name"]) == "" || api.Str(row["status"]) == "" {
			reason = "invalid_job_list"
			continue
		}
		job := api.Pick(row, "id", "name", "stage", "status", "allow_failure", "duration", "web_url", "artifacts_expire_at")
		if archive := api.Map(row["artifacts_file"]); len(archive) > 0 {
			job["artifacts_file"] = api.Pick(archive, "filename", "size")
		}
		jobs = append(jobs, job)
	}
	if reason == "invalid_job_list" {
		errors = append(errors, errMap("jobs", fmt.Errorf("GitLab returned incomplete job entries")))
	}
	result := map[string]any{
		"project": id, "pipeline": api.Pick(data, "id", "ref", "tag", "sha", "status", "web_url", "created_at", "updated_at", "started_at", "finished_at", "committed_at", "duration"),
		"jobs": jobs, "nextJobsPage": nullableInt(p.Next), "jobsComplete": reason == "" && page == 1 && p.Next == 0, "errors": errors,
	}
	setCompleteness(result, reason)
	return result, nil
}
