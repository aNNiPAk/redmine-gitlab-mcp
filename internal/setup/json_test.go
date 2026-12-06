package setup

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDeleteJSONEntryKeepsOtherBytes(t *testing.T) {
	const entry = `"redmine-gitlab-mcp": {"command": ["a", 2]}`
	cases := map[string]struct{ document, want string }{
		"only member": {
			`{"mcp": {"servers": {` + entry + `}}}`,
			`{"mcp": {"servers": {}}}`,
		},
		"first member": {
			"{\n  \"mcp\": {\n    \"servers\": {\n      " + entry + ",\n      \"next\": 1\n    }\n  }\n}\n",
			"{\n  \"mcp\": {\n    \"servers\": {\n      \"next\": 1\n    }\n  }\n}\n",
		},
		"middle member": {
			`{"a": 1, "mcp": {"servers": {"first": 1, ` + entry + `, "last": [true]}}, "z": null}`,
			`{"a": 1, "mcp": {"servers": {"first": 1, "last": [true]}}, "z": null}`,
		},
		"last member": {
			`{"a": 1,"mcp":{"other":{},"servers":{"first":"x,y",` + entry + `}}}`,
			`{"a": 1,"mcp":{"other":{},"servers":{"first":"x,y"}}}`,
		},
		"string values with delimiters": {
			`{"mcp": {"servers": {"first": "},//: ", ` + entry + `}}}`,
			`{"mcp": {"servers": {"first": "},//: "}}}`,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got, ok := deleteJSONEntry([]byte(c.document), "mcp", "servers", serverName)
			if !ok || string(got) != c.want {
				t.Fatalf("ok=%v\ngot:  %s\nwant: %s", ok, got, c.want)
			}
			var document map[string]any
			if err := json.Unmarshal(got, &document); err != nil {
				t.Fatalf("result is not JSON: %v", err)
			}
		})
	}
	for name, document := range map[string]string{
		"absent":          `{"mcp": {"servers": {}}}`,
		"other table":     `{"other": {` + entry + `}}`,
		"duplicate key":   `{"mcp": {"servers": {}, "servers": {` + entry + `}}}`,
		"comment":         "{\n// note\n\"mcp\": {\"servers\": {" + entry + "}}}",
		"trailing data":   `{"mcp": {"servers": {` + entry + `}}} []`,
		"not an object":   `[` + entry + `]`,
		"truncated value": `{"mcp": {"servers": {` + entry,
	} {
		if got, ok := deleteJSONEntry([]byte(document), "mcp", "servers", serverName); ok {
			t.Errorf("%s: accepted %q as %q", name, document, got)
		}
	}
}

func TestStripJSONC(t *testing.T) {
	const source = "{\n  // comment with \"quotes\" and , ] }\n  \"url\": \"http://x//y\", /* block\n */ \"list\": [1, 2,],\n}"
	want := "{\n  \n  \"url\": \"http://x//y\", \n \"list\": [1, 2]\n}"
	if got := string(stripJSONC([]byte(source))); got != want {
		t.Fatalf("got:  %q\nwant: %q", got, want)
	}
	var document map[string]any
	if err := json.Unmarshal(stripJSONC([]byte(source)), &document); err != nil {
		t.Fatal(err)
	}
	if _, informal, ok := parseJSON([]byte(source), true); !ok || !informal {
		t.Fatal("JSONC was not recognized as a loose document")
	}
	if _, _, ok := parseJSON([]byte(source), false); ok {
		t.Fatal("strict parsing accepted JSONC")
	}
}

func jsonFixture(t *testing.T, path, document string) []byte {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	original := []byte(document)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	return original
}

