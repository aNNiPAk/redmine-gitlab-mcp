// Package setup manages local stdio registrations in MCP clients.
package setup

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const serverName = "redmine-gitlab-mcp"

type manager struct {
	binary string
	config string
	in     *bufio.Reader
	out    io.Writer
}

type target struct {
	harness
	executable string
	config     string
	note       string // why setup cannot change this registration automatically
}

// harness describes an agent harness that can run its main generation on a
// local or self-hosted LLM (#5). Cloud-only harnesses are deliberately absent.
type harness struct {
	id       string
	command  string // executable on PATH; empty when no single command identifies it
	priority string
	local    string // documented way to use a local or self-hosted model
}

var harnesses = []harness{
	{id: "codex", command: "codex", priority: "P0", local: "--oss with Ollama or LM Studio, or a local model provider"},
	{id: "opencode", command: "opencode", priority: "P0", local: "Ollama, LM Studio, vLLM or an OpenAI-compatible local endpoint"},
	{id: "pi", command: "pi", priority: "P0", local: "custom providers for Ollama, LM Studio, vLLM and compatible servers"},
	{id: "zed", command: "zed", priority: "P1", local: "Ollama and other self-hosted models"},
	{id: "copilot", command: "copilot", priority: "P1", local: "BYOK or a local model such as Ollama, vLLM, Foundry Local or LM Studio"},
	{id: "vscode-local", command: "code", priority: "P1", local: "VS Code Chat with BYOK or a local model in a supported version and agent mode"},
}

func supportedIDs() string {
	ids := make([]string, 0, len(harnesses))
	for _, h := range harnesses {
		ids = append(ids, h.id)
	}
	return strings.Join(ids, ", ")
}

