package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/spf13/cobra"
)

func newRefreshCmd(e *env) *cobra.Command {
	var opts refreshOptions
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(refreshSynopsis, "bot-sessions "),
		Short:       refreshSummary,
		Long:        refreshSummary + "\n\n" + refreshHelp,
		Args:        cobra.NoArgs,
		Annotations: withoutApproval(toolsAnnotation("git", "gh")),
	}
	cmd.RunE = runE(func(_ []string, stdout, stderr io.Writer) int {
		opts.intervalSet = cmd.Flags().Changed("interval")
		return e.runRefresh(opts, stdout, stderr)
	})
	flags := cmd.Flags()
	flags.DurationVar(&opts.interval, "interval", refreshInterval, "wait `DURATION` between the background refresh's passes, such as 30s, 2m or 1h30m; the local copy keeps it")
	flags.BoolVar(&opts.stop, "stop", false, "stop the background refresh, and leave the local copy as it is")
	flags.BoolVar(&opts.log, "log", false, "print the background refresh's log")
	// The process that refresh starts runs the refresh loop with --poll.
	flags.BoolVar(&opts.poll, "poll", false, "run the background refresh")
	_ = flags.MarkHidden("poll")
	return cmd
}

const refreshSummary = "keep the local copy of GitHub that bot-sessions reads current"

const refreshHelp = `bot-sessions reads issues, pull requests and CI checks from a local copy of GitHub instead of the network. The copy is one database for the account, bot-sessions.db in the bot-sessions folder of the user's cache folder, and every clone of every repository shares it.

refresh adds this clone's repository to the copy, refreshes the copy once in the terminal, and starts the background refresh when it is not running. The background refresh asks GitHub every 2 minutes, or at the interval that --interval saved, whether each repository's issues, pull requests and CI runs changed, and reads only what changed. It also reads each open pull request again while GitHub is still checking it for conflicts. It runs until refresh --stop or until the computer restarts. Each read starts it again when it is not running, and the first read of a repository waits until the copy holds it. bot-sessions status leaves it stopped, and reads the copy as it is. It writes its output and errors to refresh.log, next to the database. A background refresh that finds a local copy from a newer bot-sessions starts the installed bot-sessions in its place, and its log names the restart.

--interval DURATION sets how long the background refresh waits between its passes. DURATION is a Go duration, such as 30s, 2m or 1h30m. The copy keeps the interval, and a running refresh uses it after its current wait.

With --stop, refresh stops the background refresh, and the copy stays as it is.

With --log, refresh prints the background refresh's log.`

const refreshSynopsis = "bot-sessions refresh [--interval DURATION | --stop | --log]"

const refreshUsage = "usage: " + refreshSynopsis

// refreshInterval is how long the background refresh waits between its
// passes when the copy lacks a saved interval.
const refreshInterval = 2 * time.Minute

const (
	refreshLog  = "refresh.log"
	refreshLock = "refresh.lock"
)

// A starting background refresh tries the lock lockTries times, lockRetry
// apart, before it decides that another refresh holds it.
const (
	lockTries = 5
	lockRetry = 50 * time.Millisecond
)

type refreshOptions struct {
	stop, log, poll bool
	interval        time.Duration
	intervalSet     bool
}

func (e *env) runRefresh(opts refreshOptions, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions refresh: %v\n", err)
		return 1
	}
	switch {
	case opts.poll:
		return e.refreshLoop(stdout, stderr)
	case opts.stop && opts.log, (opts.stop || opts.log) && opts.intervalSet:
		fmt.Fprintf(stderr, "bot-sessions refresh: --interval, --stop and --log go alone\n%s\n", refreshUsage)
		return 2
	case opts.intervalSet && opts.interval <= 0:
		fmt.Fprintf(stderr, "bot-sessions refresh: --interval %s isn't more than 0\n%s\n", opts.interval, refreshUsage)
		return 2
	case opts.log:
		return e.printRefreshLog(stdout, stderr)
	case opts.stop:
		return e.stopRefresher(stdout, stderr)
	}
	root, err := e.startRoot()
	if err != nil {
		return fail(err)
	}
	r, err := e.cloneRepo(root, e.upstreamRemote(root))
	if err != nil {
		return fail(err)
	}
	db, err := e.openCopy()
	if err != nil {
		return fail(err)
	}
	defer db.Close()
	if err := db.Track(r); err != nil {
		return fail(err)
	}
	if opts.intervalSet {
		if err := db.SetInterval(opts.interval); err != nil {
			return fail(err)
		}
	}
	code := 0
	if err := e.refresher(db).Pass(context.Background()); err != nil {
		fmt.Fprintf(stderr, "bot-sessions refresh: %v\n", err)
		code = 1
	} else {
		fmt.Fprintf(stdout, "refreshed the local copy of %s\n", r)
	}
	pid, started, err := e.ensureRefresher()
	log, _ := e.copyPath(refreshLog)
	switch {
	case err != nil:
		return fail(err)
	case started:
		fmt.Fprintf(stdout, "started the background refresh as process %d; its log is %s\n", pid, log)
	default:
		fmt.Fprintf(stdout, "the background refresh runs as process %d; its log is %s\n", pid, log)
	}
	return code
}

