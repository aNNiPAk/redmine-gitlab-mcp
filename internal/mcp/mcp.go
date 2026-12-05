// Package mcp implements the stable, read-only subset of MCP over JSON-RPC 2.0
// stdio. It intentionally has no external runtime dependency.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
)

type Tool struct {
	Name, Description string
	Schema            map[string]any
	OutputSchema      map[string]any
	Annotations       map[string]any
	Timeout           time.Duration
	Handler           func(context.Context, map[string]any) (any, error)
}
type Server struct {
	Tools         []Tool
	Version       string
	MaxConcurrent int
	Redact        func(string) string
}

func decodeArguments(schema map[string]any, raw json.RawMessage) (map[string]any, error) {
	args := map[string]any{}
	if len(raw) != 0 {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&args); err != nil || args == nil {
			return nil, fmt.Errorf("arguments must be an object")
		}
	}
	return args, validateArguments(schema, args)
}

func validateArguments(schema, args map[string]any) error {
	required, _ := schema["required"].([]string)
	for _, name := range required {
		if _, ok := args[name]; !ok {
			return fmt.Errorf("missing argument %q", name)
		}
	}
	properties, _ := schema["properties"].(map[string]any)
	for name, value := range args {
		field, ok := properties[name].(map[string]any)
		if !ok {
			if schema["additionalProperties"] == false {
				return fmt.Errorf("unknown argument %q", name)
			}
			continue
		}
		switch field["type"] {
		case "string":
			if _, ok := value.(string); !ok {
				return fmt.Errorf("%s must be a string", name)
			}
		case "boolean":
			if _, ok := value.(bool); !ok {
				return fmt.Errorf("%s must be a boolean", name)
			}
		case "integer":
			number, ok := exactInteger(value)
			if !ok {
				return fmt.Errorf("%s must be an integer", name)
			}
			if minimum, ok := field["minimum"].(int); ok && number < minimum {
				return fmt.Errorf("%s must be at least %d", name, minimum)
			}
			if maximum, ok := field["maximum"].(int); ok && number > maximum {
				return fmt.Errorf("%s must be at most %d", name, maximum)
			}
			args[name] = number
		}
		if values, ok := field["enum"].([]string); ok {
			matched := false
			for _, allowed := range values {
				if value == allowed {
					matched = true
					break
				}
			}
			if !matched {
				return fmt.Errorf("%s must be one of %s", name, strings.Join(values, ", "))
			}
		}
	}
	return nil
}

func exactInteger(value any) (int, bool) {
	switch n := value.(type) {
	case int:
		return n, true
	case json.Number:
		raw := string(n)
		if v, err := strconv.Atoi(raw); err == nil {
			return v, true
		}
		// JSON Schema treats 1.0 and 1e0 as integers. Avoid float rounding,
		// and bound the work before parsing an untrusted exponent.
		if len(raw) > 128 || !strings.ContainsAny(raw, ".eE") {
			return 0, false
		}
		if i := strings.IndexAny(raw, "eE"); i >= 0 {
			exponent, err := strconv.Atoi(raw[i+1:])
			if err != nil || exponent < -128 || exponent > 128 {
				return 0, false
			}
		}
		r, ok := new(big.Rat).SetString(raw)
		if !ok || !r.IsInt() || !r.Num().IsInt64() {
			return 0, false
		}
		v := r.Num().Int64()
		return int(v), int64(int(v)) == v
	case float64:
		v := int(n)
		return v, n == float64(v)
	default:
		return 0, false
	}
}

func Schema(required []string, fields map[string]any) map[string]any {
	// Include additionalProperties:false so mistakes in tool arguments are visible.
	properties := map[string]any{}
	for k, v := range fields {
		properties[k] = v
	}
	obj := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		obj["required"] = required
	}
	return obj
}
func Field(kind, description string) map[string]any {
	return map[string]any{"type": kind, "description": description}
}
func Positive(name string, args map[string]any, def int, required bool) (int, error) {
	v, ok := args[name]
	if !ok {
		if required {
			return 0, fmt.Errorf("обязательный параметр: %s", name)
		}
		return def, nil
	}
	n, ok := exactInteger(v)
	if !ok || n <= 0 {
		return 0, fmt.Errorf("%s должен быть положительным целым числом", name)
	}
	return n, nil
}
func NonNegative(name string, args map[string]any, def int) (int, error) {
	v, ok := args[name]
	if !ok {
		return def, nil
	}
	n, ok := exactInteger(v)
	if !ok || n < 0 {
		return 0, fmt.Errorf("%s должен быть неотрицательным целым числом", name)
	}
	return n, nil
}
func String(name string, args map[string]any, required bool) (string, error) {
	v, ok := args[name]
	if !ok {
		if required {
			return "", fmt.Errorf("обязательный параметр: %s", name)
		}
		return "", nil
	}
	s, ok := v.(string)
	if !ok || (required && strings.TrimSpace(s) == "") {
		return "", fmt.Errorf("%s должен быть строкой", name)
	}
	return s, nil
}
func Bool(name string, args map[string]any, def bool) (bool, error) {
	v, ok := args[name]
	if !ok {
		return def, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("%s должен быть boolean", name)
	}
	return b, nil
}
func Mode(args map[string]any) (string, error) {
	s, e := String("mode", args, false)
	if e != nil {
		return "", e
	}
	if s == "" {
		return "summary", nil
	}
	if s != "summary" && s != "full" {
		return "", fmt.Errorf("mode должен быть summary или full")
	}
	return s, nil
}
