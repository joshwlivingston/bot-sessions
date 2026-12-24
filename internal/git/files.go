package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// Files reads git's own files for one repository, instead of starting git,
// which takes 45 to 110 ms on Windows. OpenFiles reads the common directory
// and the config once, and the methods reuse them. Paths have forward
// slashes, as git prints them. They keep the symbolic links and short names
// of the folder that OpenFiles was given, because resolving them takes a
// file system call for each folder in the path, and a read needs no
// resolved path.
type Files struct {
	// Common is the absolute path to the Git common directory.
	Common string
	config configFile
	// realCommon is Common without symbolic links, or "" before Holds needs
	// it.
	realCommon string
}

// errNotRepository is the error that OpenFiles returns for a folder outside
// a Git repository, as CommonDir and WorktreePaths do.
var errNotRepository = errors.New("not inside a Git repository")

// OpenFiles reads the common directory and the config of the repository
// that holds dir. The config is the repository's own file only, without the
// global config and included files.
func OpenFiles(dir string) (*Files, error) {
	common, err := commonDir(dir)
	if err != nil {
		return nil, err
	}
	config, err := readConfig(common)
	if err != nil {
		return nil, err
	}
	return &Files{Common: common, config: config}, nil
}

// commonDir finds the common directory of the repository that holds dir.
func commonDir(dir string) (string, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(d); err != nil {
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

// WorktreePaths lists the repository's worktrees, the main one first, as
// Git.WorktreePaths does.
func (f *Files) WorktreePaths() ([]string, error) {
	// git worktree list sorts the linked worktrees by path, ignoring case
	// when core.ignorecase is set.
	type linked struct{ path, head string }
	var worktrees []linked
	entries, err := os.ReadDir(filepath.Join(f.Common, "worktrees"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	bare := f.config.flag("core", "bare")
	for _, entry := range entries {
		admin := filepath.Join(f.Common, "worktrees", entry.Name())
		gitFile, err := readPointer(filepath.Join(admin, "gitdir"), "")
		if err != nil {
			continue
		}
		var head []byte
		// Only a bare repository picks its main worktree by HEAD.
		if bare {
			head, _ = os.ReadFile(filepath.Join(admin, "HEAD"))
		}
		worktrees = append(worktrees, linked{filepath.ToSlash(filepath.Dir(gitFile)), strings.TrimSpace(string(head))})
	}
	ignoreCase := f.config.flag("core", "ignorecase")
	slices.SortFunc(worktrees, func(a, b linked) int {
		if ignoreCase {
			return strings.Compare(strings.ToLower(a.path), strings.ToLower(b.path))
		}
		return strings.Compare(a.path, b.path)
	})
	if !bare {
		paths := []string{f.mainOf()}
		for _, w := range worktrees {
			paths = append(paths, w.path)
		}
		return paths, nil
	}
	head, err := os.ReadFile(filepath.Join(f.Common, "HEAD"))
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

// MainWorktree is the first path that WorktreePaths lists. Outside a bare
// repository, it reads no worktree's files.
func (f *Files) MainWorktree() (string, error) {
	if !f.config.flag("core", "bare") {
		return f.mainOf(), nil
	}
	paths, err := f.WorktreePaths()
	if err != nil {
		return "", err
	}
	return paths[0], nil
}

// mainOf is the main worktree of a repository that isn't bare. git cuts
// /.git from the common directory, and keeps any other name, such as the
// folder that --separate-git-dir names.
func (f *Files) mainOf() string {
	main, _ := strings.CutSuffix(f.Common, "/.git")
	return main
}

// Holds reports whether dir is the top folder of one of the repository's
// worktrees. For a linked worktree, it reads only dir's .git file in the
// common case. It reads the commondir file that the .git file names, and
// resolves symbolic links, only when the paths differ without them.
func (f *Files) Holds(dir string) bool {
	dotGit := filepath.Join(filepath.Clean(dir), ".git")
	var common string
	gitDir, err := readPointer(dotGit, "gitdir: ")
	switch err {
	case nil:
		// A linked worktree's gitdir is <common>/worktrees/<id>.
		if filepath.Base(filepath.Dir(gitDir)) == "worktrees" && f.same(filepath.Dir(filepath.Dir(gitDir))) {
			return true
		}
		if rel, err := readPointer(filepath.Join(gitDir, "commondir"), ""); err == nil {
			common = rel
		} else {
			common = gitDir
		}
	default:
		// A main worktree's .git is the common directory. A bare folder,
		// or the common directory itself, lacks a .git and is no worktree.
		if info, err := os.Stat(dotGit); err != nil || !info.IsDir() {
			return false
		}
		common = dotGit
	}
	if f.same(common) {
		return true
	}
	if f.realCommon == "" {
		f.realCommon, _ = filepath.EvalSymlinks(filepath.FromSlash(f.Common))
	}
	real, err := filepath.EvalSymlinks(common)
	return err == nil && f.realCommon != "" && equalPaths(real, f.realCommon)
}

// same reports whether common names f.Common without resolving links.
func (f *Files) same(common string) bool {
	return equalPaths(common, f.Common)
}

// equalPaths reports whether a and b name the same path, ignoring case on
// Windows.
func equalPaths(a, b string) bool {
	a, b = filepath.Clean(filepath.FromSlash(a)), filepath.Clean(filepath.FromSlash(b))
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

// Remotes lists the repository's remotes, sorted, as Git.Remotes does.
func (f *Files) Remotes() []string {
	var remotes []string
	for _, e := range f.config {
		// A [remote] section without a name, such as remote.pushDefault,
		// names no remote.
		if e.section == "remote" && e.subsection != "" && !slices.Contains(remotes, e.subsection) {
			remotes = append(remotes, e.subsection)
		}
	}
	slices.Sort(remotes)
	return remotes
}

// GhDefault reports whether gh picks the repository at UpstreamRemote when
// a command names none. gh picks a remote that gh repo set-default marked
// with gh-resolved first, and ranks a remote named github above origin.
func (f *Files) GhDefault() bool {
	for _, e := range f.config {
		if e.section == "remote" && e.key == "gh-resolved" {
			return false
		}
	}
	remotes := f.Remotes()
	return slices.Contains(remotes, "upstream") || !slices.Contains(remotes, "github")
}

// RemoteURL is remote's first URL. It leaves out the url.<base>.insteadOf
// rewrites that git remote get-url applies.
func (f *Files) RemoteURL(remote string) (string, error) {
	for _, e := range f.config {
		if e.section == "remote" && e.subsection == remote && e.key == "url" {
			return e.value, nil
		}
	}
	return "", fmt.Errorf("the clone lacks a URL for the %s remote; add the remote or fix its name", remote)
}

// UpstreamRemote is upstream when the repository has that remote, and
// origin otherwise, as Git.UpstreamRemote does.
func (f *Files) UpstreamRemote() string {
	if slices.Contains(f.Remotes(), "upstream") {
		return "upstream"
	}
	return "origin"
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
