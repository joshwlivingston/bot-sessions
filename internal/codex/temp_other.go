//go:build !windows

package codex

// canGrant is true everywhere but Windows, where Codex's sandbox adds an
// access entry to each writable folder.
func canGrant(string) bool {
	return true
}
