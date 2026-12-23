package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
)

const (
	// AgentEnv keeps the name that earlier releases used, because a wrapper
	// and the bot-sessions build that runs inside its session can come from
	// different releases.
	AgentEnv   = "BOT_SESSIONS_PROVIDER_PID"
	ProgramEnv = "BOT_SESSIONS_PROGRAM"
	// SessionTokenEnv holds the token that a session's processes send to a
	// broker that trusts a shared agent server.
	SessionTokenEnv = "BOT_SESSIONS_SESSION_TOKEN"
	ModeEnv         = "BOT_SESSIONS_MODE"
	WorktreeEnv     = "BOT_SESSIONS_WORKTREE"
)

// A new terminal server or hand-off can outlive the agent that opened it.
func OutsideSession() []string {
	return slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		return strings.EqualFold(name, AgentEnv) || strings.EqualFold(name, ProgramEnv) || strings.EqualFold(name, ModeEnv) || strings.EqualFold(name, WorktreeEnv) || strings.EqualFold(name, SessionTokenEnv)
	})
}

// Tmux builds a tmux command, such as the one that doctor runs for tmux's
// version.
func Tmux(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "tmux", args...)
}

// Window is one session's tab or window: its title, its working folder and
// the command line it runs.
type Window struct {
	Name string
	Dir  string
	Argv []string
}

// tmuxSession is the detached session that holds the windows when
// bot-sessions runs outside tmux.
const tmuxSession = "bot-sessions"

// wtWindow names the Windows Terminal window that holds every tab, so a new
// tab never opens a new window.
const wtWindow = "bot-sessions"

// Open opens Windows Terminal tabs on Windows and tmux windows elsewhere.
func (t Terminal) Open(windows []Window, opened func(i int)) (attach string, err error) {
	inTmux := os.Getenv("TMUX") != ""
	haveSession := false
	if t.GOOS != "windows" && !inTmux {
		// The error only says that the server is missing.
		haveSession = exec.Command("tmux", "has-session", "-t", "="+tmuxSession).Run() == nil
	}
	argvs, attach := Commands(t.GOOS, inTmux, haveSession, windows)
	for i, argv := range argvs {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Env = OutsideSession()
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("%s: %v", argv[0], err)
		}
		opened(i)
	}
	return attach, nil
}

// Commands returns the wt command lines on Windows, or the tmux command
// lines elsewhere, that open windows. Inside tmux, the windows open in the
// current tmux session. Outside it, they open in the detached session
// tmuxSession, which the first window creates unless haveSession. attach is
// the command that shows the detached session, or "" inside tmux and on
// Windows.
func Commands(goos string, inTmux, haveSession bool, windows []Window) (argvs [][]string, attach string) {
	switch {
	case goos == "windows":
		return wtCommands(windows), ""
	case inTmux:
		return tmuxCommands(windows, "", false), ""
	default:
		return tmuxCommands(windows, "="+tmuxSession+":", !haveSession), "tmux attach -t " + tmuxSession
	}
}

// tmuxCommands opens one tmux window per item in target, or in the current
// tmux session when target is empty. With create, the first window creates
// the detached session tmuxSession instead, so it lacks an extra window with
// a shell.
func tmuxCommands(windows []Window, target string, create bool) [][]string {
	var argvs [][]string
	for i, w := range windows {
		argv := []string{"tmux", "new-window"}
		if target != "" {
			argv = append(argv, "-t", target)
		}
		if create && i == 0 {
			argv = []string{"tmux", "new-session", "-d", "-s", tmuxSession}
		}
		argvs = append(argvs, append(append(argv, "-n", w.Name, "-c", w.Dir), w.Argv...))
	}
	return argvs
}

// wtCommands opens one Windows Terminal tab per item. wt splits its command
// line into commands at each ;, so a literal ; is written \;.
func wtCommands(windows []Window) [][]string {
	var argvs [][]string
	for _, w := range windows {
		argv := append([]string{"wt", "-w", wtWindow, "new-tab", "--title", w.Name, "-d", w.Dir, "--"}, w.Argv...)
		for i, a := range argv {
			argv[i] = strings.ReplaceAll(a, ";", `\;`)
		}
		argvs = append(argvs, argv)
	}
	return argvs
}
