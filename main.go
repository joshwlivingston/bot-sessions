// Command bot-sessions sets up repositories for issue, plan and build sessions.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/git"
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
		Short:         "set up repositories for issue, plan and build sessions",
		Version:       versionFrom(version, info, ok),
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetVersionTemplate("{{.Version}}\n")
	root.Flags().BoolP("version", "v", false, "print the version")
	// run handles -C before Cobra parses. The flag is declared so that each
	// command's help lists it, and so that -C after the command fails here.
	root.PersistentFlags().StringP("C", "C", "", "run as if bot-sessions started in `DIR`")
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		if cmd.Flags().Changed("C") {
			return errors.New("-C comes before the command")
		}
		return nil
	}
	// pflag has no flag with only a short name, and -C has no long form.
	root.SetUsageTemplate(strings.ReplaceAll(root.UsageTemplate(), "FlagUsages |", "FlagUsages | shortOnlyC |"))
	// Cobra adds the help flag only to the command it runs, and the usage
	// for an unknown command would leave it out.
	root.InitDefaultHelpFlag()
	root.AddCommand(
		newApproveCmd(),
		newBuildCmd(),
		newContinueCmd(),
		newDoctorCmd(),
		newEndCmd(),
		newGuardCmd(),
		newInterruptCmd(),
		newIssueCmd(),
		newMergeCmd(),
		newOptInCmd(),
		newPlanCmd(),
		newPruneCmd(),
		newRestartCmd(),
		newReviewCmd(),
		newReviewBranchCmd(),
		newReviewGateCmd(),
		newRulesCmd(),
		newSessionCmd(),
		newSessionHookCmd(),
		newSessionsCmd(),
		newStartCmd(),
		newStatusCmd(),
		newWaitCmd(),
	)
	for _, c := range allCommands(root) {
		// Each Use line already names the command's flags.
		c.DisableFlagsInUseLine = true
	}
	return root
}

func init() {
	cobra.AddTemplateFunc("shortOnlyC", func(usages string) string {
		return strings.Replace(usages, "-C, --C DIR", "-C DIR     ", 1)
	})
}

// callerDir is the folder bot-sessions started in, before any -C option.
var callerDir string

// callerDirs holds the -C values as typed, so that a printed command runs
// from the same folder as the command that printed it.
var callerDirs []string

// selfCommand returns the bot-sessions command line that runs args with the
// same -C options as this run.
func selfCommand(args ...string) string {
	words := []string{"bot-sessions"}
	for _, d := range callerDirs {
		words = append(words, "-C", shellQuote(d))
	}
	return strings.Join(append(words, args...), " ")
}

// selfCommandElsewhere returns the bot-sessions command line that runs args
// in this run's folder, for a hint that tells the caller to change folders
// first. A relative -C value would resolve against the new folder, so the
// line names the folder that the -C options led to.
func selfCommandElsewhere(args ...string) (string, error) {
	if len(callerDirs) == 0 {
		return selfCommand(args...), nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return strings.Join(append([]string{"bot-sessions", "-C", shellQuote(wd)}, args...), " "), nil
}

// shellQuote wraps s in double quotes when a shell would split it or read a
// character specially. Double quotes work the same in PowerShell, cmd and
// POSIX shells for a path with spaces. They leave $, backticks and % to the
// shell, which folder names rarely contain.
func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"$&|;<>()`*?[]{}#~!%^,=@") {
		return s
	}
	// A backslash before the closing quote would escape it, as in
	// "C:\My dir\". Doubling the trailing backslashes keeps the quote.
	trimmed := strings.TrimRight(s, `\`)
	return `"` + trimmed + strings.Repeat(`\\`, len(s)-len(trimmed)) + `"`
}

// cutDirs removes the -C DIR pairs that come before the command.
func cutDirs(args []string) (dirs, rest []string) {
	for len(args) > 1 && args[0] == "-C" {
		dirs = append(dirs, args[1])
		args = args[2:]
	}
	return dirs, args
}

// enterDir changes into each folder that dirs name in turn, as git -C does.
// Changing folder one at a time lets the system resolve paths such as
// \projects\app on Windows, which filepath.IsAbs calls relative. The last
// folder must be inside a Git repository. On an error, the working directory
// stays callerDir.
func enterDir(dirs []string) error {
	for _, d := range dirs {
		if err := os.Chdir(d); err != nil {
			// Windows says "The directory name is invalid." for a file.
			info, statErr := os.Stat(d)
			os.Chdir(callerDir)
			if statErr == nil && !info.IsDir() {
				return fmt.Errorf("-C %s: the path is a file, not a folder", d)
			}
			var pathErr *fs.PathError
			if errors.As(err, &pathErr) {
				err = pathErr.Err
			}
			return fmt.Errorf("-C %s: %v", d, err)
		}
	}
	named := dirs[len(dirs)-1]
	cmd := git.Command(context.Background(), "", "rev-parse", "--git-dir")
	// The message check reads git's English text.
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANGUAGE=C")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &exit) && strings.Contains(string(out), "not a git repository"):
		err = errors.New("the folder is outside a Git repository")
	case errors.As(err, &exit):
		// Such as a repository that safe.directory leaves out.
		err = fmt.Errorf("git rev-parse: %s", strings.TrimSpace(string(out)))
	}
	os.Chdir(callerDir)
	return fmt.Errorf("-C %s: %v", named, err)
}

func run(args []string, stdout, stderr io.Writer) int {
	root := newRootCmd(stdout, stderr)
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions: %v\n", err)
		return 1
	}
	callerDir = wd
	defer func() { callerDir = "" }()
	dirs, args := cutDirs(args)
	callerDirs = dirs
	defer func() { callerDirs = nil }()
	if len(dirs) > 0 {
		if err := enterDir(dirs); err != nil {
			fmt.Fprintf(stderr, "bot-sessions: %v\n", err)
			return 2
		}
		// Tests call run in one process, and the next test starts in wd.
		defer os.Chdir(wd)
	}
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
			return usageExit(cmd)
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
		return usageExit(cmd)
	}
}

// usageExit is cmd's exit code for a usage error: 2, or the code in its
// usageExitAnnotation.
func usageExit(cmd *cobra.Command) int {
	if n, err := strconv.Atoi(cmd.Annotations[usageExitAnnotation]); err == nil {
		return n
	}
	return 2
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
