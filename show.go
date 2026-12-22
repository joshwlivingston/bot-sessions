package main

import (
	"fmt"
	"io"
	"os"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

const showHelp = "COMMAND and ARG are a protected command line without bot-sessions and its -C options, such as submit 12 or issue --title T --body-file body.md. show prints each title and body that the command sends, with its repository, labels, blockers, parent, issue and base branch, and the body in a fenced code block. It then marks each draft as shown. While the title, body and details stay as they are, the run tool lets the command run without checking the chat. show refuses to mark a draft longer than 10,000 characters, which Claude Code cuts. Show such a draft in chat, with the body in a fenced code block."

func newShowCmd(e *env) *cobra.Command {
	const summary = "show the title and body that a protected command sends, and mark them as shown"
	return &cobra.Command{
		Use:   "show COMMAND [ARG...]",
		Short: summary,
		Long:  summary + "\n\n" + showHelp,
		// The arguments are another command's, flags included.
		DisableFlagParsing: true,
		Annotations:        toolsAnnotation("git"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
				return cmd.Help()
			}
			return runE(func(args []string, stdout, stderr io.Writer) int {
				return e.runShow(args, stdout, stderr)
			})(cmd, args)
		},
	}
}

func (e *env) runShow(args []string, stdout, stderr io.Writer) int {
	drafts, err := approval.ShowDrafts(e.dir, args, os.Getenv(session.ModeEnv), approvalCommands(), e.approvalTargets)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions show: %v\n", err)
		return 1
	}
	code := 0
	for i, d := range drafts {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		text := chatcheck.Markdown(d)
		fmt.Fprint(stdout, text)
		if n := len([]rune(text)); n > approval.MaxShown {
			fmt.Fprintf(stderr, "bot-sessions show: the draft for %s is %d characters long, and Claude Code shows at most %d, so show didn't mark it as shown. Show the draft in chat, with the body in a fenced code block.\n", d.Action, n, approval.MaxShown)
			code = 1
			continue
		}
		if err := approval.RecordShown(e.dir, d); err != nil {
			fmt.Fprintf(stderr, "bot-sessions show: %v\n", err)
			code = 1
		}
	}
	return code
}
