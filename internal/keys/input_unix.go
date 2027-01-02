//go:build !windows

package keys

import "os"

func inputReader(f *os.File) func() (string, error) {
	buf := make([]byte, 4096)
	return func() (string, error) {
		n, err := f.Read(buf)
		return string(buf[:n]), err
	}
}