func Run(ctx context.Context, args []string, binary, config string, in io.Reader, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("setup", flag.ContinueOnError)
	flags.SetOutput(stderr)
	clients := flags.String("client", "", "Comma-separated client IDs")
	scope := flags.String("scope", "user", "Registration scope")
	list := flags.Bool("list-clients", false, "Find clients without starting them")
	all := flags.Bool("all-detected", false, "Plan for all detected clients together with --dry-run")
	dry := flags.Bool("dry-run", false, "Show the plan without writing files or starting processes")
	yes := flags.Bool("yes", false, "Apply the plan for the selected clients without prompting")
	doctor := flags.Bool("doctor", false, "Check local server startup and MCP handshake")
	remove := flags.String("uninstall-client", "", "Remove the selected client registration")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || !filepath.IsAbs(binary) || !filepath.IsAbs(config) {
		return fmt.Errorf("setup requires absolute binary and config paths and accepts no positional arguments")
	}
	if *scope != "user" {
		return fmt.Errorf("only user scope is implemented")
	}
	if *all && (!*dry || *clients != "" || *remove != "" || *doctor || *list) {
		return fmt.Errorf("--all-detected requires --dry-run and cannot be combined with a client selection or diagnostics")
	}
	if (*list && (*doctor || *remove != "" || *clients != "" || *yes)) ||
		(*doctor && (*remove != "" || *dry || *yes)) ||
		(*remove != "" && *clients != "") || (*dry && *yes) {
		return fmt.Errorf("conflicting setup options")
	}
	m := manager{binary: binary, config: config, in: bufio.NewReader(in), out: out}
	targets, err := discover()
	if err != nil {
		return err
	}
	if *list {
		for _, t := range targets {
			m.describe(t)
		}
		m.localModelNotice()
		return nil
	}
	selection := *clients
	if *remove != "" {
		selection = *remove
	}
	if selection == "" && !*all && !*doctor {
		if *yes || *dry {
			return fmt.Errorf("select a client explicitly with --client")
		}
		for _, t := range targets {
			m.describe(t)
		}
		m.localModelNotice()
		fmt.Fprint(out, "Client IDs (comma-separated): ")
		line, _ := m.in.ReadString('\n')
		selection = strings.TrimSpace(line)
		if selection == "" {
			return fmt.Errorf("no client selected")
		}
	}
	chosen, err := selectTargets(targets, selection, *all)
	if err != nil {
		return err
	}
	if *doctor {
		for _, t := range chosen {
			m.describe(t)
		}
		return m.doctor(ctx)
	}
	if len(chosen) == 0 {
		fmt.Fprintln(out, "No supported client locations detected.")
		return nil
	}
	type pending struct {
		target target
		config snapshot
	}
	var changes []pending
	var failed bool
	for _, t := range chosen {
		if !automated(t, *remove != "") {
			if t.note != "" {
				fmt.Fprintf(out, "%s: %s\n", t.id, t.note)
			}
			if *remove != "" {
				fmt.Fprintf(out, "%s: manual removal required\n", t.id)
				failed = true
			} else {
				m.manual(t)
			}
			continue
		}
		state, err := loadFor(t.id, t.config)
		if err != nil {
			fmt.Fprintf(out, "%s: manual setup required (%s)\n", t.id, err)
			if *remove == "" {
				m.manual(t)
			}
			failed = true
			continue
		}
		match, exists := m.ownedFor(t.id, state.entry)
		switch {
		case exists && !match:
			fmt.Fprintf(out, "%s: registration conflicts with the expected local binary; inspect it manually\n", t.id)
			failed = true
		case *remove != "" && !exists:
			fmt.Fprintf(out, "%s: registration already absent\n", t.id)
		case *remove == "" && match:
			fmt.Fprintf(out, "%s: registration already present\n", t.id)
		default:
			action := "add"
			if *remove != "" {
				action = "remove"
			}
			fmt.Fprintf(out, "%s: %s %s in %q (user scope, CLI and staged diff checked before applying)\n",
				t.id, action, serverName, t.config)
			if action == "add" {
				fmt.Fprintf(out, "  argv: %q\n", m.argv())
			}
			changes = append(changes, pending{t, state})
		}
	}
	if len(changes) > 0 && *remove == "" {
		m.localModelNotice()
	}
	if len(changes) > 0 && !*dry {
		if !*yes {
			fmt.Fprint(out, "Apply these changes? [y/N]: ")
			answer, _ := m.in.ReadString('\n')
			if !strings.EqualFold(strings.TrimSpace(answer), "y") {
				fmt.Fprintln(out, "No changes applied.")
				return nil
			}
		}
		for _, item := range changes {
			if err := m.applyFor(ctx, item.target.id, item.target, item.config, *remove != ""); err != nil {
				fmt.Fprintf(out, "%s: %s\n", item.target.id, err)
				if *remove == "" {
					m.manual(item.target)
				}
				failed = true
				continue
			}
			fmt.Fprintf(out, "%s: registration updated and verified\n", item.target.id)
		}
	}
	if failed {
		return fmt.Errorf("one or more clients need manual attention")
	}
	return nil
}

func discover() ([]target, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("could not resolve the user home directory")
	}
	settings := func(env string, fallback ...string) string {
		if value := os.Getenv(env); value != "" {
			return filepath.Clean(value)
		}
		return filepath.Join(append([]string{home}, fallback...)...)
	}
	candidate := func(id, config string) target {
		var spec harness
		for _, h := range harnesses {
			if h.id == id {
				spec = h
				break
			}
		}
		path := ""
		if found, err := exec.LookPath(spec.command); err == nil && filepath.IsAbs(found) {
			path = found
		}
		if id == "codex" && runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(path), ".exe") {
			path = ""
		}
		return target{harness: spec, executable: path, config: config}
	}
	xdg := settings("XDG_CONFIG_HOME", ".config")
	opencodeConfig, opencodeNote := opencodeConfiguration(xdg)
	zed := candidate("zed", filepath.Join(xdg, "zed", "settings.json"))
	return []target{
		candidate("codex", filepath.Join(settings("CODEX_HOME", ".codex"), "config.toml")),
		func() target {
			t := candidate("opencode", opencodeConfig)
			t.note = opencodeNote
			return t
		}(),
		candidate("pi", filepath.Join(settings("PI_CODING_AGENT_DIR", ".pi", "agent"), "mcp.json")),
		zed,
		candidate("copilot", filepath.Join(settings("COPILOT_HOME", ".copilot"), "mcp-config.json")),
		candidate("vscode-local", ""),
	}, nil
}

