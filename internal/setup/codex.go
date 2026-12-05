package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

const configLimit = 1024 * 1024
const testedCodexVersion = "codex-cli 0.172.0"

type snapshot struct {
	data  []byte
	info  os.FileInfo
	entry any
}

func loadSnapshot(path string) (snapshot, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return snapshot{}, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return snapshot{}, fmt.Errorf("configuration must be a readable regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return snapshot{}, fmt.Errorf("could not open configuration")
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return snapshot{}, fmt.Errorf("configuration changed while opening it")
	}
	data, err := io.ReadAll(io.LimitReader(file, configLimit+1))
	if err != nil || len(data) > configLimit {
		return snapshot{}, fmt.Errorf("could not read configuration within its size limit")
	}
	var document map[string]any
	if err := toml.Unmarshal(data, &document); err != nil {
		return snapshot{}, fmt.Errorf("configuration is not valid TOML")
	}
	var entry any
	if servers, ok := document["mcp_servers"]; ok {
		entries, ok := servers.(map[string]any)
		if !ok {
			return snapshot{}, fmt.Errorf("mcp_servers is not a table")
		}
		entry = entries[serverName]
	}
	return snapshot{data: data, info: info, entry: entry}, nil
}

func (m manager) argv() []string {
	return []string{m.binary, "--config", m.config}
}

