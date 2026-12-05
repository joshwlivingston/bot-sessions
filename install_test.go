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

const stubBinary = "stub bot-sessions binary\n"

// releaseServer serves a GitHub-like releases page with one release, v9.9.9,
// holding an archive for this system. A false goodChecksum lists the wrong
// checksum for the archive.
func releaseServer(t *testing.T, goodChecksum bool) *httptest.Server {
	t.Helper()
	name, data := releaseArchive(t)
	sum := sha256.Sum256(data)
	if !goodChecksum {
		sum = sha256.Sum256([]byte("other"))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/tag/v9.9.9", http.StatusFound)
	})
	mux.HandleFunc("/releases/tag/v9.9.9", func(w http.ResponseWriter, r *http.Request) {})
	mux.HandleFunc("/releases/download/v9.9.9/"+name, func(w http.ResponseWriter, r *http.Request) {
		w.Write(data)
	})
	mux.HandleFunc("/releases/download/v9.9.9/checksums.txt", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%x  bot-sessions_9.9.9_other_amd64.tar.gz\n%x  %s\n", sha256.Sum256(nil), sum, name)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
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

// releaseArchive builds the archive that the release workflow publishes for
// this system.
func releaseArchive(t *testing.T) (string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	if runtime.GOOS == "windows" {
		zw := zip.NewWriter(&buf)
		f, err := zw.Create("bot-sessions.exe")
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(stubBinary))
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("bot-sessions_9.9.9_windows_%s.zip", runtime.GOARCH), buf.Bytes()
	}
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "bot-sessions", Mode: 0o755, Size: int64(len(stubBinary))})
	tw.Write([]byte(stubBinary))
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("bot-sessions_9.9.9_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH), buf.Bytes()
}

// runInstall runs the install script for this system against srv and
// installs into dir.
func runInstall(t *testing.T, srv *httptest.Server, dir string) (string, string, error) {
	t.Helper()
	root := filepath.Dir(testdataDir)
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", filepath.Join(root, "install.ps1"))
	} else {
		cmd = exec.Command("sh", filepath.Join(root, "install.sh"))
	}
	cmd.Env = installEnv(srv, dir)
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
	dir := filepath.Join(t.TempDir(), "bin")
	stdout, stderr, err := runInstall(t, releaseServer(t, true), dir)
	stdout = strings.ReplaceAll(stdout, "\r\n", "\n")
	if err != nil {
		t.Fatalf("install failed: %v\n%s", err, stderr)
	}
	bin := installedBinary(dir)
	if got := readFile(t, bin); got != stubBinary {
		t.Errorf("installed binary = %q, want %q", got, stubBinary)
	}
	want := fmt.Sprintf("Downloading bot-sessions v9.9.9 for %s/%s\nInstalled bot-sessions v9.9.9 to %s\n%s is not on PATH; add it to run bot-sessions\n", runtime.GOOS, runtime.GOARCH, bin, dir)
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestInstallRejectsChecksumMismatch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bin")
	_, stderr, err := runInstall(t, releaseServer(t, false), dir)
	if err == nil {
		t.Fatal("install succeeded, want a checksum error")
	}
	name, _ := releaseArchive(t)
	if want := "bot-sessions install: checksum mismatch for " + name; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr, want)
	}
	if _, err := os.Stat(installedBinary(dir)); !os.IsNotExist(err) {
		t.Errorf("binary exists after a checksum mismatch: %v", err)
	}
}

func TestInstallWithoutRelease(t *testing.T) {
	notFound := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(notFound.Close)
	for _, srv := range []*httptest.Server{emptyReleaseServer(t), notFound} {
		_, stderr, err := runInstall(t, srv, filepath.Join(t.TempDir(), "bin"))
		if err == nil {
			t.Fatal("install succeeded, want an error")
		}
		if want := "bot-sessions install: no release found at " + srv.URL + "/releases\n"; strings.ReplaceAll(stderr, "\r\n", "\n") != want {
			t.Errorf("stderr = %q, want %q", stderr, want)
		}
	}
}

func TestInstallReportsHTTPError(t *testing.T) {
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
