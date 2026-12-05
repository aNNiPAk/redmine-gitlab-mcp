package main

import (
	"context"

	projectcontext "redmine-gitlab-mcp/internal/context"
	"redmine-gitlab-mcp/internal/mcp"
)

func pipelineTools(s *projectcontext.Service) []mcp.Tool {
	return []mcp.Tool{
		tool("list_pipelines", "List GitLab project pipelines newest ID first. Use refType to distinguish branches from tags.", nil, map[string]any{
			"project": sField("GitLab project ID, path or alias"),
			"ref":     sField("Exact branch or tag name"),
			"refType": map[string]any{"type": "string", "enum": []string{"branch", "tag", "any"}, "default": "any"},
			"status":  map[string]any{"type": "string", "enum": []string{"running", "pending", "success", "failed", "canceled", "skipped"}},
			"page":    nField(1, "Page, default 1"),
			"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "default": 10},
			"refresh": bField("Bypass cache"),
		}, func(ctx context.Context, a map[string]any) (any, error) {
			project, _ := stringField("project", a, false)
			ref, _ := stringField("ref", a, false)
			refType, _ := stringField("refType", a, false)
			if refType == "" {
				refType = "any"
			}
			status, _ := stringField("status", a, false)
			page, _ := positive("page", a, 1, false)
			limit, _ := positive("limit", a, 10, false)
			refresh, _ := boolField("refresh", a, false)
			return s.ListPipelines(ctx, project, ref, refType, status, page, limit, refresh)
		}),
		tool("get_pipeline", "Read pipeline details and a page of jobs with artifact metadata.", []string{"pipelineId"}, map[string]any{
			"project":    sField("GitLab project ID, path or alias"),
			"pipelineId": nField(1, "Pipeline ID"),
			"jobsPage":   nField(1, "Jobs page, default 1"),
			"jobsLimit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 50},
			"refresh":    bField("Bypass cache"),
		}, func(ctx context.Context, a map[string]any) (any, error) {
			project, _ := stringField("project", a, false)
			id, _ := positive("pipelineId", a, 0, true)
			page, _ := positive("jobsPage", a, 1, false)
			limit, _ := positive("jobsLimit", a, 50, false)
			refresh, _ := boolField("refresh", a, false)
			return s.Pipeline(ctx, project, id, page, limit, refresh)
		}),
	}
}
