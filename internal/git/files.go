package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// The Files functions read git's own files instead of starting git, which
// takes 45 to 110 ms on Windows. Each returns paths with forward slashes, as
// git prints them.

// errNotRepository is the error that the Files functions return for a folder
// outside a Git repository, as CommonDir and WorktreePaths do.
var errNotRepository = errors.New("not inside a Git repository")

// FilesCommonDir is the absolute path to the Git common directory for the
// repository that holds dir, as CommonDir prints it.
func FilesCommonDir(dir string) (string, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	// git prints the real path, without symbolic links.
	if d, err = filepath.EvalSymlinks(d); err != nil {
		return "", err
	}
	for {
		if common, ok, err := commonDirAt(d); ok || err != nil {
			return filepath.ToSlash(common), err
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", errNotRepository
		}
		d = parent
	}
}

// commonDirAt reads the common directory of the repository whose top folder
// is d. ok is false when d holds no repository.
func commonDirAt(d string) (common string, ok bool, err error) {
	dotGit := filepath.Join(d, ".git")
	info, err := os.Stat(dotGit)
	switch {
	case err == nil && info.IsDir():
		return dotGit, true, nil
	case err == nil:
		gitDir, err := readPointer(dotGit, "gitdir: ")
		if err != nil {
			return "", true, err
		}
		// A linked worktree's gitdir names the common directory in its
		// commondir file. A submodule's gitdir is its own common directory.
		if rel, err := readPointer(filepath.Join(gitDir, "commondir"), ""); err == nil {
			return rel, true, nil
		}
		return gitDir, true, nil
	}
	if isBare(d) {
		return d, true, nil
	}
	return "", false, nil
}

// readPointer reads the one-line file at path, cuts prefix, and resolves
// the path that remains against the file's folder.
func readPointer(path, prefix string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	line, ok := strings.CutPrefix(strings.TrimSpace(string(b)), prefix)
	if !ok {
		return "", fmt.Errorf("%s lacks %q", path, prefix)
	}
	p := filepath.FromSlash(line)
	if !filepath.IsAbs(p) {
		p = filepath.Join(filepath.Dir(path), p)
	}
	return filepath.Clean(p), nil
}

// isBare reports whether d is a bare repository's folder.
func isBare(d string) bool {
	for _, name := range []string{"HEAD", "config", "objects"} {
		if _, err := os.Stat(filepath.Join(d, name)); err != nil {
			return false
		}
	}
	return true
}

// FilesWorktreePaths lists the worktrees in the repository that holds dir,
// the main one first, as WorktreePaths does.
func FilesWorktreePaths(dir string) ([]string, error) {
	common, err := FilesCommonDir(dir)
	if err != nil {
		return nil, err
	}
	config, err := readConfig(common)
	if err != nil {
		return nil, err
	}
	// git worktree list sorts the linked worktrees by path, ignoring case
	// when core.ignorecase is set.
	type linked struct{ path, head string }
	var worktrees []linked
	entries, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, entry := range entries {
		admin := filepath.Join(common, "worktrees", entry.Name())
		gitFile, err := readPointer(filepath.Join(admin, "gitdir"), "")
		if err != nil {
			continue
		}
		head, _ := os.ReadFile(filepath.Join(admin, "HEAD"))
		worktrees = append(worktrees, linked{filepath.ToSlash(filepath.Dir(gitFile)), strings.TrimSpace(string(head))})
	}
	ignoreCase := config.flag("core", "ignorecase")
	slices.SortFunc(worktrees, func(a, b linked) int {
		if ignoreCase {
			return strings.Compare(strings.ToLower(a.path), strings.ToLower(b.path))
		}
		return strings.Compare(a.path, b.path)
	})
	if !config.flag("core", "bare") {
		paths := []string{mainOf(common)}
		for _, w := range worktrees {
			paths = append(paths, w.path)
		}
		return paths, nil
	}
	head, err := os.ReadFile(filepath.Join(common, "HEAD"))
	branch, symbolic := strings.CutPrefix(strings.TrimSpace(string(head)), "ref: ")
	if err != nil || !symbolic {
		return nil, errors.New("bare repository: HEAD names no branch")
	}
	var main string
	var others []string
	for _, w := range worktrees {
		if w.head == "ref: "+branch && main == "" {
			main = w.path
		} else {
			others = append(others, w.path)
		}
	}
	if main == "" {
		return nil, fmt.Errorf("bare repository: check out %s in a worktree to hold the plan files", strings.TrimPrefix(branch, "refs/heads/"))
	}
	return append([]string{main}, others...), nil
}

// FilesMainWorktree is the main worktree of the repository that holds dir,
// as the first path that WorktreePaths lists. Outside a bare repository, it
// reads no worktree's files.
func FilesMainWorktree(dir string) (string, error) {
	common, err := FilesCommonDir(dir)
	if err != nil {
		return "", err
	}
	config, err := readConfig(common)
	if err != nil {
		return "", err
	}
	if !config.flag("core", "bare") {
		return mainOf(common), nil
	}
	paths, err := FilesWorktreePaths(dir)
	if err != nil {
		return "", err
	}
	return paths[0], nil
}

// mainOf is the main worktree of a repository that isn't bare. git cuts
// /.git from the common directory, and keeps any other name, such as the
// folder that --separate-git-dir names.
func mainOf(common string) string {
	main, _ := strings.CutSuffix(filepath.ToSlash(common), "/.git")
	return main
}

