package main

func outputSchema(name string) map[string]any {
	schema := map[string]any{"type": "object"}
	properties := map[string]any{}
	add := func(kind string, names ...string) {
		for _, name := range names {
			properties[name] = map[string]any{"type": kind}
		}
	}
	nullable := func(kind string, names ...string) {
		for _, name := range names {
			properties[name] = map[string]any{"type": []string{kind, "null"}}
		}
	}
	require := func(names ...string) { schema["required"] = names }
	pipeline := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":     map[string]any{"type": "integer"},
			"ref":    map[string]any{"type": "string"},
			"status": map[string]any{"type": "string"},
			"tag":    map[string]any{"type": []string{"boolean", "null"}},
		},
		"required": []string{"id", "ref", "status"},
	}
	switch name {
	case "list_pipelines":
		add("string", "project", "refType")
		add("array", "errors")
		add("boolean", "complete", "partial")
		nullable("string", "ref", "incompleteReason")
		nullable("integer", "nextPage")
		properties["items"] = map[string]any{"type": "array", "items": pipeline}
		require("project", "ref", "refType", "items", "nextPage", "complete", "partial", "errors")
	case "get_pipeline":
		add("string", "project")
		add("array", "errors")
		properties["pipeline"] = pipeline
		properties["jobs"] = map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":     map[string]any{"type": "integer"},
					"name":   map[string]any{"type": "string"},
					"status": map[string]any{"type": "string"},
					"artifacts_file": map[string]any{"type": "object", "properties": map[string]any{
						"filename": map[string]any{"type": []string{"string", "null"}},
						"size":     map[string]any{"type": []string{"integer", "null"}},
					}},
				},
				"required": []string{"id", "name", "status"},
			},
		}
		add("boolean", "jobsComplete", "complete", "partial")
		nullable("integer", "nextJobsPage")
		nullable("string", "incompleteReason")
		require("project", "pipeline", "jobs", "nextJobsPage", "jobsComplete", "complete", "partial", "errors")
	case "get_pipeline_jobs":
		add("array", "jobs")
		nullable("integer", "nextPage")
	case "get_job_trace":
		add("string", "view", "trace")
		add("boolean", "traceTruncated", "logMayChange")
		add("integer", "jobId", "offset", "totalLength", "lineCount", "matchingLines")
		nullable("integer", "nextOffset")
		require("jobId", "view", "traceTruncated", "logMayChange")
	case "get_mr_review":
		add("array", "items", "errors")
		add("boolean", "scanComplete", "complete", "partial")
		nullable("integer", "nextOffset", "unresolvedCount", "resolvedCount")
		nullable("string", "snapshotToken", "incompleteReason")
		require("items", "errors", "scanComplete", "partial", "nextOffset", "snapshotToken")
	case "download_job_artifact":
		add("string", "savedPath", "fileName", "sha256", "status")
		add("integer", "sizeBytes")
		require("savedPath", "fileName", "sha256", "status", "sizeBytes")
	case "get_issue_attachment":
		add("boolean", "readable", "truncated")
		add("integer", "offset", "totalLength")
		add("string", "text")
		nullable("integer", "nextOffset")
		require("readable")
	case "get_issue":
		add("array", "journals", "attachments", "relations", "children")
		add("integer", "journalCount")
		nullable("integer", "journalOffset", "nextJournalOffset")
	case "get_merge_request":
		add("array", "discussions", "commits", "changed_files", "errors")
		add("boolean", "partial", "complete")
		nullable("integer", "nextDiscussionPage", "nextCommitsPage")
	case "get_mr_discussion":
		add("boolean", "found", "partial")
		add("array", "errors")
		nullable("object", "discussion")
	case "find_related_merge_requests":
		add("array", "matches", "errors")
		add("boolean", "searchComplete", "complete", "partial")
		nullable("string", "incompleteReason")
	case "get_merge_request_diff", "get_commit_diff", "compare_commits":
		add("string", "diff")
		add("boolean", "complete", "partial")
		add("integer", "offset", "totalLength")
		nullable("integer", "nextOffset")
		nullable("string", "incompleteReason")
	}
	if len(properties) > 0 {
		schema["properties"] = properties
	}
	return schema
}
