package codex

const Program = "codex"

func Args(prompt string, extra ...string) []string {
	argv := append([]string{Program}, extra...)
	if prompt != "" {
		argv = append(argv, prompt)
	}
	return argv
}