// refresher refreshes db through e's gh.
func (e *env) refresher(db *ghcopy.DB) ghcopy.Refresher {
	return ghcopy.Refresher{DB: db, GH: e.gh, Now: e.now}
}

// copyPath is the file name in the folder that holds the copy.
func (e *env) copyPath(name string) (string, error) {
	dir, err := e.copyDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// openCopy opens the account's copy. The caller closes it.
func (e *env) openCopy() (*ghcopy.DB, error) {
	path, err := e.copyPath(ghcopy.FileName)
	if err != nil {
		return nil, err
	}
	return ghcopy.Open(path)
}

// cloneRepo is the repository of the clone's remote. Under localOnly it
// reads the remote's URL from git's files, and names the repository as the
// local copy spells it.
func (e *env) cloneRepo(root, remote string) (ghcopy.Repo, error) {
	if e.localOnly {
		db, err := e.openCopy()
		if err != nil {
			return ghcopy.Repo{}, err
		}
		defer db.Close()
		f, err := e.files()
		if err != nil {
			return ghcopy.Repo{}, err
		}
		return copiedRepo(db, f, remote)
	}
	host, repo, err := e.ghRepo(e, root, remote)
	return ghcopy.Repo{Host: host, Name: strings.TrimPrefix(repo, host+"/")}, err
}

// copiedRepo names the repository of remote in f from the local copy's rows
// in db, without git or ssh. A row on the URL's own host comes first.
// An SSH host can be an alias from the SSH config, so a single row with the
// same owner/name on another host counts too. Rows on several other hosts
// leave the repository unknown.
func copiedRepo(db *ghcopy.DB, f *git.Files, remote string) (ghcopy.Repo, error) {
	raw, err := f.RemoteURL(remote)
	if err != nil {
		return ghcopy.Repo{}, err
	}
	host, nwo, _, ok := git.ParseURL(raw)
	if !ok {
		return ghcopy.Repo{}, fmt.Errorf("the %s remote's URL %q names no GitHub repository", remote, raw)
	}
	// GitHub serves SSH on port 443 from ssh.github.com.
	if host == "ssh.github.com" {
		host = "github.com"
	}
	repos, err := db.Repos()
	if err != nil {
		return ghcopy.Repo{}, err
	}
	var others []ghcopy.Repo
	for _, s := range repos {
		if !strings.EqualFold(s.Name, nwo) {
			continue
		}
		if strings.EqualFold(s.Host, host) {
			return s.Repo, nil
		}
		others = append(others, s.Repo)
	}
	switch len(others) {
	case 0:
		return ghcopy.Repo{}, fmt.Errorf("the local copy lacks %s; run bot-sessions refresh", nwo)
	case 1:
		return others[0], nil
	}
	var hosts []string
	for _, r := range others {
		hosts = append(hosts, r.Host)
	}
	return ghcopy.Repo{}, fmt.Errorf("the local copy holds %s on %s, and the %s remote's host %s is none of them; set the remote's URL to one of them", nwo, strings.Join(hosts, " and "), remote, host)
}

// refresherRunning reports whether a background refresh holds the lock.
func (e *env) refresherRunning() (bool, error) {
	path, err := e.copyPath(refreshLock)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	unlock, busy, err := tryLock(path)
	if err != nil {
		return false, err
	}
	if !busy {
		unlock()
	}
	return busy, nil
}

// ensureRefresher starts the background refresh when none runs, and
// returns the process that runs. A second refresh that two commands start
// at once finds the lock taken and exits.
func (e *env) ensureRefresher() (pid int, started bool, err error) {
	running, err := e.refresherRunning()
	if err != nil {
		return 0, false, err
	}
	if running {
		db, err := e.openCopy()
		if err != nil {
			return 0, false, err
		}
		defer db.Close()
		m, err := db.Meta()
		return m.PID, false, err
	}
	pid, _, err = e.startRefresher(e, false)
	if err != nil {
		return 0, false, fmt.Errorf("can't start the background refresh: %v", err)
	}
	return pid, true, nil
}

// defaultStartRefresher starts bot-sessions refresh --poll as a process
// that outlives this one. Its output goes to the refresh log.
func defaultStartRefresher(e *env, restarted bool) (int, time.Time, error) {
	self, err := e.selfPath()
	if err != nil {
		return 0, time.Time{}, err
	}
	dir, err := e.copyDir()
	if err != nil {
		return 0, time.Time{}, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, time.Time{}, err
	}
	log, err := os.OpenFile(filepath.Join(dir, refreshLog), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return 0, time.Time{}, err
	}
	defer log.Close()
	null, err := os.Open(os.DevNull)
	if err != nil {
		return 0, time.Time{}, err
	}
	defer null.Close()
	cmd, err := startDetached(func() *exec.Cmd {
		cmd := exec.Command(self, "refresh", "--poll")
		cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = dir, null, log, log
		cmd.Env = restartEnv(restarted)
		return cmd
	})
	if err != nil {
		return 0, time.Time{}, err
	}
	started := time.Now()
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, started, nil
}

// restartedEnv marks a background process that a process with an older
// bot-sessions started in its place. When the installed binary is still
// older than the copy, a second restart would repeat without end.
const restartedEnv = "BOT_SESSIONS_RESTARTED"

// restartEnv is this process's environment for a background process, with
// restartedEnv set only when restarted.
func restartEnv(restarted bool) []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(strings.ToUpper(kv), restartedEnv+"=")
	})
	if restarted {
		env = append(env, restartedEnv+"=1")
	}
	return env
}

