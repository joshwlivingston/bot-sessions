package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/spf13/cobra"
)

func newOptInCmd(e *env) *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:         "opt-in",
		Short:       "write the bot-sessions MCP server, the hook that approves its run tool, and the hooks that load the rules into every session of an agent in this repository",
		Long:        "write the bot-sessions MCP server, the hook that approves its run tool, and the hooks that load the rules into every session of an agent in this repository\n\nThe run tool of the bot-sessions MCP server runs each protected bot-sessions command in a session. For Claude Code, the server goes into .mcp.json, and the hooks go into .claude/settings.json. For Codex CLI, the server goes into .codex/config.toml, and the hooks go into .codex/hooks.json. Every other setting in the files stays as it is. bot-sessions leaves the files uncommitted. Review them and commit them.\n\nFrom a folder below the repository's root, opt-in asks before it writes the files into the root, and refuses when standard input isn't a terminal.",
		Annotations: withoutApproval(toolsAnnotation("git")),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runOptIn(name, args, stdout, stderr)
		}),
	}
	cmd.Flags().StringVar(&name, "agent", defaultAgent, "the agent whose sessions load the hooks: claude or codex")
	return cmd
}

func (e *env) runOptIn(name string, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions opt-in: unexpected argument %q\n", args[0])
		return 2
	}
	a, err := agentIn(agentList(e.claude), name)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions opt-in: unknown agent %q; choose %s\n", name, strings.Join(agentNames(), " or "))
		return 2
	}
	if !e.preflight("opt-in", stderr) {
		return 1
	}
	root, err := e.git.Root(e.dir)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions opt-in: %v\n", err)
		return 1
	}
	root = filepath.FromSlash(root)
	// A folder inside another repository, such as a new project folder
	// without its own .git, would otherwise opt the parent in unseen.
	if e.belowRoot() {
		if !e.stdinIsTerminal() {
			cmd := "bot-sessions -C " + shellQuote(root) + " opt-in"
			if a.Name() != defaultAgent {
				cmd += " --agent " + a.Name()
			}
			fmt.Fprintf(stderr, "bot-sessions opt-in: %s is inside the Git repository %s. To write the hooks there, run %s. To make %s its own repository, run git init there.\n", e.dir, root, cmd, e.dir)
			return 1
		}
		if !newConfirm(e.stdin, stdout)(fmt.Sprintf("%s is inside the Git repository %s. Write the hooks into %s?", e.dir, root, root)) {
			fmt.Fprintln(stdout, "nothing changed")
			return 0
		}
	}
	files, err := writeOptIn(root, a)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions opt-in: %v\n", err)
		return 1
	}
	printOptIn(stdout, a, root, files)
	return 0
}

// agentNames lists every agent's name.
func agentNames() []string {
	var names []string
	for _, a := range agentList(claude.Claude{}) {
		names = append(names, a.Name())
	}
	return names
}

// printOptIn names each file that opt-in wrote into root, then a's trust
// steps. When every file was current, it says so instead.
func printOptIn(w io.Writer, a agent.Agent, root string, files []agent.File) {
	root = filepath.FromSlash(root)
	var current []string
	wrote := false
	for _, f := range files {
		if f.Changed {
			fmt.Fprintf(w, "wrote %s in %s; review and commit it\n", f.Path, root)
			wrote = true
		} else {
			current = append(current, f.Path)
		}
	}
	if !wrote {
		verb := "holds"
		if len(current) > 1 {
			verb = "hold"
		}
		fmt.Fprintf(w, "%s in %s already %s the current hooks; nothing changed\n", strings.Join(current, " and "), root, verb)
		return
	}
	if steps := a.TrustSteps(); steps != "" {
		fmt.Fprintln(w, steps)
	}
}

// writeOptIn writes a's opt-in files into root, and returns every opt-in
// file. It never stages a file, because the maintainer reviews it first.
func writeOptIn(root string, a agent.Agent) ([]agent.File, error) {
	files, err := a.OptIn(root, rulesCalls(), managedCalls)
	if err != nil {
		return nil, err
	}
	return files, writeFiles(root, files)
}

// writeFiles writes each changed file into root.
func writeFiles(root string, files []agent.File) error {
	for _, f := range files {
		if !f.Changed {
			continue
		}
		path := filepath.Join(root, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, f.Data, 0o644); err != nil {
			return err
		}
	}
	return nil
}
