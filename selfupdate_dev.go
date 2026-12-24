//go:build devtest

package main

import (
	"os"
	"os/exec"
)

// selfVersion se puede fingir más vieja para probar la actualización.
var selfVersion = func() string {
	if v := os.Getenv("OPENHUB_SELF_VERSION"); v != "" {
		return v
	}
	return appVersion
}()

// En las pruebas se puede "actualizar" un archivo cualquiera sin arrancarlo.
var selfExePath = func() (string, error) {
	if p := os.Getenv("OPENHUB_SELF_EXE"); p != "" {
		return p, nil
	}
	return os.Executable()
}

var launchUpdated = func(exe string) error {
	if os.Getenv("OPENHUB_SELF_EXE") != "" {
		return os.WriteFile(exe+".launched", []byte("-after-update"), 0o600)
	}
	return exec.Command(exe, "-after-update").Start()
}
