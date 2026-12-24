package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"openhub/internal/catalog"
)

// Capturas de pantalla: la lista trae el enlace y la huella de cada una. OpenHub las baja él
// (la ventana no se conecta a internet), comprueba la huella y las guarda para no bajarlas de nuevo.

var shotMu sync.Mutex // de a una: alcanza y evita bajar dos veces la misma

func findShot(c *Catalog, sha string) *catalog.Shot {
	for i := range c.Apps {
		for j := range c.Apps[i].Shots {
			if c.Apps[i].Shots[j].SHA256 == sha {
				return &c.Apps[i].Shots[j]
			}
		}
	}
	return nil
}

func matches(b []byte, s *catalog.Shot) bool {
	sum := sha256.Sum256(b)
	return int64(len(b)) == s.Size && hex.EncodeToString(sum[:]) == s.SHA256
}

func (a *App) shotDir() string { return filepath.Join(a.dataDir, "capturas") }

func (a *App) loadShot(ctx context.Context, s *catalog.Shot) ([]byte, error) {
	shotMu.Lock()
	defer shotMu.Unlock()
	path := filepath.Join(a.shotDir(), s.SHA256)
	if b, err := os.ReadFile(path); err == nil && matches(b, s) {
		return b, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := a.mgr.get(ctx, a.mgr.itemURL(item{URL: s.URL}), 0)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, catalog.MaxShotBytes+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK || !matches(b, s) {
		return nil, userError("La captura no coincide con la publicada.")
	}
	if err := os.MkdirAll(a.shotDir(), 0o700); err == nil {
		if err := writeFileAtomic(path, b); err != nil {
			logf("no pude guardar la captura: %v", err)
		}
	}
	return b, nil
}

// handleShot sirve una captura del catálogo. No pide token porque las etiquetas <img> no pueden
// mandarlo: sólo entrega imágenes públicas que figuran en la lista, por su huella.
func (a *App) handleShot(w http.ResponseWriter, r *http.Request) {
	s := findShot(a.mgr.Catalog(), r.PathValue("sha"))
	if s == nil {
		http.NotFound(w, r)
		return
	}
	b, err := a.loadShot(r.Context(), s)
	if err != nil {
		logf("captura: %v", err)
		http.Error(w, "no disponible", http.StatusBadGateway)
		return
	}
	ct := http.DetectContentType(b)
	if !strings.HasPrefix(ct, "image/jpeg") && !strings.HasPrefix(ct, "image/png") {
		http.Error(w, "no es una imagen", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=86400") // la dirección es la huella: no cambia nunca
	_, _ = w.Write(b)
}

// pruneShots borra las capturas guardadas que ya no están en la lista.
func (a *App) pruneShots() {
	entries, err := os.ReadDir(a.shotDir())
	if err != nil {
		return
	}
	cat := a.mgr.Catalog()
	for _, e := range entries {
		if findShot(cat, e.Name()) == nil {
			_ = os.Remove(filepath.Join(a.shotDir(), e.Name()))
		}
	}
}
