//go:build !devtest

package main

import (
	"os"
	"os/exec"
)

const selfVersion = appVersion

var selfExePath = os.Executable

var launchUpdated = func(exe string) error { return exec.Command(exe, "-after-update").Start() }
