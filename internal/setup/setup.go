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
	id         string
	executable string
	config     string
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
		fmt.Fprint(out, "Client IDs (comma-separated, or manual): ")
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
		if t.id != "codex" || t.executable == "" || !filepath.IsAbs(t.config) {
			if *remove != "" {
				fmt.Fprintf(out, "%s: manual removal required\n", t.id)
				failed = true
			} else {
				m.manual(t)
			}
			continue
		}
		state, err := loadSnapshot(t.config)
		if err != nil {
			fmt.Fprintf(out, "%s: manual setup required (%s)\n", t.id, err)
			failed = true
			continue
		}
		match, exists := m.owned(state.entry)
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
			if err := m.applyCodex(ctx, item.target, item.config, *remove != ""); err != nil {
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
	candidate := func(id, command, config string) target {
		path, err := exec.LookPath(command)
		if err != nil || !filepath.IsAbs(path) {
			path = ""
		}
		if id == "codex" && runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(path), ".exe") {
			path = ""
		}
		return target{id, path, config}
	}
	xdg := settings("XDG_CONFIG_HOME", ".config")
	return []target{
		candidate("codex", "codex", filepath.Join(settings("CODEX_HOME", ".codex"), "config.toml")),
		candidate("claude-code", "claude", filepath.Join(home, ".claude.json")),
		candidate("gemini", "gemini", filepath.Join(home, ".gemini", "settings.json")),
		candidate("opencode", "opencode", filepath.Join(xdg, "opencode", "opencode.json")),
		candidate("pi", "pi", filepath.Join(settings("PI_CODING_AGENT_DIR", ".pi", "agent"), "mcp.json")),
		candidate("copilot", "copilot", filepath.Join(settings("COPILOT_HOME", ".copilot"), "mcp-config.json")),
		candidate("vscode-local", "code", ""),
		candidate("cursor", "cursor", ""),
		candidate("zed", "zed", filepath.Join(xdg, "zed", "settings.json")),
		{id: "manual"},
	}, nil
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
			return nil, fmt.Errorf("unknown client %q", id)
		}
	}
	return selected, nil
}

func (m manager) describe(t target) {
	status := "manual"
	if t.id == "codex" && filepath.IsAbs(t.config) {
		state, err := loadSnapshot(t.config)
		switch match, exists := m.owned(state.entry); {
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
	executable := t.executable
	if executable == "" {
		executable = "not found on PATH"
	}
	fmt.Fprintf(m.out, "%s: %s; executable: %q; configuration candidate: %q\n", t.id, status, executable, t.config)
}
