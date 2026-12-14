package main

import (
	"io"
	"os"
)

// stdin is a variable so tests can answer the questions that cleanup asks.
var stdin io.Reader = os.Stdin