// opencodeConfiguration names the file the OpenCode 2.4.5 CLI writes: the
// JSONC file when only it exists. Two files leave the effective settings
// unclear, so setup asks for manual registration.
func opencodeConfiguration(xdg string) (config, note string) {
	base := filepath.Join(xdg, "opencode")
	_, jsonErr := os.Lstat(filepath.Join(base, "opencode.json"))
	_, jsoncErr := os.Lstat(filepath.Join(base, "opencode.jsonc"))
	switch {
	case jsonErr == nil && jsoncErr == nil:
		return "", "opencode.json and opencode.jsonc both exist; remove one before setup"
	case jsoncErr == nil:
		return filepath.Join(base, "opencode.jsonc"), ""
	default:
		return filepath.Join(base, "opencode.json"), ""
	}
}

// automated reports whether setup changes the registration of a target itself.
func automated(t target, remove bool) bool {
	if !filepath.IsAbs(t.config) {
		return false
	}
	switch t.id {
	case "codex", "pi":
		return t.executable != ""
	case "opencode":
		// Removal edits the managed member and needs no harness command.
		return remove || t.executable != ""
	}
	return false
}

func loadFor(id, path string) (snapshot, error) {
	if id == "codex" {
		return loadSnapshot(path)
	}
	return jsonAdapters[id].load(path)
}

func (m manager) ownedFor(id string, entry any) (matches, exists bool) {
	if id == "codex" {
		return m.owned(entry)
	}
	return jsonAdapters[id].owned(m, entry)
}

func (m manager) applyFor(ctx context.Context, id string, t target, before snapshot, remove bool) error {
	if id == "codex" {
		return m.applyCodex(ctx, t, before, remove)
	}
	return jsonAdapters[id].apply(ctx, m, t, before, remove)
}

func selectTargets(targets []target, selection string, detected bool) ([]target, error) {
	var selected []target
	if selection == "" {
		for _, t := range targets {
			if !detected || t.executable != "" {
				selected = append(selected, t)
			}
		}
		return selected, nil
	}
	seen := map[string]bool{}
	for _, id := range strings.Split(selection, ",") {
		id = strings.TrimSpace(id)
		if seen[id] {
			continue
		}
		var found bool
		for _, t := range targets {
			if t.id == id {
				selected = append(selected, t)
				seen[id], found = true, true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown client %q; only harnesses that run local or self-hosted models are supported: %s", id, supportedIDs())
		}
	}
	return selected, nil
}

// localModelNotice keeps the limits of discovery explicit: a detected harness
// does not prove that its main generation stays on a local model.
func (m manager) localModelNotice() {
	fmt.Fprintf(m.out, "Local model route not verified: setup registers the MCP server only and does not check or change which model a harness uses.\n")
}

func (m manager) describe(t target) {
	status := "manual"
	if _, managed := jsonAdapters[t.id]; managed || t.id == "codex" {
		status = "automatic setup unavailable"
		if t.note != "" {
			status = t.note
		} else if filepath.IsAbs(t.config) {
			state, err := loadFor(t.id, t.config)
			switch match, exists := m.ownedFor(t.id, state.entry); {
			case err != nil:
				status = "unreadable or ambiguous configuration"
			case match:
				status = "registered"
			case exists:
				status = "conflicting registration"
			default:
				status = "registration absent"
			}
		}
	}
	executable := t.executable
	if executable == "" {
		executable = "not found on PATH"
	}
	candidatePath := t.config
	if t.id == "vscode-local" {
		candidatePath = "<project>/.vscode/mcp.json"
	}
	fmt.Fprintf(m.out, "%s: %s; executable: %q; configuration candidate: %q; local model priority %s (%s)\n",
		t.id, status, executable, candidatePath, t.priority, t.local)
}
