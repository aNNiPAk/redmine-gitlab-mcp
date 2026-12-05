package projectcontext

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"redmine-gitlab-mcp/internal/api"
)

var ErrSnapshotChanged = errors.New("snapshot changed; restart from the first page")
var ErrSnapshotUnavailable = errors.New("snapshot unavailable; the current version could not be verified")

func reviewSnapshot(project string, iid int, head any, discussions []map[string]any, includeResolved bool) string {
	rows := make([]any, 0, len(discussions))
	for _, discussion := range discussions {
		notes := []any{}
		for _, note := range api.Objects(discussion["notes"]) {
			notes = append(notes, api.Pick(note, "id", "updated_at", "resolvable", "resolved", "system"))
		}
		rows = append(rows, []any{discussion["id"], notes})
	}
	// Keep API order because offsets are relative to that order.
	data, _ := json.Marshal([]any{project, iid, head, includeResolved, rows})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