// refreshLoop is the background refresh. It holds the lock while it runs,
// so that one refresh runs for the account, and exits when refresh --stop
// clears its record. On a copy from a newer bot-sessions it starts the
// installed bot-sessions in its place.
func (e *env) refreshLoop(stdout, stderr io.Writer) int {
	stdout = &timeWriter{w: stdout, now: e.now}
	stderr = &timeWriter{w: stderr, now: e.now}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions refresh: %v\n", err)
		return 1
	}
	path, err := e.copyPath(refreshLock)
	if err != nil {
		return fail(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fail(err)
	}
	// Each read and doctor take the lock for a moment to see whether a
	// refresh runs, so a lock taken now may free itself at once.
	var unlock func()
	busy := true
	for try := 0; busy && try < lockTries; try++ {
		if try > 0 && !e.sleep(context.Background(), lockRetry) {
			return 0
		}
		if unlock, busy, err = tryLock(path); err != nil {
			return fail(err)
		}
	}
	if busy {
		fmt.Fprintln(stdout, "another background refresh runs; this one exits")
		return 0
	}
	release := sync.OnceFunc(unlock)
	defer release()
	var ne *ghcopy.NewerError
	db, err := e.openCopy()
	if errors.As(err, &ne) {
		return e.restartRefresher(ne, release, stdout, stderr)
	}
	if err != nil {
		return fail(err)
	}
	closeDB := sync.OnceFunc(func() { db.Close() })
	defer closeDB()
	pid := os.Getpid()
	if err := db.SetRefresher(pid, e.now()); err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "the background refresh started as process %d\n", pid)
	// A restart that reached a current copy is done, and a later newer copy
	// may restart this process too.
	e.restarted = false
	for {
		// A newer bot-sessions's rebuild clears the meta row too, so the
		// version comes first.
		if err := db.CheckVersion(); errors.As(err, &ne) {
			closeDB()
			return e.restartRefresher(ne, release, stdout, stderr)
		} else if err != nil {
			return fail(err)
		}
		m, err := db.Meta()
		if err != nil {
			return fail(err)
		}
		if m.PID != pid {
			fmt.Fprintln(stdout, "the background refresh was stopped; this one exits")
			return 0
		}
		if err := e.refresher(db).Pass(context.Background()); err != nil {
			fmt.Fprintf(stderr, "bot-sessions refresh: %v\n", err)
		}
		wait := m.Interval
		if wait <= 0 {
			wait = e.refreshInterval
		}
		if !e.sleep(context.Background(), wait) {
			return 0
		}
	}
}

