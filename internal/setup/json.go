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
	"strings"
	"time"
)

const testedPiVersion = "1.8.0"
const testedOpenCodeVersion = "opencode v2.4.5"

// jsonAdapter registers the server in a JSON configuration. The verified
// harness CLI writes a staged copy for the operations it offers. OpenCode
// 2.4.5 has no remove command, so setup removes the managed member itself and
// leaves every other byte of the file unchanged.
type jsonAdapter struct {
	member    []string // keys from the document root to the table holding server entries
	loose     bool     // comments and trailing commas are accepted when reading
	cliRemove bool
	global    bool // the add command writes the user configuration only with this flag
	version   string
	homeEnv   string   // environment variable that relocates the harness configuration
	file      []string // configuration file relative to the directory named by homeEnv
}

var jsonAdapters = map[string]jsonAdapter{
	"pi": {
		member: []string{"mcpServers"}, cliRemove: true, version: testedPiVersion,
		homeEnv: "PI_CODING_AGENT_DIR", file: []string{"mcp.json"},
	},
	"opencode": {
		member: []string{"mcp", "servers"}, loose: true, global: true, version: testedOpenCodeVersion,
		homeEnv: "XDG_CONFIG_HOME", file: []string{"opencode", "opencode.json"},
	},
}

func readConfigFile(path string) (snapshot, error) {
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
	return snapshot{data: data, info: info}, nil
}

func (a jsonAdapter) load(path string) (snapshot, error) {
	state, err := readConfigFile(path)
	if err != nil || state.info == nil {
		return state, err
	}
	document, informal, ok := parseJSON(state.data, a.loose)
	if !ok {
		return snapshot{}, fmt.Errorf("configuration is not readable JSON")
	}
	var entry any
	if table, ok := tableAt(document, a.member); ok {
		entry = table[serverName]
	}
	return snapshot{data: state.data, info: state.info, entry: entry, informal: informal}, nil
}

// parseJSON decodes a JSON document. The second result reports comments or
// trailing commas, which only some harnesses accept.
func parseJSON(data []byte, loose bool) (map[string]any, bool, bool) {
	decode := func(data []byte) (map[string]any, bool) {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		document := map[string]any{}
		if err := decoder.Decode(&document); err != nil {
			return nil, false
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			return nil, false
		}
		return document, true
	}
	if document, ok := decode(data); ok {
		return document, false, true
	}
	if !loose {
		return nil, false, false
	}
	document, ok := decode(stripJSONC(data))
	return document, true, ok
}

func tableAt(document map[string]any, path []string) (map[string]any, bool) {
	for _, key := range path {
		next, ok := document[key].(map[string]any)
		if !ok {
			return nil, false
		}
		document = next
	}
	return document, true
}

func (a jsonAdapter) owned(m manager, value any) (matches, exists bool) {
	entry, ok := value.(map[string]any)
	if !ok {
		return false, value != nil
	}
	for key := range entry {
		if key != "command" && key != "args" && key != "type" {
			return false, true
		}
	}
	if len(a.member) == 2 { // OpenCode stores the whole command line
		command, ok := entry["command"].([]any)
		return ok && entry["type"] == "local" && equalStrings(command, m.argv()), true
	}
	command, _ := entry["command"].(string)
	if !equalPath(command, m.binary) {
		return false, true
	}
	args, _ := entry["args"].([]any)
	return equalStrings(args, m.argv()[1:]), true
}

func equalStrings(values []any, expected []string) bool {
	if len(values) != len(expected) {
		return false
	}
	for i, value := range values {
		s, ok := value.(string)
		if !ok || s != expected[i] {
			return false
		}
	}
	return true
}

// withoutManaged returns the parsed document with the managed entry removed.
// Tables left empty on the way are removed as well, because a CLI that creates
// them keeps them after a later removal.
func (a jsonAdapter) withoutManaged(document map[string]any) map[string]any {
	var tables []map[string]any
	current := document
	for _, key := range a.member {
		tables = append(tables, current)
		next, ok := current[key].(map[string]any)
		if !ok {
			return document
		}
		current = next
	}
	delete(current, serverName)
	for i := len(tables) - 1; i >= 0; i-- {
		if len(current) > 0 {
			break
		}
		parent := tables[i]
		delete(parent, a.member[i])
		current = parent
	}
	return document
}

func (a jsonAdapter) sameNeighbors(before, after []byte) bool {
	first, _, ok := parseJSON(before, a.loose)
	if !ok {
		return false
	}
	second, _, ok := parseJSON(after, a.loose)
	if !ok {
		return false
	}
	return reflect.DeepEqual(a.withoutManaged(first), a.withoutManaged(second))
}

