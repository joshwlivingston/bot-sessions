package codex

import (
	"os"
	"path/filepath"
)

// CanGrant reports whether Codex's sandbox setup helper can add an access
// entry to folder. Tests replace it, because CI runners run as an
// administrator, who can grant every folder.
var CanGrant = canGrant

// sessionTemp returns the variables out of TEMP and TMP that name a folder
// that grantable refuses, each mapped to the folder that fallback returns.
// The map is empty when fallback fails, or when grantable refuses its folder
// too.
func sessionTemp(getenv func(string) string, grantable func(string) bool, fallback func() (string, error)) map[string]string {
	var refused []string
	for _, name := range []string{"TEMP", "TMP"} {
		if folder := getenv(name); folder != "" && !grantable(folder) {
			refused = append(refused, name)
		}
	}
	if len(refused) == 0 {
		return nil
	}
	folder, err := fallback()
	if err != nil || !grantable(folder) {
		return nil
	}
	changed := make(map[string]string, len(refused))
	for _, name := range refused {
		changed[name] = folder
	}
	return changed
}

// userTemp returns the account's own temporary folder, such as
// %LOCALAPPDATA%\Temp on Windows, and creates it when it's missing.
func userTemp() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	folder := filepath.Join(cache, "Temp")
	return folder, os.MkdirAll(folder, 0o700)
}