// restartRefresher starts the installed bot-sessions's background refresh
// in place of this one, which met a copy from a newer bot-sessions. release
// frees the lock first, so that the new process can take it. A refresh
// that a restart started exits instead, because the installed binary is
// older than the copy too.
func (e *env) restartRefresher(ne *ghcopy.NewerError, release func(), stdout, stderr io.Writer) int {
	if e.restarted {
		fmt.Fprintf(stderr, "bot-sessions refresh: %v\n", ne)
		return 1
	}
	fmt.Fprintf(stdout, "the local copy has schema version %d, and this bot-sessions has schema version %d; starting the installed bot-sessions in its place\n", ne.Copy, ne.Binary)
	release()
	pid, _, err := e.startRefresher(e, true)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions refresh: can't start the background refresh: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "started the background refresh as process %d; this one exits\n", pid)
	return 0
}

// stopRefresher clears the background refresh's record, which makes it
// exit, and ends its process.
func (e *env) stopRefresher(stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions refresh: %v\n", err)
		return 1
	}
	running, err := e.refresherRunning()
	if err != nil {
		return fail(err)
	}
	if !running {
		fmt.Fprintln(stdout, "the background refresh is not running")
		return 0
	}
	db, err := e.openCopy()
	if err != nil {
		return fail(err)
	}
	defer db.Close()
	m, err := db.Meta()
	if err != nil {
		return fail(err)
	}
	// A refresh that holds the lock records itself at once. A record that
	// names no live process is one that a refresh which just took the lock
	// has yet to replace, and its process id may belong to another program.
	if m.PID == 0 || !e.processAlive(m.PID, m.Started) {
		return fail(errors.New("the background refresh is starting; run refresh --stop again"))
	}
	if err := db.ClearRefresher(m.PID); err != nil {
		return fail(err)
	}
	if err := e.killProcess(m.PID); err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "stopped the background refresh, process %d\n", m.PID)
	return 0
}

// defaultKillProcess ends process pid.
func defaultKillProcess(pid int) error {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return proc.Kill()
}

// printRefreshLog copies the background refresh's log to stdout.
func (e *env) printRefreshLog(stdout, stderr io.Writer) int {
	path, err := e.copyPath(refreshLog)
	if err == nil {
		var f *os.File
		f, err = os.Open(path)
		if errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintln(stdout, "the background refresh has written no log")
			return 0
		}
		if err == nil {
			_, err = io.Copy(stdout, f)
			f.Close()
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions refresh: %v\n", err)
		return 1
	}
	return 0
}

// localCopy opens the copy for the repository of the clone's remote, adds
// that repository as tracked, and starts the background refresh when it is
// not running. When the copy lacks the repository, localCopy fills it in
// the foreground, because a running background refresh reaches it only at
// its next pass. The caller closes the copy.
func localCopy(e *env, root, remote string) (*ghcopy.DB, ghcopy.Repo, error) {
	r, err := e.cloneRepo(root, remote)
	if err != nil {
		return nil, r, err
	}
	db, err := e.openCopy()
	if err != nil {
		return nil, r, err
	}
	if _, err := e.prepareCopy(db, r); err != nil {
		db.Close()
		return nil, r, err
	}
	return db, r, nil
}

// readOnlyCopy opens the copy for the repository of the clone's remote, as
// it is. It neither tracks the repository nor starts the background
// refresh, and it fails when the copy lacks the repository. The first call
// on e writes a notice when the background refresh is stopped. The caller
// closes the copy.
func readOnlyCopy(e *env, root, remote string) (*ghcopy.DB, ghcopy.Repo, error) {
	db, err := e.openCopy()
	if err != nil {
		return nil, ghcopy.Repo{}, err
	}
	// Under localOnly, root is the main worktree of e.dir's repository.
	f, err := e.files()
	if err != nil {
		db.Close()
		return nil, ghcopy.Repo{}, err
	}
	r, err := copiedRepo(db, f, remote)
	if err != nil {
		db.Close()
		return nil, r, err
	}
	filled, err := db.Filled(r)
	if err == nil && !filled {
		err = fmt.Errorf("the local copy lacks %s; run bot-sessions refresh", r)
	}
	if err != nil {
		db.Close()
		return nil, r, err
	}
	if !e.stoppedNoticed {
		e.stoppedNoticed = true
		if running, err := e.refresherRunning(); err == nil && !running {
			fmt.Fprintln(e.notices, "bot-sessions: the background refresh isn't running, so the local copy stays as it is; run bot-sessions refresh to start it")
		}
	}
	return db, r, nil
}

