package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// stubBinary is the binary inside a test release's archive.
func stubBinary(version string) string {
	return "stub bot-sessions " + version + " binary\n"
}

// releaseServer serves a GitHub-like releases page with a stable release,
// v9.9.9, and a newer pre-release, v10.0.0-beta, each holding an archive for
// this system. A false goodChecksum lists the wrong checksum for each archive.
func releaseServer(t *testing.T, goodChecksum bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/tag/v9.9.9", http.StatusFound)
	})
	mux.HandleFunc("/releases.atom", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, releaseFeed("v10.0.0-beta", "v9.9.9"))
	})
	for _, version := range []string{"v9.9.9", "v10.0.0-beta"} {
		name, data := releaseArchive(t, version)
		sum := sha256.Sum256(data)
		if !goodChecksum {
			sum = sha256.Sum256([]byte("other"))
		}
		mux.HandleFunc("/releases/tag/"+version, func(w http.ResponseWriter, r *http.Request) {})
		mux.HandleFunc("/releases/download/"+version+"/"+name, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(data)
		})
		mux.HandleFunc("/releases/download/"+version+"/checksums.txt", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, "%x  bot-sessions_9.9.9_other_amd64.tar.gz\n%x  %s\n", sha256.Sum256(nil), sum, name)
		})
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// releaseFeed is a GitHub-like releases.atom feed that lists tags, newest first.
func releaseFeed(tags ...string) string {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<feed xmlns=\"http://www.w3.org/2005/Atom\">\n")
	for _, tag := range tags {
		fmt.Fprintf(&b, "  <entry>\n    <id>tag:github.com,2008:Repository/1/%s</id>\n    <link rel=\"alternate\" type=\"text/html\" href=\"https://github.com/owner/repo/releases/tag/%s\"/>\n    <title>%s</title>\n  </entry>\n", tag, tag, tag)
	}
	b.WriteString("</feed>\n")
	return b.String()
}

// emptyReleaseServer redirects /latest to the releases page, as GitHub does
// for a repository without releases.
func emptyReleaseServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases", http.StatusFound)
	})
	mux.HandleFunc("/releases", func(w http.ResponseWriter, r *http.Request) {})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// preReleaseServer serves a releases page whose feed lists only pre-releases.
// /latest redirects to the releases page, as GitHub does when every release is
// a pre-release.
func preReleaseServer(t *testing.T, feed string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases", http.StatusFound)
	})
	mux.HandleFunc("/releases", func(w http.ResponseWriter, r *http.Request) {})
	mux.HandleFunc("/releases.atom", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, feed)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// releaseArchive builds the archive that the release workflow publishes for
// this system.
func releaseArchive(t *testing.T, version string) (string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	bin := stubBinary(version)
	number := strings.TrimPrefix(version, "v")
	if runtime.GOOS == "windows" {
		zw := zip.NewWriter(&buf)
		f, err := zw.Create("bot-sessions.exe")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte(bin))
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("bot-sessions_%s_windows_%s.zip", number, runtime.GOARCH), buf.Bytes()
	}
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "bot-sessions", Mode: 0o755, Size: int64(len(bin))})
	_, _ = tw.Write([]byte(bin))
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("bot-sessions_%s_%s_%s.tar.gz", number, runtime.GOOS, runtime.GOARCH), buf.Bytes()
}

// installCmd is the command that runs the install script for this system
// against srv, installing into dir and passing args to the script.
func installCmd(srv *httptest.Server, dir string, args ...string) *exec.Cmd {
	root := filepath.Dir(testdataDir)
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell.exe", append([]string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", filepath.Join(root, "install.ps1")}, args...)...)
	} else {
		cmd = exec.Command("sh", append([]string{filepath.Join(root, "install.sh")}, args...)...)
	}
	cmd.Env = installEnv(srv, dir)
	return cmd
}

// runInstall runs the install script for this system against srv, installs
// into dir and passes args to the script.
func runInstall(t *testing.T, srv *httptest.Server, dir string, args ...string) (string, string, error) {
	t.Helper()
	return runCmd(installCmd(srv, dir, args...))
}

func runCmd(cmd *exec.Cmd) (string, string, error) {
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// installEnv is the test's environment for an install script, without
// PSModulePath. Under pwsh 7, PSModulePath names pwsh's own modules, and
// powershell.exe 5.1 then fails to load Get-FileHash.
func installEnv(srv *httptest.Server, dir string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "PSMODULEPATH=") {
			env = append(env, kv)
		}
	}
	return append(env, "BOT_SESSIONS_RELEASES_URL="+srv.URL+"/releases", "BOT_SESSIONS_INSTALL_DIR="+dir)
}

func installedBinary(dir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, "bot-sessions.exe")
	}
	return filepath.Join(dir, "bot-sessions")
}

func TestInstall(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "bin")
	stdout, stderr, err := runInstall(t, releaseServer(t, true), dir)
	stdout = strings.ReplaceAll(stdout, "\r\n", "\n")
	if err != nil {
		t.Fatalf("install failed: %v\n%s", err, stderr)
	}
	bin := installedBinary(dir)
	if got, want := readFile(t, bin), stubBinary("v9.9.9"); got != want {
		t.Errorf("installed binary = %q, want %q", got, want)
	}
	want := fmt.Sprintf("Downloading bot-sessions v9.9.9 for %s/%s\nInstalled bot-sessions v9.9.9 to %s\n%s is not on PATH; add it to run bot-sessions\n", runtime.GOOS, runtime.GOARCH, bin, dir)
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestInstallNamedTag(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "bin")
	stdout, stderr, err := runInstall(t, releaseServer(t, true), dir, "v10.0.0-beta")
	stdout = strings.ReplaceAll(stdout, "\r\n", "\n")
	if err != nil {
		t.Fatalf("install failed: %v\n%s", err, stderr)
	}
	bin := installedBinary(dir)
	if got, want := readFile(t, bin), stubBinary("v10.0.0-beta"); got != want {
		t.Errorf("installed binary = %q, want %q", got, want)
	}
	want := fmt.Sprintf("Downloading bot-sessions v10.0.0-beta for %s/%s\nInstalled bot-sessions v10.0.0-beta to %s\n", runtime.GOOS, runtime.GOARCH, bin)
	if !strings.HasPrefix(stdout, want) {
		t.Errorf("stdout = %q, want it to start with %q", stdout, want)
	}
}

