package setup

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func TestMain(m *testing.M) {
	if os.Getenv("SETUP_FIXTURE_CODEX") != "" && len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version":
			if os.Getenv("SETUP_FIXTURE_CODEX") == "old-version" {
				fmt.Println("codex-cli 0.1.0")
			} else {
				fmt.Println(testedCodexVersion)
			}
			os.Exit(0)
		case "mcp":
			os.Exit(fakeCodex(os.Args[2:]))
		}
	}
	os.Exit(m.Run())
}

func fakeCodex(args []string) int {
	if os.Getenv("REDMINE_API_KEY") != "" || os.Getenv("GITLAB_TOKEN") != "" {
		return 41
	}
	if os.Getenv("SETUP_FIXTURE_CODEX") == "cli-failure" {
		fmt.Println("fixture-output-must-not-leak")
		return 42
	}
	path := filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")
	if len(args) < 2 || args[1] != serverName {
		return 43
	}
	if args[0] == "remove" {
		existing, err := os.ReadFile(path)
		if err != nil {
			return 45
		}
		header := []byte("[mcp_servers." + serverName + "]")
		index := bytes.LastIndex(existing, header)
		if index < 0 {
			return 46
		}
		return fixtureWrite(path, bytes.TrimRight(existing[:index], "\r\n"))
	}
	if len(args) != 6 || args[0] != "add" || args[2] != "--" || args[4] != "--config" {
		return 44
	}
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return 45
	}
	entry, err := toml.Marshal(map[string]any{"command": args[3], "args": args[4:]})
	if err != nil {
		return 46
	}
	if os.Getenv("SETUP_FIXTURE_CODEX") == "rewrite" {
		existing = []byte(strings.ReplaceAll(string(existing), "# keep this comment\n", ""))
	}
	existing = append(existing, []byte("\n[mcp_servers."+serverName+"]\n")...)
	return fixtureWrite(path, append(existing, entry...))
}

func fixtureWrite(path string, data []byte) int {
	if err := os.WriteFile(path, data, 0600); err != nil {
		return 47
	}
	return 0
}

func setupFixture(t *testing.T) (binary, serverConfig, codexConfig string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex config"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "настройки клиента"))
	t.Setenv("COPILOT_HOME", filepath.Join(root, "copilot global"))
	t.Setenv("SETUP_FIXTURE_CODEX", "ok")
	t.Setenv("REDMINE_API_KEY", "fixture-redmine-secret")
	t.Setenv("GITLAB_TOKEN", "fixture-gitlab-secret")
	t.Setenv("PATH", root)
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	sourceFile, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer sourceFile.Close()
	destination, err := os.OpenFile(filepath.Join(root, "codex"+ext), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(destination, sourceFile)
	closeErr := destination.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatalf("create fixture: %v, %v", copyErr, closeErr)
	}
	return filepath.Join(root, "локальный сервер"+ext), filepath.Join(root, "config.local.json"), filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")
}

func runSetup(t *testing.T, binary, config string, input string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := Run(context.Background(), args, binary, config, strings.NewReader(input), &out, &out)
	for _, secret := range []string{"fixture-redmine-secret", "fixture-gitlab-secret", "fixture-output-must-not-leak"} {
		if strings.Contains(out.String(), secret) {
			t.Fatal("setup output leaked secret or raw client output")
		}
	}
	return out.String(), err
}

func TestCodexSetupLifecycle(t *testing.T) {
	binary, config, path := setupFixture(t)
	out, err := runSetup(t, binary, config, "", "--list-clients")
	if err != nil || !strings.Contains(out, pathEscaped(path)) || !strings.Contains(out, "vscode-local") || !strings.Contains(out, "ocal model route not verified") {
		t.Fatalf("discovery: %v, %s", err, out)
	}
	out, err = runSetup(t, binary, config, "", "--client", "codex,zed", "--dry-run")
	if err != nil || !strings.Contains(out, "codex: add") || !strings.Contains(out, "zed: manual") {
		t.Fatalf("dry run: %v, %s", err, out)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("listing or planning changed the filesystem")
	}
	out, err = runSetup(t, binary, config, "codex\ny\n")
	if err != nil || !strings.Contains(out, "registration updated") {
		t.Fatalf("interactive registration: %v, %s", err, out)
	}
	snapshot, err := loadSnapshot(path)
	if match, _ := (manager{binary: binary, config: config}).owned(snapshot.entry); err != nil || !match {
		t.Fatalf("registration did not match: %v", err)
	}
	out, err = runSetup(t, binary, config, "", "--client", "codex", "--yes")
	after, statErr := loadSnapshot(path)
	if err != nil || statErr != nil || !strings.Contains(out, "already present") || !os.SameFile(snapshot.info, after.info) {
		t.Fatalf("repeated setup was not idempotent: %v, %v, %s", err, statErr, out)
	}
	out, err = runSetup(t, binary, config, "", "--uninstall-client", "codex", "--yes")
	after, statErr = loadSnapshot(path)
	if err != nil || statErr != nil || after.entry != nil {
		t.Fatalf("uninstall: %v, %v, %s", err, statErr, out)
	}
}