// FilesRemotes lists the remotes in the repository that holds dir, sorted,
// as Remotes does. It reads the repository's own config file only, and
// skips the global config and included files.
func FilesRemotes(dir string) ([]string, error) {
	config, err := repoConfig(dir)
	if err != nil {
		return nil, err
	}
	var remotes []string
	for _, e := range config {
		// A [remote] section without a name, such as remote.pushDefault,
		// names no remote.
		if e.section == "remote" && e.subsection != "" && !slices.Contains(remotes, e.subsection) {
			remotes = append(remotes, e.subsection)
		}
	}
	slices.Sort(remotes)
	return remotes, nil
}

// FilesRemoteURL is remote's first URL in the repository that holds dir. It
// reads the repository's own config file only, and leaves out the
// url.<base>.insteadOf rewrites that git remote get-url applies.
func FilesRemoteURL(dir, remote string) (string, error) {
	config, err := repoConfig(dir)
	if err != nil {
		return "", err
	}
	for _, e := range config {
		if e.section == "remote" && e.subsection == remote && e.key == "url" {
			return e.value, nil
		}
	}
	return "", fmt.Errorf("the clone lacks a URL for the %s remote; add the remote or fix its name", remote)
}

// FilesUpstreamRemote is upstream when the repository that holds dir has
// that remote, and origin otherwise, as UpstreamRemote does.
func FilesUpstreamRemote(dir string) string {
	if remotes, err := FilesRemotes(dir); err == nil && slices.Contains(remotes, "upstream") {
		return "upstream"
	}
	return "origin"
}

func repoConfig(dir string) (configFile, error) {
	common, err := FilesCommonDir(dir)
	if err != nil {
		return nil, err
	}
	return readConfig(common)
}

// configEntry is one key in a config file. section and key are lower case,
// because git ignores their case. subsection keeps its case.
type configEntry struct {
	section, subsection, key, value string
}

type configFile []configEntry

// get returns the key's last value, which git uses, or "".
func (c configFile) get(section, subsection, key string) string {
	value := ""
	for _, e := range c {
		if e.section == section && e.subsection == subsection && e.key == key {
			value = e.value
		}
	}
	return value
}

// flag reads a boolean key in a section without a subsection, as git does:
// true, yes, on and a nonzero number are true.
func (c configFile) flag(section, key string) bool {
	switch v := strings.ToLower(c.get(section, "", key)); v {
	case "true", "yes", "on":
		return true
	case "", "false", "no", "off":
		return false
	default:
		n, err := strconv.Atoi(v)
		return err == nil && n != 0
	}
}

// readConfig reads the config file in the common directory. Its include
// sections are skipped.
func readConfig(common string) (configFile, error) {
	b, err := os.ReadFile(filepath.Join(common, "config"))
	if err != nil {
		return nil, err
	}
	return parseConfig(string(b)), nil
}

// parseConfig reads git's config format: [section], [section "subsection"]
// and the older [section.subsection] headers, and key = value lines. A key
// without = is true. Quotes group a value, a backslash escapes the next
// character, and # and ; start a comment outside quotes. A line that ends in
// a backslash goes on to the next line.
func parseConfig(text string) configFile {
	var entries configFile
	var section, subsection string
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "[") {
			header, rest, ok := strings.Cut(line[1:], "]")
			if !ok {
				continue
			}
			section, subsection = parseHeader(header)
			line = strings.TrimSpace(rest)
		}
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		key, value, hasValue := strings.Cut(line, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		if !hasValue {
			// A key without = can still carry a comment.
			key = strings.ToLower(strings.TrimSpace(strings.FieldsFunc(key, func(r rune) bool { return r == '#' || r == ';' })[0]))
			entries = append(entries, configEntry{section, subsection, key, "true"})
			continue
		}
		for strings.HasSuffix(value, `\`) && !strings.HasSuffix(value, `\\`) && i+1 < len(lines) {
			i++
			value = value[:len(value)-1] + lines[i]
		}
		entries = append(entries, configEntry{section, subsection, key, parseValue(value)})
	}
	return entries
}

// parseHeader reads a section header without its brackets.
func parseHeader(header string) (section, subsection string) {
	name, quoted, ok := strings.Cut(header, `"`)
	if ok {
		sub := strings.TrimSuffix(quoted, `"`)
		sub = strings.NewReplacer(`\\`, `\`, `\"`, `"`).Replace(sub)
		return strings.ToLower(strings.TrimSpace(name)), sub
	}
	// The older form lowers the subsection too.
	name, sub, _ := strings.Cut(strings.ToLower(strings.TrimSpace(header)), ".")
	return name, sub
}

// parseValue reads a value after its =.
func parseValue(raw string) string {
	var b strings.Builder
	quoted := false
	// pending holds spaces that stay only when more text follows.
	pending := ""
	raw = strings.TrimLeft(raw, " \t")
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c == '"':
			quoted = !quoted
			b.WriteString(pending)
			pending = ""
		case c == '\\' && i+1 < len(raw):
			i++
			b.WriteString(pending)
			pending = ""
			switch raw[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte('\b')
			default:
				b.WriteByte(raw[i])
			}
		case !quoted && (c == '#' || c == ';'):
			return b.String()
		case !quoted && (c == ' ' || c == '\t'):
			// git writes each space or tab between words as a space.
			pending += " "
		default:
			b.WriteString(pending)
			pending = ""
			b.WriteByte(c)
		}
	}
	return b.String()
}