func TestPiSetupLifecycle(t *testing.T) {
	binary, config, _ := setupFixture(t)
	path := filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "mcp.json")
	original := jsonFixture(t, path, `{"otherTop": {"a": 1, "big": 1.5}, "mcpServers": {"neighbor": {"command": "other", "args": ["--one"]}}}`)
	entry := func() map[string]any {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		document, _, ok := parseJSON(data, false)
		if !ok {
			t.Fatalf("Pi configuration is not strict JSON: %s", data)
		}
		table, _ := tableAt(document, jsonAdapters["pi"].member)
		return table
	}
	out, err := runSetup(t, binary, config, "", "--client", "pi", "--dry-run")
	if err != nil || !strings.Contains(out, "pi: add redmine-gitlab-mcp") || !bytes.Equal(original, readFile(t, path)) {
		t.Fatalf("dry run: %v, %s", err, out)
	}
	out, err = runSetup(t, binary, config, "", "--client", "pi", "--yes")
	first := readFile(t, path)
	if match, _ := (manager{binary: binary, config: config}).ownedFor("pi", entry()[serverName]); err != nil || !match {
		t.Fatalf("registration did not match: %v, %s", err, out)
	}
	// The CLI rewrites the file, so other settings are compared by value.
	document, _, _ := parseJSON(first, false)
	before, _, _ := parseJSON(original, false)
	if !jsonAdapters["pi"].sameNeighbors(original, first) || !reflect.DeepEqual(document["otherTop"], before["otherTop"]) {
		t.Fatal("Pi registration changed neighboring settings")
	}
	out, err = runSetup(t, binary, config, "", "--client", "pi", "--yes")
	if err != nil || !strings.Contains(out, "already present") || !bytes.Equal(first, readFile(t, path)) {
		t.Fatalf("repeated setup was not idempotent: %v, %s", err, out)
	}
	out, err = runSetup(t, binary, config, "", "--uninstall-client", "pi", "--yes")
	if err != nil || entry()[serverName] != nil || !jsonAdapters["pi"].sameNeighbors(original, readFile(t, path)) {
		t.Fatalf("uninstall: %v, %s", err, out)
	}
	out, err = runSetup(t, binary, config, "", "--uninstall-client", "pi", "--yes")
	if err != nil || !strings.Contains(out, "already absent") {
		t.Fatalf("repeated uninstall: %v, %s", err, out)
	}
	conflict := []byte(`{"mcpServers": {"redmine-gitlab-mcp": {"command": "somebody-else"}}}`)
	if err := os.WriteFile(path, conflict, 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--client", "pi", "--yes"}, {"--uninstall-client", "pi", "--yes"}} {
		out, err := runSetup(t, binary, config, "", args...)
		if err == nil || !bytes.Equal(conflict, readFile(t, path)) || !strings.Contains(out, "conflicts") {
			t.Fatalf("conflicting registration was not protected: %v, %s", err, out)
		}
	}
}

func TestPiSetupRefusesWhenCLIChangesNeighborValues(t *testing.T) {
	binary, config, _ := setupFixture(t)
	path := filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "mcp.json")
	// The Pi CLI decodes JSON as JavaScript numbers and loses precision here.
	original := jsonFixture(t, path, `{"otherTop": {"big": 12345678901234567890}}`)
	out, err := runSetup(t, binary, config, "", "--client", "pi", "--yes")
	if err == nil || !bytes.Equal(original, readFile(t, path)) || !strings.Contains(out, "would change other settings") {
		t.Fatalf("imprecise rewrite was published: %v, %s", err, out)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestOpenCodeSetupLifecycle(t *testing.T) {
	binary, config, _ := setupFixture(t)
	directory := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "opencode")
	path := filepath.Join(directory, "opencode.json")
	const neighbor = "    \"neighbor\": { \"type\": \"local\", \"command\": [\"other\", \"--one\"], \"enabled\": false }\n"
	original := jsonFixture(t, path, "{\n  \"otherTop\": {\"a\": 1},\n  \"mcp\": {\n    \"servers\": {\n"+neighbor+"    }\n  }\n}\n")
	out, err := runSetup(t, binary, config, "", "--client", "opencode", "--dry-run")
	if err != nil || !strings.Contains(out, "opencode: add redmine-gitlab-mcp") || !bytes.Equal(original, readFile(t, path)) {
		t.Fatalf("dry run: %v, %s", err, out)
	}
	out, err = runSetup(t, binary, config, "", "--client", "opencode", "--yes")
	added := readFile(t, path)
	if match, _ := (manager{binary: binary, config: config}).ownedFor("opencode", entryAt(t, added, "mcp", "servers")[serverName]); err != nil || !match {
		t.Fatalf("registration did not match: %v, %s", err, out)
	}
	if !bytes.Contains(added, []byte(neighbor)) || !bytes.Contains(added, []byte("\"otherTop\": {\"a\": 1}")) {
		t.Fatalf("OpenCode registration changed neighboring bytes:\n%s", added)
	}
	out, err = runSetup(t, binary, config, "", "--client", "opencode", "--yes")
	if err != nil || !strings.Contains(out, "already present") || !bytes.Equal(added, readFile(t, path)) {
		t.Fatalf("repeated setup was not idempotent: %v, %s", err, out)
	}
	// OpenCode 2.4.5 cannot remove through its CLI, and removal needs none.
	if err := os.Remove(filepath.Join(filepath.Dir(binary), "opencode"+filepath.Ext(binary))); err != nil {
		t.Fatal(err)
	}
	out, err = runSetup(t, binary, config, "", "--uninstall-client", "opencode", "--yes")
	if err != nil || entryAt(t, readFile(t, path), "mcp", "servers")[serverName] != nil {
		t.Fatalf("uninstall: %v, %s", err, out)
	}
	if !jsonAdapters["opencode"].sameNeighbors(original, readFile(t, path)) {
		t.Fatal("uninstall changed neighboring settings")
	}
}