func TestInstallIgnoresVersionVariable(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "bin")
	cmd := installCmd(releaseServer(t, true), dir)
	cmd.Env = append(cmd.Env, "BOT_SESSIONS_VERSION=v10.0.0-beta")
	if _, stderr, err := runCmd(cmd); err != nil {
		t.Fatalf("install failed: %v\n%s", err, stderr)
	}
	if got, want := readFile(t, installedBinary(dir)), stubBinary("v9.9.9"); got != want {
		t.Errorf("installed binary = %q, want %q", got, want)
	}
}

// TestInstallNamedTagThenNewest runs the documented named-release command and
// then the newest-release command in one shell, with the local script in place
// of the URL.
func TestInstallNamedTagThenNewest(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "bin")
	root := filepath.Dir(testdataDir)
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		script := strings.ReplaceAll(filepath.Join(root, "install.ps1"), "'", "''")
		cmd = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command",
			fmt.Sprintf("& ([scriptblock]::Create((Get-Content -Raw '%[1]s'))) v10.0.0-beta; Get-Content -Raw '%[1]s' | iex", script))
	} else {
		cmd = exec.Command("sh", "-c", `sh -s -- v10.0.0-beta < "$0" && sh < "$0"`, filepath.Join(root, "install.sh"))
	}
	cmd.Env = installEnv(releaseServer(t, true), dir)
	stdout, stderr, err := runCmd(cmd)
	if err != nil {
		t.Fatalf("install failed: %v\n%s", err, stderr)
	}
	bin := installedBinary(dir)
	if got, want := readFile(t, bin), stubBinary("v9.9.9"); got != want {
		t.Errorf("installed binary = %q, want %q", got, want)
	}
	var installs []string
	for _, line := range strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "Installed ") {
			installs = append(installs, line)
		}
	}
	want := []string{
		"Installed bot-sessions v10.0.0-beta to " + bin,
		"Installed bot-sessions v9.9.9 to " + bin,
	}
	if strings.Join(installs, "\n") != strings.Join(want, "\n") {
		t.Errorf("installs = %q, want %q", installs, want)
	}
}

func TestInstallRejectsChecksumMismatch(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "bin")
	_, stderr, err := runInstall(t, releaseServer(t, false), dir)
	if err == nil {
		t.Fatal("install succeeded, want a checksum error")
	}
	name, _ := releaseArchive(t, "v9.9.9")
	if want := "bot-sessions install: checksum mismatch for " + name; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr, want)
	}
	if _, err := os.Stat(installedBinary(dir)); !os.IsNotExist(err) {
		t.Errorf("binary exists after a checksum mismatch: %v", err)
	}
}

func TestInstallWithoutRelease(t *testing.T) {
	t.Parallel()
	notFound := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(notFound.Close)
	for _, srv := range []*httptest.Server{emptyReleaseServer(t), notFound, preReleaseServer(t, releaseFeed())} {
		_, stderr, err := runInstall(t, srv, filepath.Join(t.TempDir(), "bin"))
		if err == nil {
			t.Fatal("install succeeded, want an error")
		}
		if want := "bot-sessions install: no release found at " + srv.URL + "/releases\n"; strings.ReplaceAll(stderr, "\r\n", "\n") != want {
			t.Errorf("stderr = %q, want %q", stderr, want)
		}
	}
}

func TestInstallOnlyPreReleases(t *testing.T) {
	t.Parallel()
	feed := releaseFeed("v9.9.9-beta", "v9.9.8-alpha")
	command := "curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | sh -s -- v9.9.9-beta"
	if runtime.GOOS == "windows" {
		command = "& ([scriptblock]::Create((irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1))) v9.9.9-beta"
	}
	for _, feed := range []string{feed, strings.ReplaceAll(feed, "\n", "")} {
		srv := preReleaseServer(t, feed)
		dir := filepath.Join(t.TempDir(), "bin")
		_, stderr, err := runInstall(t, srv, dir)
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
			t.Fatalf("err = %v, want exit code 1", err)
		}
		want := "bot-sessions install: " + srv.URL + "/releases has only pre-releases. To install the newest, v9.9.9-beta, run:\n  " + command + "\n"
		if got := strings.ReplaceAll(stderr, "\r\n", "\n"); got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
		if _, err := os.Stat(installedBinary(dir)); !os.IsNotExist(err) {
			t.Errorf("binary exists after a failed install: %v", err)
		}
	}
}

func TestInstallReportsHTTPError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	_, stderr, err := runInstall(t, srv, filepath.Join(t.TempDir(), "bin"))
	if err == nil {
		t.Fatal("install succeeded, want an error")
	}
	if want := "bot-sessions install: " + srv.URL + "/releases/latest returned HTTP 503\n"; strings.ReplaceAll(stderr, "\r\n", "\n") != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestInstallUnreachable(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	_, stderr, err := runInstall(t, srv, filepath.Join(t.TempDir(), "bin"))
	if err == nil {
		t.Fatal("install succeeded, want an error")
	}
	if want := "bot-sessions install: could not reach " + srv.URL + "/releases/latest"; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr, want)
	}
}
