package main

import (
	"fmt"
	"io"
	"os"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

const showHelp = "COMMAND and ARG are a protected command line without bot-sessions and its -C options, such as submit 12, issue --title T --body-file body.md or build 12. show prints each title and body that the command sends, with its repository, labels, blockers, parent, issue and base branch, and the body in a fenced code block. For build N, approve N and N, show prints the plan in plans/N.draft.md as bot-sessions render-plan printed it. show then marks each draft as shown. While the title, body, details and plan stay as they are, the run tool lets the command run without checking the chat. show refuses to mark drafts that are longer than 10,000 characters in all, which Claude Code cuts. Show each such draft in chat, with the body in a fenced code block and the plan as bot-sessions render-plan printed it."

func newShowCmd(e *env) *cobra.Command {
	const summary = "show the title and body that a protected command sends, or the plan that it approves, and mark them as shown"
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
	text := approval.ShowText(drafts)
	// A draft that changed after the hook showed it would be marked as shown
	// unseen.
	if e.approved != nil && e.approved.Prompt != text {
		fmt.Fprintln(stderr, "bot-sessions show: the drafts changed after the hook showed them in chat, so show didn't mark them as shown; call the run tool again")
		return 1
	}
	fmt.Fprint(stdout, text)
	if n := len([]rune(text)); n > approval.MaxShown {
		fmt.Fprintf(stderr, "bot-sessions show: the drafts are %d characters long, and Claude Code shows at most %d, so show didn't mark them as shown. Show each draft in chat, with the body in a fenced code block and the plan as bot-sessions render-plan printed it.\n", n, approval.MaxShown)
		return 1
	}
	code := 0
	for _, d := range drafts {
		if err := approval.RecordShown(e.dir, d); err != nil {
			fmt.Fprintf(stderr, "bot-sessions show: %v\n", err)
			code = 1
		}
	}
	return code
}
