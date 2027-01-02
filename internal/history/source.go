package history

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/git"
)

type Session struct {
	Issue           int
	Stage, Worktree string
}

func (s Session) revision(hash string) bool {
	if len(hash) != 40 && len(hash) != 64 {
		return false
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return false
	}
	out, err := (git.Git{}).Output(s.Worktree, "rev-parse", "--verify", hash+"^{commit}")
	return err == nil && strings.EqualFold(out, hash)
}

func local(path string) bool {
	return fs.ValidPath(path) && path != "." && filepath.IsLocal(path) && !strings.ContainsAny(path, "\\:")
}

func (s Session) source(e object) (string, string) {
	path := e["path"].(string)
	if !local(path) {
		return "", "invalid"
	}
	root, err := os.OpenRoot(s.Worktree)
	if err != nil {
		return "", "unreadable"
	}
	defer root.Close()
	info, err := root.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", "missing"
	}
	if err != nil || !info.Mode().IsRegular() {
		return "", "unreadable"
	}
	out, err := (git.Git{}).Cmd(s.Worktree, "--literal-pathspecs", "ls-files", "-z", "--", path).Output()
	if err != nil || string(out) != path+"\x00" {
		return "", "untracked"
	}
	f, err := root.Open(path)
	if err != nil {
		return "", "unreadable"
	}
	defer f.Close()
	digest := sha256.New()
	lines, partial := 0, false
	buf := make([]byte, 32768)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			digest.Write(buf[:n])
			lines += bytes.Count(buf[:n], []byte{'\n'})
			partial = buf[n-1] != '\n'
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", "unreadable"
		}
	}
	if partial {
		lines++
	}
	if e["last"].(int) > lines {
		return "", "changed"
	}
	return hex.EncodeToString(digest.Sum(nil)), ""
}

func (s Session) capture(m object) ([]string, error) {
	var digests []string
	for _, v := range list(m, "entries") {
		digest, state := s.source(v.(object))
		if state != "" {
			return nil, errors.New("entries need readable tracked paths and existing lines")
		}
		digests = append(digests, digest)
	}
	if hash, ok := m["commit"].(string); ok {
		if !s.revision(hash) {
			return nil, errors.New("commit needs an available full Git commit ID")
		}
		out, err := (git.Git{}).Cmd(s.Worktree, "diff-tree", "--root", "-m", "-r", "--no-renames", "--no-commit-id", "--name-only", "-z", hash).Output()
		for _, v := range list(m, "paths") {
			path := v.(string)
			if err != nil || !local(path) || !bytes.Contains(append([]byte{0}, out...), []byte("\x00"+path+"\x00")) {
				return nil, errors.New("paths must name files changed by commit")
			}
		}
	}
	return digests, nil
}

func list(m object, k string) []any { a, _ := m[k].([]any); return a }