func (a jsonAdapter) apply(ctx context.Context, m manager, t target, before snapshot, remove bool) error {
	if before.informal {
		return fmt.Errorf("comments or trailing commas in %q require editing %s manually", t.config, serverName)
	}
	if remove && !a.cliRemove {
		return a.edit(t, before)
	}
	staging, err := os.MkdirTemp("", "redmine-gitlab-mcp-"+t.id+"-")
	if err != nil {
		return fmt.Errorf("could not create isolated configuration")
	}
	defer os.RemoveAll(staging)
	if err := protectStage(staging); err != nil {
		return fmt.Errorf("could not secure isolated configuration")
	}
	home := filepath.Join(staging, "home")
	staged := filepath.Join(append([]string{staging}, a.file...)...)
	if len(a.member) == 2 {
		// The harness writes opencode.jsonc when that file exists.
		staged = filepath.Join(filepath.Dir(staged), filepath.Base(t.config))
	}
	if err := os.MkdirAll(filepath.Dir(staged), 0700); err != nil {
		return fmt.Errorf("could not create isolated configuration")
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		return fmt.Errorf("could not create isolated configuration")
	}
	if before.info != nil {
		if err := os.WriteFile(staged, before.data, 0600); err != nil {
			return fmt.Errorf("could not stage the existing configuration")
		}
	}
	version, err := a.command(ctx, t, staging, home, "--version")
	if err != nil || strings.TrimSpace(string(version)) != a.version {
		return fmt.Errorf("%s version is unavailable or unverified", t.id)
	}
	arguments := []string{"mcp", "remove", serverName}
	if !remove {
		arguments = []string{"mcp", "add"}
		if a.global {
			arguments = append(arguments, "--global")
		}
		arguments = append(append(arguments, serverName, "--"), m.argv()...)
	}
	if _, err := a.command(ctx, t, staging, home, arguments...); err != nil {
		return fmt.Errorf("%s rejected the staged %s command", t.id, arguments[1])
	}
	after, err := a.load(staged)
	if err != nil || after.info == nil {
		return fmt.Errorf("%s did not produce a readable staged configuration", t.id)
	}
	if match, exists := m.ownedFor(t.id, after.entry); (remove && exists) || (!remove && !match) {
		return fmt.Errorf("the staged registration did not match the plan")
	}
	if !a.sameNeighbors(before.data, after.data) {
		return fmt.Errorf("%s would change other settings; original file preserved", t.id)
	}
	return publishSnapshot(t.config, before, after.data, a.load)
}

// edit removes the managed member without a harness CLI. Comments and
// trailing commas make the position of a member ambiguous, so such files stay
// untouched and need manual removal.
func (a jsonAdapter) edit(t target, before snapshot) error {
	next, ok := deleteJSONEntry(before.data, append(append([]string{}, a.member...), serverName)...)
	if !ok {
		return fmt.Errorf("the entry uses a JSON shape that requires manual removal")
	}
	after, _, valid := parseJSON(next, false)
	if !valid {
		return fmt.Errorf("the entry uses a JSON shape that requires manual removal")
	}
	if table, ok := tableAt(after, a.member); ok {
		if _, exists := table[serverName]; exists {
			return fmt.Errorf("the entry uses a JSON shape that requires manual removal")
		}
	}
	first, _, _ := parseJSON(before.data, false)
	if !reflect.DeepEqual(a.withoutManaged(first), after) {
		return fmt.Errorf("removal would change other settings; original file preserved")
	}
	return publishSnapshot(t.config, before, next, a.load)
}

func (a jsonAdapter) command(ctx context.Context, t target, staging, home string, args ...string) ([]byte, error) {
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, t.executable, args...)
	// Use a clean working directory so the command does not load project settings.
	cmd.Dir = staging
	cmd.Env = a.environment(staging, home)
	output := &boundedOutput{limit: configLimit}
	cmd.Stdout = output
	err := cmd.Run()
	return output.data, err
}

func (a jsonAdapter) environment(staging, home string) []string {
	prefixes := []string{"OPENCODE_", "XDG_"}
	if a.homeEnv != "XDG_CONFIG_HOME" {
		prefixes = []string{"PI_"}
	}
	result := make([]string, 0, len(os.Environ()))
	for _, item := range withoutSecrets(os.Environ(), "CODEX_HOME", "CODEX_THREAD_ID", "HOME", "USERPROFILE", a.homeEnv) {
		key, _, _ := strings.Cut(item, "=")
		kept := true
		for _, prefix := range prefixes {
			if strings.HasPrefix(strings.ToUpper(key), prefix) {
				kept = false
			}
		}
		if kept {
			result = append(result, item)
		}
	}
	result = append(result, "HOME="+home, "USERPROFILE="+home)
	if a.homeEnv == "XDG_CONFIG_HOME" {
		result = append(result,
			"XDG_CONFIG_HOME="+staging,
			"XDG_DATA_HOME="+filepath.Join(staging, "data"),
			"XDG_CACHE_HOME="+filepath.Join(staging, "cache"),
			"XDG_STATE_HOME="+filepath.Join(staging, "state"))
	} else {
		result = append(result, a.homeEnv+"="+staging)
	}
	return result
}
