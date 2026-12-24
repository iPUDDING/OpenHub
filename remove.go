package main

import (
	"os"
	"path/filepath"
)

// Borrar descargas. La regla es la misma que al actualizar: OpenHub sólo borra lo que bajó él y
// sigue tal cual (mismo tamaño y fecha). Lo que la persona puso o cambió a mano no se toca.

// Removed cuenta qué se borró.
type Removed struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// Remove borra de la carpeta lo que OpenHub bajó para esta descarga: el archivo terminado y los
// temporales de una descarga a medias.
func (m *Manager) Remove(appID, dlID string) (Removed, error) {
	var out Removed
	app, dl := m.Catalog().Find(appID, dlID)
	if app == nil {
		return out, userError("Esa descarga no existe en el catálogo.")
	}
	key := dlKey(appID, dlID)
	m.mu.Lock()
	defer m.mu.Unlock() // mientras se borra no puede arrancar una descarga de lo mismo
	if _, busy := m.jobs[key]; busy {
		return out, userError("Primero pausá la descarga.")
	}
	dir := m.appDir(app)
	final := filepath.Join(dir, dl.Filename)

	remove := func(path string, size int64) error {
		if err := removeRetry(path); err != nil {
			logf("no pude borrar %s: %v", path, err)
			return userError("No pude borrar el archivo. Si está abierto, cerralo y probá de nuevo.")
		}
		out.Files++
		out.Bytes += size
		logf("borré %s", path)
		return nil
	}

	// El archivo terminado: el que describe el registro (puede ser de una versión anterior).
	rec, recorded := m.st.Get(key)
	intact := func(path string) bool {
		fi, err := os.Stat(path)
		return recorded && err == nil && fi.Mode().IsRegular() && fi.Size() == rec.Size && fi.ModTime().UnixNano() == rec.ModNano
	}
	// Si el que se ve en la carpeta actual es el anotado (por ejemplo, copiado a una carpeta
	// nueva), es ése el que se borra; si no, el lugar donde quedó al bajarlo.
	target := rec.Path
	if intact(final) {
		target = final
	} else if target == "" {
		// Registro de 2026.12.13: no anotaba la ruta y el nombre puede ser de otra versión.
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if p := filepath.Join(dir, e.Name()); intact(p) {
				target = p
				break
			}
		}
	}
	foreign := false
	if recorded && intact(target) {
		if err := remove(target, rec.Size); err != nil {
			return out, err
		}
	}
	if fi, err := os.Stat(final); err == nil && fi.Mode().IsRegular() {
		foreign = true // sigue habiendo un archivo con ese nombre que no es el que anoté
	}

	// Temporales y partes de una descarga sin terminar.
	for _, it := range dl.Items() {
		dest := filepath.Join(dir, it.Name)
		paths := []string{dest + ".part"}
		if len(dl.Parts) > 0 {
			paths = append(paths, dest)
		}
		for _, p := range paths {
			fi, err := os.Stat(p)
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			// Sólo temporales de OpenHub: un .part anotado, o una parte entera con su tamaño justo.
			if m.st.Partial(p) == "" && !(p == dest && fi.Size() == it.Size) {
				continue
			}
			if err := remove(p, fi.Size()); err != nil {
				return out, err
			}
		}
	}

	if out.Files == 0 {
		if foreign {
			return out, userError("Ese archivo cambió o no lo bajó OpenHub, así que no lo borro. Usá «Mostrar en carpeta» y borralo vos si querés.")
		}
		if !recorded {
			return out, userError("No hay nada descargado para borrar.")
		}
	}
	delete(m.errs, key)
	if err := m.st.Delete(key); err != nil {
		logf("no pude guardar el estado: %v", err)
	}
	_ = os.Remove(dir) // sólo sale si quedó vacía
	return out, nil
}
