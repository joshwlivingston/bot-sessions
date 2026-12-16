//go:build !windows

package main

// endClaude ends rec's Claude Code and leaves the wrapper running. Claude
// Code doesn't lead a process group, so the runner ends only its process.
func (e *env) endClaude(rec sessionRecord) error {
	return e.newRunner(e).End(rec.ClaudePID, rec.Started)
}