// prepareCopy tracks r, starts the background refresh, and fills r when the
// copy lacks it. filled reports whether it filled r.
func (e *env) prepareCopy(db *ghcopy.DB, r ghcopy.Repo) (filled bool, err error) {
	if err := db.Track(r); err != nil {
		return false, err
	}
	if _, _, err := e.ensureRefresher(); err != nil {
		fmt.Fprintf(e.notices, "bot-sessions: %v; the local copy stays as it is until bot-sessions refresh runs\n", err)
	}
	ok, err := db.Filled(r)
	if err != nil || ok {
		return false, err
	}
	fmt.Fprintf(e.notices, "bot-sessions: filling the local copy of %s; later reads use it at once\n", r)
	return true, e.refresher(db).Repo(context.Background(), r)
}

// withNumbers runs read on the copy of the clone's remote's repository,
// after it reads from GitHub each of the numbers that the copy lacks, such
// as an issue filed after the last refresh. When GitHub can't answer, read
// still answers from the copy, and a read that needs the number fails with
// the number that the copy lacks.
func withNumbers[T any](e *env, root, remote string, numbers []int, read func(db *ghcopy.DB, r ghcopy.Repo) (T, error)) (T, error) {
	// Under localOnly, a number that the copy lacks stays missing.
	if e.localOnly {
		return withCopy(e, root, remote, read)
	}
	return withCopy(e, root, remote, func(db *ghcopy.DB, r ghcopy.Repo) (T, error) {
		missing, err := db.Missing(r, numbers)
		if err != nil {
			return *new(T), err
		}
		// Only GitHub's failure leaves the read to answer from the copy. A
		// failed save is the copy's own failure.
		var fetch *ghcopy.FetchError
		err = e.refresher(db).Update(context.Background(), r, missing)
		switch {
		case errors.As(err, &fetch):
			fmt.Fprintf(e.notices, "bot-sessions: can't read %s from GitHub: %v\n", refs(missing), err)
		case err != nil:
			return *new(T), err
		}
		return read(db, r)
	})
}

// withCopy runs read on the copy of the clone's remote's repository.
func withCopy[T any](e *env, root, remote string, read func(db *ghcopy.DB, r ghcopy.Repo) (T, error)) (T, error) {
	open := e.localCopy
	if e.localOnly {
		open = readOnlyCopy
	}
	db, r, err := open(e, root, remote)
	if err != nil {
		return *new(T), err
	}
	defer db.Close()
	return read(db, r)
}

// defaultCheckCopy refreshes the local copy of the remote's repository in
// the foreground. Each decision reads that repository only, so a repository
// that its items reference stays with the background refresh. A decision
// from an old copy could merge or approve against a change that the copy
// misses, so a failure fails the decision.
func defaultCheckCopy(e *env, root, remote string) error {
	r, err := e.cloneRepo(root, remote)
	if err != nil {
		return err
	}
	db, err := e.openCopy()
	if err != nil {
		return err
	}
	defer db.Close()
	filled, err := e.prepareCopy(db, r)
	if err != nil || filled {
		return err
	}
	if err := e.refresher(db).Repo(context.Background(), r); err != nil {
		return fmt.Errorf("checking GitHub for changes: %v", err)
	}
	return nil
}

// copyTarget names numbers that a write touched in a repository: OWNER/NAME,
// HOST/OWNER/NAME, or "" for the upstream remote's repository.
type copyTarget struct {
	repo    string
	numbers []int
}

// defaultUpdateCopy reads each target's numbers from GitHub into the local
// copy, and then each issue in the same repository that a pull request among
// them closes, because a pull request's new body can close another issue.
// A repository as OWNER/NAME is on the upstream remote's host.
func defaultUpdateCopy(e *env, root string, targets []copyTarget) error {
	db, err := e.openCopy()
	if err != nil {
		return err
	}
	defer db.Close()
	resolve := e.copyRepos(root)
	var errs []error
	byRepo := map[ghcopy.Repo][]int{}
	for _, t := range targets {
		r, err := resolve(t.repo)
		if err != nil {
			if !slices.Contains(errs, err) {
				errs = append(errs, err)
			}
			continue
		}
		for _, n := range t.numbers {
			if n > 0 && !slices.Contains(byRepo[r], n) {
				byRepo[r] = append(byRepo[r], n)
			}
		}
	}
	repos := slices.SortedFunc(maps.Keys(byRepo), func(a, b ghcopy.Repo) int { return strings.Compare(a.String(), b.String()) })
	for _, r := range repos {
		if err := e.updateWithClosings(db, r, byRepo[r]); err != nil {
			errs = append(errs, fmt.Errorf("%s: %v", r, err))
		}
	}
	return errors.Join(errs...)
}

