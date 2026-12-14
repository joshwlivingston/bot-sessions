package main

import "runtime"

// goos is the operating system. Tests replace it to act as another one.
var goos = runtime.GOOS