func pathEscaped(path string) string { return fmt.Sprintf("%q", path) }

func TestSetupOffersOnlyLocalModelHarnesses(t *testing.T) {
	binary, config, path := setupFixture(t)
	out, err := runSetup(t, binary, config, "", "--list-clients")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"codex", "opencode", "pi", "zed", "copilot", "vscode-local"} {
		if !strings.Contains(out, id+": ") {
			t.Errorf("local-model harness %q is not listed", id)
		}
	}
	for _, id := range []string{"claude-code", "gemini", "cursor"} {
		if strings.Contains(out, id+": ") {
			t.Errorf("cloud-only harness %q must not be offered", id)
		}
		out, err := runSetup(t, binary, config, "", "--client", "codex,"+id, "--dry-run")
		if err == nil || !strings.Contains(err.Error(), "unknown client") || !strings.Contains(err.Error(), "local or self-hosted models") {
			t.Errorf("%s was accepted as a setup target: %v, %s", id, err, out)
		}
		if strings.Contains(out, "codex: add") {
			t.Errorf("an unsupported selection still planned other clients: %s", out)
		}
	}
	out, err = runSetup(t, binary, config, "", "--client", "pi,copilot,vscode-local", "--dry-run")
	if err != nil || !strings.Contains(out, `"mcpServers"`) || !strings.Contains(out, ".vscode/mcp.json") {
		t.Fatalf("manual registration for file targets: %v, %s", err, out)
	}
	if _, statErr := os.Stat(filepath.Dir(path)); !os.IsNotExist(statErr) {
		t.Fatal("listing and planning changed the filesystem")
	}
}

func TestSetupPreservesOriginalOnFailure(t *testing.T) {
	for _, mode := range []string{"rewrite", "old-version", "cli-failure"} {
		t.Run(mode, func(t *testing.T) {
			binary, config, path := setupFixture(t)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			original := []byte("# keep this comment\n[mcp_servers.neighbor]\ncommand = \"other\"\n")
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SETUP_FIXTURE_CODEX", mode)
			out, err := runSetup(t, binary, config, "", "--client", "codex", "--yes")
			after, readErr := os.ReadFile(path)
			if err == nil || readErr != nil || !bytes.Equal(original, after) || !strings.Contains(out, "manual registration") {
				t.Fatalf("setup should fail without changing config: %v, %v, %s", err, readErr, out)
			}
		})
	}
}

func TestManagedTOMLCommentsRequireManualEditing(t *testing.T) {
	const document = "[mcp_servers.redmine-gitlab-mcp] # note\ncommand = '/bin/server'\n"
	if _, err := protectedTOML(snapshot{data: []byte(document), entry: true}); err == nil {
		t.Fatal("installer would discard an inline comment")
	}
}

func TestCodexSetupKeepsNeighborAndRejectsConflicts(t *testing.T) {
	binary, config, path := setupFixture(t)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	original := []byte("# keep this comment\n[mcp_servers.neighbor]\ncommand = \"other\"\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := runSetup(t, binary, config, "", "--client", "codex", "--yes"); err != nil {
		t.Fatalf("register: %v, %s", err, out)
	}
	if out, err := runSetup(t, binary, config, "", "--uninstall-client", "codex", "--yes"); err != nil {
		t.Fatalf("unregister: %v, %s", err, out)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(bytes.TrimRight(original, "\n"), bytes.TrimRight(after, "\n")) {
		t.Fatalf("neighboring settings changed: %v", err)
	}
	conflict := append(append([]byte(nil), original...), []byte("[mcp_servers.redmine-gitlab-mcp]\ncommand = 'somebody-else'\n")...)
	if err := os.WriteFile(path, conflict, 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--client", "codex", "--yes"}, {"--uninstall-client", "codex", "--yes"}} {
		out, err := runSetup(t, binary, config, "", args...)
		after, readErr := os.ReadFile(path)
		if err == nil || readErr != nil || !bytes.Equal(conflict, after) || !strings.Contains(out, "conflicts") {
			t.Fatalf("conflicting registration was not protected: %v, %v, %s", err, readErr, out)
		}
	}
}

func TestPublishRefusesStalePlan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	before, err := loadSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	changed := []byte("model = 'changed'\n")
	if err := os.WriteFile(path, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishSnapshot(path, before, []byte("model='wrong'\n")); err == nil {
		t.Fatal("stale plan was accepted")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, changed) {
		t.Fatalf("concurrent change lost: %v", err)
	}
}
