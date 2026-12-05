package projectcontext

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"redmine-gitlab-mcp/internal/api"
)

var traceANSI = regexp.MustCompile("\\x1b(?:\\[[0-?]*[ -/]*[@-~]|\\][^\\x07\\x1b]*(?:\\x07|\\x1b\\\\))")
var traceError = regexp.MustCompile(`(?i)\b(error|fatal|fail(?:ed|ure)?|panic|exception)\b`)

func (s *Service) ProjectJobTrace(ctx context.Context, project, reference string, id, offset int, view string, refresh bool) (any, error) {
	project, err := s.mrProject(ctx, project, reference)
	if err != nil {
		return nil, err
	}
	base := fmt.Sprintf("api/v4/projects/%s/jobs/%d", project, id)
	var status string
	if reference == "" || view != "full" {
		meta, _ := doc(ctx, s.API.Gitlab, base, true)
		status = api.Str(meta["status"])
	}
	terminal := status == "success" || status == "failed" || status == "canceled" || status == "skipped"
	data, truncated, err := s.API.Gitlab.BytesPrefix(ctx, base+"/trace", 16*1024*1024, terminal, refresh)
	if err != nil {
		return nil, err
	}
	if truncated && !utf8.Valid(data[len(data)-min(4, len(data)):]) {
		// Avoid rendering a partial UTF-8 code point at the byte limit.
		for i := len(data) - 1; i >= max(0, len(data)-3); i-- {
			if utf8.RuneStart(data[i]) {
				if !utf8.FullRune(data[i:]) {
					data = data[:i]
				}
				break
			}
		}
	}
	res := map[string]any{"reference": reference, "project": project, "jobId": id, "view": view,
		"traceTruncated": truncated, "logMayChange": !terminal}
	trace := s.redact(string(data))
	if view == "full" {
		part, err := Slice(trace, offset, LogChunk)
		if err != nil {
			return nil, err
		}
		res["offset"], res["totalLength"], res["nextOffset"], res["trace"] = part["offset"], part["totalLength"], part["nextOffset"], part["text"]
		return res, nil
	}
	normalized := s.redact(traceANSI.ReplaceAllString(strings.ReplaceAll(trace, "\r\n", "\n"), ""))
	lines := strings.Split(strings.TrimSuffix(normalized, "\n"), "\n")
	if normalized == "" {
		lines = nil
	}
	matches := 0
	var selected []string
	switch view {
	case "tail":
		selected = lines[max(0, len(lines)-200):]
		if truncated {
			res["note"] = "Tail of the available prefix. The end of the job trace is unavailable."
		}
	case "errors", "summary":
		last := -1
		for i, line := range lines {
			if !traceError.MatchString(line) {
				continue
			}
			matches++
			if view == "errors" && len(selected) < 200 {
				start := max(i-1, last+1)
				end := min(i+2, len(lines))
				selected = append(selected, lines[start:end]...)
				last = end - 1
			}
		}
		res["matchingLines"] = matches
		res["note"] = "Error matching is heuristic."
	}
	res["lineCount"] = len(lines)
	res["status"] = nilIfEmpty(status)
	if view != "summary" {
		text := []rune(strings.Join(selected, "\n"))
		start := 0
		if view == "tail" {
			start = max(0, len(text)-LogChunk)
		}
		res["trace"] = string(text[start:min(len(text), start+LogChunk)])
		res["viewTruncated"] = len(text) > LogChunk || (view == "errors" && len(selected) >= 200)
	}
	return res, nil
}
