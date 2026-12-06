package setup

import (
	"bytes"
	"encoding/json"
	"io"
)

// deleteJSONEntry removes the member at path from strict JSON data together
// with its separating comma and leaves every other byte unchanged. It reports
// false when the document is not strict JSON, the member is absent or a key on
// the path is duplicated.
func deleteJSONEntry(data []byte, path ...string) ([]byte, bool) {
	cursor := &jsonCursor{dec: json.NewDecoder(bytes.NewReader(data))}
	token, ok := cursor.next()
	if !ok || token != json.Delim('{') {
		return nil, false
	}
	start, end, found := cursor.member(path)
	if !found {
		return nil, false
	}
	// The comma before a member already lies inside the removed range. Only
	// the first member of an object leaves its separating comma behind.
	previous := start - 1
	for previous >= 0 && jsonSpace(data[previous]) {
		previous--
	}
	next := end
	for next < len(data) && jsonSpace(data[next]) {
		next++
	}
	if previous >= 0 && data[previous] == '{' && next < len(data) && data[next] == ',' {
		end = next + 1
	}
	// The rest of the document must be complete: every closing delimiter
	// after the member has to be present, and nothing may follow the root.
	depth := len(path)
	for depth > 0 {
		token, err := cursor.dec.Token()
		if err != nil {
			return nil, false
		}
		if delim, is := token.(json.Delim); is {
			if delim == '}' || delim == ']' {
				depth--
			} else {
				depth++
			}
		}
	}
	if _, err := cursor.dec.Token(); err != io.EOF {
		return nil, false
	}
	return append(append([]byte(nil), data[:start]...), data[end:]...), true
}

type jsonCursor struct {
	dec  *json.Decoder
	prev int // input offset after the previous token
}

func (c *jsonCursor) next() (json.Token, bool) {
	token, err := c.dec.Token()
	if err != nil {
		return nil, false
	}
	c.prev = int(c.dec.InputOffset())
	return token, true
}

// value consumes one complete value and reports the offset after it.
func (c *jsonCursor) value() (int, bool) {
	depth := 0
	for {
		token, ok := c.next()
		if !ok {
			return 0, false
		}
		if delim, is := token.(json.Delim); is {
			switch delim {
			case '{', '[':
				depth++
			default:
				depth--
			}
			if depth == 0 {
				return c.prev, true
			}
			continue
		}
		if depth == 0 {
			return c.prev, true
		}
	}
}

// member locates the member path[0] inside an object whose opening brace the
// cursor has consumed. It returns the byte range from the end of the previous
// token to the end of the member value.
func (c *jsonCursor) member(path []string) (start, end int, found bool) {
	seen := map[string]bool{}
	for {
		before := c.prev
		token, ok := c.next()
		if !ok {
			return 0, 0, false
		}
		if _, closed := token.(json.Delim); closed {
			return 0, 0, false
		}
		key := token.(string)
		if seen[key] {
			return 0, 0, false
		}
		seen[key] = true
		if key != path[0] {
			if _, ok := c.value(); !ok {
				return 0, 0, false
			}
			continue
		}
		if len(path) == 1 {
			end, ok := c.value()
			return before, end, ok
		}
		if token, ok = c.next(); !ok || token != json.Delim('{') {
			return 0, 0, false
		}
		return c.member(path[1:])
	}
}

func jsonSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

// stripJSONC removes comments and trailing commas so that a JSONC document
// can be compared by value. Strings are copied without changes.
func stripJSONC(data []byte) []byte {
	out := make([]byte, 0, len(data))
	inString, escaped := false, false
	for i := 0; i < len(data); {
		c := data[i]
		if inString {
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			i++
			continue
		}
		switch c {
		case '"':
			inString = true
			out = append(out, c)
			i++
		case '/':
			if i+1 < len(data) && data[i+1] == '/' {
				for i < len(data) && data[i] != '\n' {
					i++
				}
			} else if i+1 < len(data) && data[i+1] == '*' {
				i += 2
				for i+1 < len(data) && !(data[i] == '*' && data[i+1] == '/') {
					if data[i] == '\n' {
						out = append(out, '\n')
					}
					i++
				}
				i += 2
			} else {
				out = append(out, c)
				i++
			}
		case ',':
			next := i + 1
			for next < len(data) && jsonSpace(data[next]) {
				next++
			}
			if next < len(data) && (data[next] == '}' || data[next] == ']') {
				i++
			} else {
				out = append(out, c)
				i++
			}
		default:
			out = append(out, c)
			i++
		}
	}
	return out
}
