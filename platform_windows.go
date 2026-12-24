//go:build windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

// Todo lo que depende de Windows está en este archivo, y se mantiene a propósito corto.
// Los programas del sistema se llaman siempre por ruta completa (System32), nunca por
// nombre, para que una carpeta cualquiera (como Descargas) no pueda "colar" otro programa.

func sysRoot() string {
	if r := os.Getenv("SystemRoot"); r != "" {
		return r
	}
	return `C:\Windows`
}

func platformOS() string { return "windows" }

func platformDataDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		if home, err := os.UserHomeDir(); err == nil {
			base = filepath.Join(home, "AppData", "Local")
		} else {
			base = os.TempDir()
		}
	}
	return filepath.Join(base, "OpenHub")
}

func platformDefaultDownloadDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.Getenv("USERPROFILE")
	}
	return filepath.Join(home, "Downloads", "OpenHub")
}

func startDetached(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// openPath abre un archivo como si le hicieras doble clic (y, si el programa pide permisos
// de administrador, Windows muestra su pantalla de confirmación).
// Sin HideWindow a propósito: rundll32 le pasaría "oculto" al programa que abre y el
// instalador arrancaría sin ventana. rundll32 es una app gráfica, así que no abre consola.
func openPath(path string) error {
	cmd := exec.Command(filepath.Join(sysRoot(), "System32", "rundll32.exe"), "url.dll,FileProtocolHandler", path)
	return startDetached(cmd)
}

// openURL abre una dirección web en el navegador predeterminado.
func openURL(u string) error { return openPath(u) }

// revealPath abre el Explorador de archivos mostrando el archivo seleccionado (o la carpeta).
func revealPath(path string) error {
	exe := filepath.Join(sysRoot(), "explorer.exe")
	cmdline := `"` + exe + `" /select,"` + path + `"`
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		cmdline = `"` + exe + `" "` + path + `"`
	}
	cmd := exec.Command(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: cmdline}
	return startDetached(cmd)
}

func findBrowser() string {
	pf, pf86, local := os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")
	var cands []string
	for _, b := range []string{pf86, pf, local} {
		if b != "" {
			cands = append(cands, filepath.Join(b, "Microsoft", "Edge", "Application", "msedge.exe"))
		}
	}
	for _, b := range []string{pf, pf86, local} {
		if b != "" {
			cands = append(cands, filepath.Join(b, "Google", "Chrome", "Application", "chrome.exe"))
		}
	}
	for _, c := range cands {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c
		}
	}
	return ""
}

// launchAppWindow abre OpenHub en una ventana propia (Edge o Chrome en "modo app": sin
// pestañas ni barra de direcciones), con un perfil aparte para no tocar el del usuario.
func launchAppWindow(url, profileDir string) (*exec.Cmd, error) {
	b := findBrowser()
	if b == "" {
		return nil, errors.New("no encontré Microsoft Edge ni Google Chrome")
	}
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		return nil, err
	}
	cmd := exec.Command(b,
		"--app="+url,
		"--user-data-dir="+profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--window-size=1200,780",
	)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

// markFromInternet marca el archivo como "bajado de internet", igual que hace un navegador.
// Así Windows mantiene sus avisos de seguridad (SmartScreen) al abrirlo.
func markFromInternet(path string) {
	_ = os.WriteFile(path+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o600)
}

// isFileInUse: renombrar sobre un archivo abierto por otro programa falla con "acceso denegado"
// o "violación de uso compartido".
func isFileInUse(err error) bool {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == 5 || errno == 32 // ERROR_ACCESS_DENIED, ERROR_SHARING_VIOLATION
	}
	return false
}

func isDiskFull(err error) bool {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == 112 || errno == 39 // ERROR_DISK_FULL, ERROR_HANDLE_DISK_FULL
	}
	return false
}

// showFatal muestra un cuadro de error (el programa no tiene consola donde escribirlo).
func showFatal(title, msg string) {
	dll := syscall.NewLazyDLL(filepath.Join(sysRoot(), "System32", "user32.dll"))
	proc := dll.NewProc("MessageBoxW")
	t, err1 := syscall.UTF16PtrFromString(title)
	m, err2 := syscall.UTF16PtrFromString(msg)
	if err1 != nil || err2 != nil {
		return
	}
	const mbIconError, mbSetForeground = 0x10, 0x10000
	_, _, _ = proc.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), mbIconError|mbSetForeground)
}

// ---- una sola copia de OpenHub a la vez

const errSharingViolation syscall.Errno = 32

type instLock struct{ h syscall.Handle }

// acquireLock toma el archivo sin compartirlo con nadie: mientras este programa viva,
// ningún otro puede abrirlo. Si el programa se cierra o se cuelga, Windows lo libera solo.
func acquireLock(path string) (*instLock, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		if errors.Is(err, errSharingViolation) {
			return nil, errLocked
		}
		return nil, err
	}
	return &instLock{h: h}, nil
}

func (l *instLock) release() {
	if l != nil {
		_ = syscall.CloseHandle(l.h)
	}
}
