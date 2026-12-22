package codex

import (
	"errors"
	"maps"
	"testing"
)

func TestSessionTemp(t *testing.T) {
	t.Parallel()
	const system, user = `C:\WINDOWS\TEMP`, `C:\Users\a\AppData\Local\Temp`
	fallback := func() (string, error) { return user, nil }
	for _, tc := range []struct {
		name     string
		env      map[string]string
		refused  []string
		fallback func() (string, error)
		want     map[string]string
	}{
		{"refused", map[string]string{"TEMP": system, "TMP": system}, []string{system}, fallback, map[string]string{"TEMP": user, "TMP": user}},
		{"granted", map[string]string{"TEMP": system, "TMP": system}, nil, fallback, nil},
		{"TMP refused", map[string]string{"TEMP": user, "TMP": system}, []string{system}, fallback, map[string]string{"TMP": user}},
		{"fallback refused", map[string]string{"TEMP": system, "TMP": system}, []string{system, user}, fallback, nil},
		{"fallback fails", map[string]string{"TEMP": system, "TMP": system}, []string{system}, func() (string, error) { return "", errors.New("no cache folder") }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grantable := func(folder string) bool {
				for _, r := range tc.refused {
					if folder == r {
						return false
					}
				}
				return true
			}
			got := sessionTemp(func(name string) string { return tc.env[name] }, grantable, tc.fallback)
			if !maps.Equal(got, tc.want) {
				t.Errorf("sessionTemp = %v, want %v", got, tc.want)
			}
		})
	}
}