// copyRepos returns a function that names the local copy's repository for a
// copyTarget's repo. The upstream remote in the clone at root gives the
// host of OWNER/NAME, and the repository for "".
func (e *env) copyRepos(root string) func(repo string) (ghcopy.Repo, error) {
	upstream, upErr := ghcopy.Repo{}, errors.New("no clone names the repository")
	if root != "" {
		upstream, upErr = e.cloneRepo(root, e.upstreamRemote(root))
	}
	return func(repo string) (ghcopy.Repo, error) {
		switch parts := strings.Split(repo, "/"); len(parts) {
		case 3:
			return ghcopy.Repo{Host: parts[0], Name: parts[1] + "/" + parts[2]}, nil
		case 2:
			r := ghcopy.Repo{Host: "github.com", Name: repo}
			if upErr == nil {
				r.Host = upstream.Host
			}
			return r, nil
		}
		return upstream, upErr
	}
}

// updateWithClosings reads numbers in r from GitHub into db, and then each
// issue in r that a pull request among them closes.
func (e *env) updateWithClosings(db *ghcopy.DB, r ghcopy.Repo, numbers []int) error {
	f := e.refresher(db)
	if err := f.Update(context.Background(), r, numbers); err != nil {
		return err
	}
	closings, err := db.PullRequestClosings(r, numbers)
	if err != nil {
		return err
	}
	var closed []int
	for _, issues := range closings {
		for _, n := range issues {
			if !slices.Contains(numbers, n) && !slices.Contains(closed, n) {
				closed = append(closed, n)
			}
		}
	}
	slices.Sort(closed)
	return f.Update(context.Background(), r, closed)
}

// afterWrite updates the local copy with the numbers that command's write
// touched. A failure only warns, because the write already happened.
func (e *env) afterWrite(stderr io.Writer, command, root string, targets []copyTarget) {
	if err := e.updateCopy(e, root, targets); err != nil {
		fmt.Fprintf(stderr, "bot-sessions %s: warning: updating the local copy: %v\n", command, err)
	}
}

// copyChecks are doctor's checks of the local copy: one for each repository
// whose last refresh failed, and one when the background refresh is not
// running. A tracked repository's failure fails. A referenced repository's
// failure only warns, because no decision reads that repository. A stopped
// refresh warns, because the next read starts it. A missing copy passes,
// because the first read fills it.
func (e *env) copyChecks() []doctorCheck {
	const name = "local copy"
	fix := []string{"bot-sessions refresh"}
	path, err := e.copyPath(ghcopy.FileName)
	if err != nil {
		return []doctorCheck{{mark: markFail, name: name, text: err.Error()}}
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return []doctorCheck{{mark: markOK, name: name, text: ghcopy.FileName + " is missing, and the first read fills it"}}
	}
	db, err := ghcopy.Open(path)
	if err != nil {
		return []doctorCheck{{mark: markFail, name: name, text: err.Error()}}
	}
	defer db.Close()
	repos, err := db.Repos()
	if err != nil {
		return []doctorCheck{{mark: markFail, name: name, text: err.Error()}}
	}
	var checks []doctorCheck
	for _, r := range repos {
		if r.Error == "" {
			continue
		}
		c := doctorCheck{mark: markFail, name: name, text: "the last refresh of " + r.String() + " failed: " + r.Error, fixes: fix}
		if !r.Tracked {
			c = doctorCheck{mark: markWarn, name: name, text: "the last refresh of " + r.String() + ", which only another repository's issues name, failed: " + r.Error + "; its issues' states stay as they were"}
		}
		checks = append(checks, c)
	}
	running, err := e.refresherRunning()
	switch {
	case err != nil:
		checks = append(checks, doctorCheck{mark: markFail, name: name, text: err.Error()})
	case !running:
		checks = append(checks, doctorCheck{mark: markWarn, name: name, text: "the background refresh is not running, and the next read starts it", fixes: fix})
	}
	if len(checks) > 0 {
		return checks
	}
	m, err := db.Meta()
	if err != nil {
		return []doctorCheck{{mark: markFail, name: name, text: err.Error()}}
	}
	return []doctorCheck{{mark: markOK, name: name, text: fmt.Sprintf("the background refresh runs as process %d, and each repository's last refresh succeeded", m.PID)}}
}
