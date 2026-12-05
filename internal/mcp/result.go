package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
)

func (s *Server) redactResult(result any) (any, error) {
	if s.Redact == nil {
		return result, nil
	}
	data, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var visit func(any) any
	visit = func(value any) any {
		switch v := value.(type) {
		case string:
			return s.Redact(v)
		case map[string]any:
			for key, item := range v {
				v[key] = visit(item)
			}
		case []any:
			for i, item := range v {
				v[i] = visit(item)
			}
		}
		return value
	}
	return visit(value), nil
}

type ToolError struct {
	Code             string         `json:"code"`
	Message          string         `json:"message"`
	Retryable        bool           `json:"retryable"`
	Partial          bool           `json:"partial"`
	IncompleteReason any            `json:"incompleteReason"`
	SuggestedAction  string         `json:"suggestedAction"`
	Details          map[string]any `json:"details"`
}

func (e *ToolError) Error() string { return e.Message }

func toolErrorResult(err error) map[string]any {
	var problem *ToolError
	if !errors.As(err, &problem) {
		problem = &ToolError{Code: "operation_failed", Message: err.Error(), SuggestedAction: "Check the tool arguments and remote availability."}
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			problem.Code, problem.Retryable = "deadline_exceeded", true
			problem.SuggestedAction = "Retry with a narrower request."
		case errors.Is(err, context.Canceled):
			problem.Code = "cancelled"
			problem.SuggestedAction = "Start a new request if the result is still needed."
		}
	}
	return map[string]any{
		"isError": true,
		"error":   problem,
		"content": []any{map[string]any{"type": "text", "text": problem.Message}},
	}
}
