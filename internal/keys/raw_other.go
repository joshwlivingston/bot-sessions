//go:build !linux && !darwin && !windows

package keys

import (
	"errors"
	"os"
	"runtime"
)

// Raw reports an error on systems without known terminal ioctls. Callers
// then leave keys off.
func Raw(*os.File) (restore func(), err error) {
	return nil, errors.New("raw console input is unsupported on " + runtime.GOOS)
}
