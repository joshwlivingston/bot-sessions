// Command bot-sessions sets up repositories for issue, plan and execute sessions.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/singledash"
	"github.com/spf13/cobra"
)

// version is set at build time.
var version = "dev"

// versionFrom returns the version set at build time, or else the module
// version from the build info. A binary from go install has no version set,
// and its module version names the commit it came from.
func versionFrom(set string, info *debug.BuildInfo, ok bool) string {
	if set != "dev" {
		return set
	}
	if ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// newRootCmd builds the command tree. Each call builds a new tree, so the
// parsed flags of one run never reach the next.
func newRootCmd(stdout, stderr io.Writer) *cobra.Command {
	info, ok := debug.ReadBuildInfo()
	root := &cobra.Command{
		Use:           "bot-sessions",
		Short:         "bot-sessions sets up repositories for issue, plan and execute sessions",
		Version:       versionFrom(version, info, ok),
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetVersionTemplate("{{.Version}}\n")
	// Cobra adds -v for --version unless the flag already exists.
	root.Flags().Bool("version", false, "print the version")
	// Cobra adds the help flag only to the command it runs, and the usage
	// for an unknown command would leave it out.
	root.InitDefaultHelpFlag()
	root.AddCommand(
		newContinueCmd(),
		newDoctorCmd(),
		newEndCmd(),
		newGuardCmd(),
		newInitCmd(),
		newInterruptCmd(),
		newIssueCmd(),
		newPruneCmd(),
		newReviewGateCmd(),
		newRulesCmd(),
		newSessionCmd(),
		newSessionsCmd(),
		newStartCmd(),
		newStatusCmd(),
		newSyncCmd(),
	)
	for _, c := range allCommands(root) {
		// Each Use line already names the command's flags.
		c.DisableFlagsInUseLine = true
	}
	return root
}

func run(args []string, stdout, stderr io.Writer) int {
	root := newRootCmd(stdout, stderr)
	// Cobra finds a command after flags, as in bot-sessions --title T issue.
	// Guard reads the command from the first word, so the command must come
	// first.
	if len(args) > 1 && strings.HasPrefix(args[0], "-") {
		fmt.Fprintf(stderr, "bot-sessions: %s comes before the command; name the command first\n%s", args[0], root.UsageString())
		return 2
	}
	// Cobra also finds a subcommand after flags, as in bot-sessions issue
	// --title T create. Guard reads the subcommand from the word after its
	// parent.
	if cmd, _, err := root.Find(args); err == nil {
		var path []*cobra.Command
		for c := cmd; c.HasParent(); c = c.Parent() {
			path = append([]*cobra.Command{c}, path...)
		}
		for i := 1; i < len(path); i++ {
			if args[i] != path[i].Name() {
				parent := path[i-1]
				parent.InitDefaultHelpFlag()
				fmt.Fprintf(stderr, "%s: %s comes before the subcommand; name the subcommand first\n%s", parent.CommandPath(), args[i], parent.UsageString())
				return 2
			}
		}
	}
	// Windows PowerShell 5.1 shows a completion request's stderr on the
	// console, and Cobra writes a debug line there. Cobra writes flag parse
	// errors to os.Stderr directly, past SetErr.
	if len(args) > 0 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd) {
		root.SetErr(io.Discard)
		if null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0); err == nil {
			defer null.Close()
			saved := os.Stderr
			os.Stderr = null
			defer func() { os.Stderr = saved }()
		}
	}
	// pflag reads a long flag with one dash, such as -mode plan, as short
	// flags without an error when the first letter takes a value.
	if cmd, rest, err := root.Find(args); err == nil && !cmd.DisableFlagParsing {
		cmd.InitDefaultHelpFlag()
		if err := singledash.Check(cmd.Flags(), rest); err != nil {
			fmt.Fprintf(stderr, "%s: %v\n%s", cmd.CommandPath(), err, cmd.UsageString())
			return 2
		}
	}
	// Cobra reads os.Args when the arguments are nil.
	root.SetArgs(append([]string{}, args...))
	cmd, err := root.ExecuteC()
	var exit exitCodeError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.code
	default:
		fmt.Fprintf(stderr, "%s: %v\n%s", cmd.CommandPath(), err, cmd.UsageString())
		return 2
	}
}

// exitCodeError carries a command's nonzero exit code. The command has
// already printed its own message.
type exitCodeError struct{ code int }

func (e exitCodeError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// runE adapts a command's run function to Cobra. Help is handled by Cobra
// before it calls the function, because some commands read standard input
// or start other programs before they look at their arguments.
func runE(f func(args []string, stdout, stderr io.Writer) int) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if code := f(args, cmd.OutOrStdout(), cmd.ErrOrStderr()); code != 0 {
			return exitCodeError{code}
		}
		return nil
	}
}

// commandTools returns the programs that a command runs. preflight checks
// them.
func commandTools(cmd *cobra.Command) []string {
	if s := cmd.Annotations["tools"]; s != "" {
		return strings.Fields(s)
	}
	return nil
}

// findCommand returns the command at path, such as "issue create".
func findCommand(path string) *cobra.Command {
	cmd, _, err := newRootCmd(io.Discard, io.Discard).Find(strings.Fields(path))
	if err != nil || cmd.CommandPath() != "bot-sessions "+path {
		panic("bot-sessions: no command named " + path)
	}
	return cmd
}

// allCommands returns every command under root, subcommands included.
func allCommands(root *cobra.Command) []*cobra.Command {
	var found []*cobra.Command
	for _, c := range root.Commands() {
		found = append(found, c)
		found = append(found, allCommands(c)...)
	}
	return found
}

// toolsAnnotation lists the programs that a command runs.
func toolsAnnotation(names ...string) map[string]string {
	return map[string]string{"tools": strings.Join(names, " ")}
}
