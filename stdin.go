package main

import (
	"io"
	"os"
)

// stdin lets tests supply the input that commands read, such as the answers
// to cleanup's questions and guard's hook input.
var stdin io.Reader = os.Stdin
