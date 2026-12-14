package main

import "os"

// selfPath is the bot-sessions program that each tab runs. Tests replace
// it.
var selfPath = os.Executable