func entryAt(t *testing.T, data []byte, path ...string) map[string]any {
	t.Helper()
	document, _, ok := parseJSON(data, true)
	if !ok {
		t.Fatalf("configuration is not JSON: %s", data)
	}
	table, found := tableAt(document, path)
	if !found {
		t.Fatalf("table %v is absent: %s", path, data)
	}
	return table
}

func TestOpenCodeJSONCNeedsManualRegistration(t *testing.T) {
	binary, config, _ := setupFixture(t)
	directory := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "opencode")
	path := filepath.Join(directory, "opencode.jsonc")
	jsonFixture(t, path, "{\n  // keep this comment\n  \"otherTop\": {\"a\": 1},\n}\n")
	if out, err := runSetup(t, binary, config, "", "--list-clients"); err != nil || !strings.Contains(out, pathEscaped(path)) || !strings.Contains(out, "opencode: registration absent") {
		t.Fatalf("JSONC discovery: %v, %s", err, out)
	}
	original := readFile(t, path)
	out, err := runSetup(t, binary, config, "", "--client", "opencode", "--yes")
	if err == nil || !bytes.Equal(original, readFile(t, path)) || !strings.Contains(out, "manually") {
		t.Fatalf("JSONC registration must preserve the file: %v, %s", err, out)
	}
}

func TestOpenCodeAmbiguousConfigurationNeedsManualSetup(t *testing.T) {
	binary, config, _ := setupFixture(t)
	directory := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "opencode")
	jsonFixture(t, filepath.Join(directory, "opencode.json"), "{\"mcp\": {\"servers\": {}}}\n")
	jsonFixture(t, filepath.Join(directory, "opencode.jsonc"), "{}\n")
	original := readFile(t, filepath.Join(directory, "opencode.json"))
	out, err := runSetup(t, binary, config, "", "--client", "opencode", "--yes")
	if err != nil || !strings.Contains(out, "both exist") || !bytes.Equal(original, readFile(t, filepath.Join(directory, "opencode.json"))) {
		t.Fatalf("ambiguous configuration was changed: %v, %s", err, out)
	}
}

func TestJSONHarnessSetupPreservesOriginalOnFailure(t *testing.T) {
	for _, harness := range []string{"pi", "opencode"} {
		for _, mode := range []string{"rewrite", "old-version", "cli-failure"} {
			t.Run(harness+"/"+mode, func(t *testing.T) {
				binary, config, _ := setupFixture(t)
				t.Setenv("SETUP_FIXTURE_"+strings.ToUpper(harness), mode)
				var path string
				if harness == "pi" {
					path = filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "mcp.json")
				} else {
					path = filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "opencode", "opencode.json")
				}
				original := jsonFixture(t, path, `{"otherTop": {"a": 1}}`)
				out, err := runSetup(t, binary, config, "", "--client", harness, "--yes")
				if err == nil || !bytes.Equal(original, readFile(t, path)) || !strings.Contains(out, "manual registration") {
					t.Fatalf("setup should fail without changing config: %v, %s", err, out)
				}
			})
		}
	}
}
