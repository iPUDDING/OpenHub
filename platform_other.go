//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
)

// Versión para Linux/macOS: sólo existe para poder probar el programa en este entorno
// (descargas, verificación, interfaz). El producto es OpenHub.exe para Windows.
// Las acciones que en Windows abren programas acá sólo se anotan.

func platformOS() string { return runtime.GOOS }

func platformDataDir() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "openhub")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "openhub")
}

func platformDefaultDownloadDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Downloads", "OpenHub")
}

func openPath(path string) error   { recordEvent("abrir", path); return nil }
func openURL(u string) error       { recordEvent("url", u); return nil }
func revealPath(path string) error { recordEvent("mostrar", path); return nil }

func launchAppWindow(url, profileDir string) (*exec.Cmd, error) {
	return nil, errors.New("sin ventana propia en este sistema")
}

func markFromInternet(path string) {}

func isDiskFull(err error) bool { return errors.Is(err, syscall.ENOSPC) }

func isFileInUse(err error) bool { return errors.Is(err, syscall.ETXTBSY) }

func showFatal(title, msg string) { fmt.Fprintln(os.Stderr, title+": "+msg) }

type instLock struct{ f *os.File }

func acquireLock(path string) (*instLock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errLocked
		}
		return nil, err
	}
	return &instLock{f: f}, nil
}

func (l *instLock) release() {
	if l != nil && l.f != nil {
		_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
		_ = l.f.Close()
	}
}
