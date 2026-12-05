package main

func outputSchema(name string) map[string]any {
	schema := map[string]any{"type": "object"}
	properties := map[string]any{}
	add := func(kind string, names ...string) {
		for _, name := range names {
			properties[name] = map[string]any{"type": kind}
		}
	}
	switch name {
	case "list_pipelines":
		add("array", "items", "errors")
		add("boolean", "partial")
	case "get_pipeline":
		add("object", "pipeline")
		add("array", "jobs", "errors")
		add("boolean", "jobsComplete", "partial")
	case "get_pipeline_jobs":
		add("array", "jobs")
	case "get_job_trace":
		add("string", "view", "trace")
		add("boolean", "traceTruncated", "logMayChange")
	case "get_mr_review":
		add("array", "items", "errors")
		add("boolean", "scanComplete", "partial")
	case "download_job_artifact":
		add("string", "savedPath", "fileName", "sha256", "status")
		add("integer", "sizeBytes")
	case "get_issue_attachment":
		add("boolean", "readable", "truncated")
		add("integer", "offset", "totalLength")
		add("string", "text")
	}
	if len(properties) > 0 {
		schema["properties"] = properties
	}
	return schema
}
