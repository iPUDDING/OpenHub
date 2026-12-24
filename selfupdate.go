package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"openhub/internal/catalog"
	"openhub/internal/hubcfg"
)

// OpenHub se actualiza solo cuando la lista firmada ofrece una versión más nueva. La cadena de
// confianza: la lista viene firmada con la llave del autor y dice la huella SHA-256 del programa
// nuevo; además el programa nuevo tiene que confiar en la misma llave. Nada pasa sin que la
// persona toque el botón.

type selfUpdater struct {
	swapping sync.Mutex // tomado mientras se cambia el .exe

	mu    sync.Mutex
	phase string // "" | downloading | restarting | error
	err   string
	j     *job
}

type apiHubUpdate struct {
	Version  string `json:"version"`
	Size     int64  `json:"size"`
	Phase    string `json:"phase"`
	Received int64  `json:"received"`
	Error    string `json:"error,omitempty"`
}

// offeredHub devuelve la versión de OpenHub que la lista ofrece, si es más nueva que ésta.
func (a *App) offeredHub() *catalog.HubRelease {
	h := a.mgr.Catalog().Hub
	if h == nil || a.remote == nil || a.platform != "windows" || !catalog.VersionOlder(selfVersion, h.Version) {
		return nil
	}
	return h
}

func (a *App) hubUpdateState() *apiHubUpdate {
	h := a.offeredHub()
	if h == nil {
		return nil
	}
	u := &a.update
	u.mu.Lock()
	defer u.mu.Unlock()
	out := &apiHubUpdate{Version: h.Version, Size: h.Size, Phase: u.phase, Error: u.err}
	if u.j != nil {
		out.Received = u.j.received.Load()
	}
	return out
}

func (a *App) handleSelfUpdate(r *http.Request) (any, error) {
	h := a.offeredHub()
	if h == nil {
		return nil, userError("No hay ninguna versión nueva de OpenHub.")
	}
	if a.mgr.ActiveCount() > 0 {
		return nil, userError("Hay descargas en curso. Esperá a que terminen (o pausalas) y volvé a intentar.")
	}
	u := &a.update
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.phase == "downloading" || u.phase == "restarting" {
		return map[string]any{"ok": true}, nil
	}
	ctx, cancel := context.WithCancel(a.mgr.rootCtx)
	u.phase, u.err = "downloading", ""
	u.j = &job{key: "openhub", cancel: cancel, started: time.Now(), phase: "downloading"}
	rel, j := *h, u.j
	go func() {
		defer cancel()
		err := a.applyUpdate(ctx, j, rel)
		u.mu.Lock()
		defer u.mu.Unlock()
		if err != nil {
			logf("actualización de OpenHub: %v", err)
			u.phase = "error"
			var ue userError
			if errors.As(err, &ue) {
				u.err = ue.Error()
			} else {
				u.err = "No pude actualizar OpenHub. Sigue funcionando la versión de siempre; probá más tarde."
			}
			return
		}
		u.phase = "restarting"
		// un momento para que la ventana alcance a avisar
		time.AfterFunc(1500*time.Millisecond, func() { a.requestQuit("actualización de OpenHub") })
	}()
	return map[string]any{"ok": true}, nil
}

// checkStaged comprueba que lo que bajó sea de verdad el OpenHub que se ofreció.
func (a *App) checkStaged(path string, rel catalog.HubRelease) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(b) < 2 || b[0] != 'M' || b[1] != 'Z' {
		return userError("Lo que bajó no es un programa de Windows. No cambié nada.")
	}
	if !bytes.Contains(b, []byte("<<OpenHubVersion="+rel.Version+">>")) {
		return userError("El programa publicado no es la versión " + rel.Version + " de OpenHub. No cambié nada.")
	}
	cfg, err := hubcfg.Read(path)
	if err != nil || cfg == nil {
		return userError("El OpenHub publicado no trae la configuración de la lista. No cambié nada.")
	}
	for _, mine := range a.remote.cfg.Keys {
		for _, theirs := range cfg.Keys {
			if mine == theirs {
				return nil
			}
		}
	}
	return userError("El OpenHub publicado confía en otra llave. No cambié nada.")
}

func (a *App) applyUpdate(ctx context.Context, j *job, rel catalog.HubRelease) error {
	dir := filepath.Join(a.dataDir, "actualizacion")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	staged := filepath.Join(dir, "OpenHub-"+rel.Version+".exe")
	part := staged + ".part"
	if err := a.mgr.fetchItem(ctx, j, item{Name: filepath.Base(staged), Size: rel.Size, URL: rel.URL}, staged); err != nil {
		return userError("No pude bajar la versión nueva. Revisá la conexión y probá de nuevo.")
	}
	sum, err := hashFile(ctx, part, nil)
	if err != nil {
		return err
	}
	if !strings.EqualFold(sum, rel.SHA256) {
		_ = os.Remove(part)
		return userError("La versión nueva llegó dañada o fue cambiada (la huella no coincide). No cambié nada.")
	}
	if err := renameRetry(part, staged); err != nil {
		return err
	}
	if err := a.checkStaged(staged, rel); err != nil {
		_ = os.Remove(staged)
		return err
	}
	exe, err := selfExePath()
	if err != nil {
		return err
	}
	// Mientras se cambia el archivo, el programa no puede terminar de cerrarse (ver run).
	a.update.swapping.Lock()
	err = swapProgram(exe, staged, launchUpdated)
	a.update.swapping.Unlock()
	if err != nil {
		logf("no pude reemplazar el programa: %v", err)
		return userError(fmt.Sprintf("No pude reemplazar OpenHub en su carpeta. La versión nueva quedó en «%s»: cerrá OpenHub y abrí ésa.", staged))
	}
	_ = os.Remove(staged)
	return nil
}

// swapProgram pone el programa nuevo en el lugar del que está corriendo y lo arranca. Windows
// permite renombrar un .exe en uso, pero no pisarlo: el viejo queda como «.old» hasta la
// próxima vez. Si algo falla, todo vuelve a como estaba.
func swapProgram(exe, staged string, launch func(string) error) error {
	next, old := exe+".new", exe+".old"
	if err := copyFile(staged, next); err != nil {
		_ = os.Remove(next)
		return err
	}
	_ = os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		_ = os.Remove(next)
		return err
	}
	undo := func(cause error) error {
		if err := os.Rename(old, exe); err != nil {
			return fmt.Errorf("%w (y no pude volver atrás: %v)", cause, err)
		}
		return cause
	}
	if err := os.Rename(next, exe); err != nil {
		_ = os.Remove(next)
		return undo(err)
	}
	if err := launch(exe); err != nil {
		_ = os.Remove(exe)
		return undo(err)
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if serr := out.Sync(); err == nil {
		err = serr
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// removeOldProgram borra el programa anterior que dejó una actualización. Puede seguir abierto
// unos segundos, así que insiste un poco.
func removeOldProgram() {
	exe, err := selfExePath()
	if err != nil {
		return
	}
	for i := 0; i < 20; i++ {
		if err := os.Remove(exe + ".old"); err == nil || errors.Is(err, os.ErrNotExist) {
			return
		}
		time.Sleep(time.Second)
	}
}
