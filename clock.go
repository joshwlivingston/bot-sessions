package main

import (
	"context"
	"time"
)

// now lets tests fix the clock.
var now = time.Now

// sleep waits for d and reports false if ctx ends first. Tests replace it.
var sleep = func(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