func equalPath(a, b string) bool {
	if !filepath.IsAbs(a) || !filepath.IsAbs(b) {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func (m manager) owned(value any) (matches, exists bool) {
	if value == nil {
		return false, false
	}
	entry, ok := value.(map[string]any)
	if !ok {
		return false, true
	}
	for key := range entry {
		if key != "command" && key != "args" {
			return false, true
		}
	}
	command, ok := entry["command"].(string)
	if !ok || !equalPath(command, m.binary) {
		return false, true
	}
	if entry["args"] == nil {
		return equalPath(m.config, filepath.Join(filepath.Dir(m.binary), "config.local.json")), true
	}
	args, ok := entry["args"].([]any)
	if !ok {
		return false, true
	}
	if len(args) == 0 {
		return equalPath(m.config, filepath.Join(filepath.Dir(m.binary), "config.local.json")), true
	}
	return len(args) == 2 && args[0] == "--config" && equalPath(asString(args[1]), m.config), true
}

func asString(value any) string {
	s, _ := value.(string)
	return s
}

func (m manager) manual(t target) {
	args := m.argv()
	if t.id == "codex" {
		command, _ := json.Marshal(args[0])
		parameters, _ := json.Marshal(args[1:])
		// JSON string escaping and arrays also work for these TOML values.
		fmt.Fprintf(m.out, "%s: manual registration in %q\n", t.id, t.config)
		fmt.Fprintf(m.out, "[mcp_servers.%s]\ncommand = %s\nargs = %s\n", serverName, command, parameters)
		return
	}
	var entry any = map[string]any{"command": args[0], "args": args[1:]}
	key := "mcpServers"
	switch t.id {
	case "zed":
		key = "context_servers"
	case "vscode-local":
		key = "servers"
	case "opencode":
		key = "mcp"
		entry = map[string]any{"type": "local", "command": args}
	}
	data, _ := json.MarshalIndent(map[string]any{key: map[string]any{serverName: entry}}, "", "  ")
	if t.id == "opencode" {
		fmt.Fprintln(m.out, "opencode: manual example for v1; for v2 put the same server under mcp.servers.")
	} else if t.id == "vscode-local" {
		fmt.Fprintln(m.out, "vscode-local: manual registration in the project's .vscode/mcp.json (project scope)")
	} else {
		fmt.Fprintf(m.out, "%s: manual registration\n", t.id)
	}
	fmt.Fprintln(m.out, string(data))
}

func (m manager) applyCodex(ctx context.Context, t target, before snapshot, remove bool) error {
	if _, err := protectedTOML(before); err != nil {
		return err
	}
	staging, err := os.MkdirTemp("", "redmine-gitlab-mcp-codex-")
	if err != nil {
		return fmt.Errorf("could not create isolated configuration")
	}
	defer os.RemoveAll(staging)
	if err := protectStage(staging); err != nil {
		return fmt.Errorf("could not secure isolated configuration")
	}
	stagedPath := filepath.Join(staging, "config.toml")
	if before.info != nil {
		if err := os.WriteFile(stagedPath, before.data, 0600); err != nil {
			return fmt.Errorf("could not stage the existing configuration")
		}
	}
	version, err := codexCommand(ctx, t.executable, staging, "--version")
	if err != nil || strings.TrimSpace(string(version)) != testedCodexVersion {
		return fmt.Errorf("Codex version is unavailable or unverified")
	}
	arguments := []string{"mcp", "remove", serverName}
	if !remove {
		arguments = append([]string{"mcp", "add", serverName, "--"}, m.argv()...)
	}
	if _, err := codexCommand(ctx, t.executable, staging, arguments...); err != nil {
		return fmt.Errorf("Codex rejected the staged %s command", arguments[1])
	}
	after, err := loadSnapshot(stagedPath)
	if err != nil || after.info == nil {
		return fmt.Errorf("Codex did not produce a readable staged configuration")
	}
	if match, exists := m.owned(after.entry); (remove && exists) || (!remove && !match) {
		return fmt.Errorf("the staged registration did not match the plan")
	}
	prior, _ := protectedTOML(before)
	next, err := protectedTOML(after)
	if err != nil || !bytes.Equal(bytes.TrimRight(prior, "\r\n"), bytes.TrimRight(next, "\r\n")) {
		return fmt.Errorf("Codex would change neighboring TOML; original file preserved")
	}
	// Protect parsed values as well as neighboring bytes, including values
	// whose scope could change if a table header was inserted in the wrong place.
	if !sameNeighborValues(before.data, after.data) {
		return fmt.Errorf("Codex would change other settings; original file preserved")
	}
	return publishSnapshot(t.config, before, after.data)
}

func codexCommand(ctx context.Context, executable, staging string, args ...string) ([]byte, error) {
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, executable, args...)
	// Use a clean working directory so the command does not load project settings.
	cmd.Dir = staging
	cmd.Env = withoutSecrets(os.Environ(), "CODEX_HOME", "CODEX_THREAD_ID")
	cmd.Env = append(cmd.Env, "CODEX_HOME="+staging)
	output := &boundedOutput{limit: configLimit}
	cmd.Stdout = output
	err := cmd.Run()
	return output.data, err
}

func withoutSecrets(env []string, extra ...string) []string {
	filter := append([]string{"REDMINE_API_KEY", "GITLAB_TOKEN"}, extra...)
	result := make([]string, 0, len(env))
	for _, item := range env {
		key, _, _ := strings.Cut(item, "=")
		safe := true
		for _, omit := range filter {
			if strings.EqualFold(key, omit) {
				safe = false
				break
			}
		}
		if safe {
			result = append(result, item)
		}
	}
	return result
}

type boundedOutput struct {
	data  []byte
	limit int
}

func (w *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > w.limit-len(w.data) {
		return 0, fmt.Errorf("subprocess output exceeds limit")
	}
	w.data = append(w.data, p...)
	return len(p), nil
}

func protectedTOML(state snapshot) ([]byte, error) {
	if state.entry == nil {
		return state.data, nil
	}
	parser := unstable.Parser{KeepComments: true}
	parser.Reset(state.data)
	start, end := -1, len(state.data)
	for parser.NextExpression() {
		node := parser.Expression()
		if node.Kind != unstable.Table && node.Kind != unstable.ArrayTable {
			if start >= 0 && nodeContainsComment(node) {
				return nil, fmt.Errorf("managed table contains comments that require manual editing")
			}
			continue
		}
		keys := node.Key()
		var parts []string
		offset := 0
		for keys.Next() {
			k := keys.Node()
			if len(parts) == 0 {
				offset = int(k.Raw.Offset)
			}
			parts = append(parts, string(k.Data))
		}
		line := bytes.LastIndexByte(state.data[:offset], '\n') + 1
		if start >= 0 {
			end = line
			break
		}
		if node.Kind == unstable.Table && len(parts) == 2 && parts[0] == "mcp_servers" && parts[1] == serverName {
			if nodeContainsComment(node) {
				return nil, fmt.Errorf("managed table contains comments that require manual editing")
			}
			start = line
		}
	}
	if start < 0 || parser.Error() != nil {
		return nil, fmt.Errorf("managed entry uses a TOML shape that requires manual editing")
	}
	// The CLI can introduce a separator before the appended managed table.
	prefix := state.data[:start]
	if end < len(state.data) {
		return bytes.Join([][]byte{prefix, state.data[end:]}, nil), nil
	}
	return prefix, nil
}

func nodeContainsComment(node *unstable.Node) bool {
	for ; node != nil; node = node.Next() {
		if node.Kind == unstable.Comment || nodeContainsComment(node.Child()) {
			return true
		}
	}
	return false
}

func sameNeighborValues(a, b []byte) bool {
	withoutManaged := func(data []byte) map[string]any {
		document := map[string]any{}
		_ = toml.Unmarshal(data, &document) // already validated by loadSnapshot
		if entries, ok := document["mcp_servers"].(map[string]any); ok {
			delete(entries, serverName)
			if len(entries) == 0 {
				delete(document, "mcp_servers")
			}
		}
		return document
	}
	return reflect.DeepEqual(withoutManaged(a), withoutManaged(b))
}
