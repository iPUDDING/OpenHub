package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMarkSeenOnlyFlagsLaterApps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := newStateStore(path)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if f := s.MarkSeen([]string{"a", "b"}, t0); len(f) != 0 {
		t.Fatalf("la primera vez nada es nuevo: %v", f)
	}
	if f := s.MarkSeen([]string{"a", "b", "c"}, t0.Add(time.Hour)); len(f) != 1 || !f["c"] {
		t.Fatalf("sólo c es nueva: %v", f)
	}
	// se recuerda al volver a abrir, y deja de ser nueva a la semana
	s = newStateStore(path)
	if f := s.MarkSeen([]string{"a", "c"}, t0.Add(6*24*time.Hour)); !f["c"] || f["a"] {
		t.Fatalf("c sigue nueva a los 6 días: %v", f)
	}
	if f := s.MarkSeen([]string{"c"}, t0.Add(8*24*time.Hour)); len(f) != 0 {
		t.Fatalf("a los 8 días ya no: %v", f)
	}
}

func removeFixture(t *testing.T) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	cat := &Catalog{Categories: []string{"X"}, Apps: []AppEntry{{ID: "app", Name: "App", Version: "1.0", Category: "X",
		Downloads: []Download{{ID: "win", OS: "windows", Kind: "program", Filename: "App.exe", Size: 6, Drive: "abcdefghij123"}}}}}
	m := newManager(cat, newConfigStore(filepath.Join(dir, "c.json"), filepath.Join(dir, "dl")), newStateStore(filepath.Join(dir, "s.json")), "")
	appDir := filepath.Join(dir, "dl", "App")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return m, appDir
}

func write(t *testing.T, path, body string) os.FileInfo {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi
}

func record(t *testing.T, m *Manager, path string, fi os.FileInfo) {
	t.Helper()
	if err := m.st.Put(dlKey("app", "win"), FileRecord{Size: fi.Size(), ModNano: fi.ModTime().UnixNano(), Path: path, Version: "1.0"}); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveDeletesOwnFile(t *testing.T) {
	m, dir := removeFixture(t)
	path := filepath.Join(dir, "App.exe")
	record(t, m, path, write(t, path, "MZ1234"))
	r, err := m.Remove("app", "win")
	if err != nil || r.Files != 1 || r.Bytes != 6 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("el archivo sigue")
	}
	if _, ok := m.st.Get(dlKey("app", "win")); ok {
		t.Fatal("el registro sigue")
	}
}

func TestRemoveKeepsForeignAndModifiedFiles(t *testing.T) {
	m, dir := removeFixture(t)
	path := filepath.Join(dir, "App.exe")
	write(t, path, "MZ1234") // puesto a mano: sin registro
	if _, err := m.Remove("app", "win"); err == nil {
		t.Fatal("tenía que negarse")
	}
	record(t, m, path, write(t, path, "MZ1234"))
	write(t, path, "cambiado por la persona")
	if _, err := m.Remove("app", "win"); err == nil {
		t.Fatal("tenía que negarse: cambió")
	}
	if b, _ := os.ReadFile(path); string(b) != "cambiado por la persona" {
		t.Fatal("tocó el archivo")
	}
}

func TestRemovePartialsAndForgetsGoneFile(t *testing.T) {
	m, dir := removeFixture(t)
	part := filepath.Join(dir, "App.exe.part")
	write(t, part, "MZ1")
	if err := m.st.SetPartial(part, "x|6"); err != nil {
		t.Fatal(err)
	}
	if r, err := m.Remove("app", "win"); err != nil || r.Files != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	// un .part que OpenHub no anotó no se toca
	_ = os.MkdirAll(dir, 0o755) // la carpeta vacía se borra
	write(t, part, "MZ1")
	m.st = newStateStore(filepath.Join(t.TempDir(), "s.json"))
	if _, err := m.Remove("app", "win"); err == nil {
		t.Fatal("no hay nada suyo que borrar")
	}
	if _, err := os.Stat(part); err != nil {
		t.Fatal("borró un temporal ajeno")
	}
	// registro de un archivo que ya no está: se olvida sin error
	gone := filepath.Join(dir, "App.exe")
	record(t, m, gone, write(t, gone, "MZ1234"))
	_ = os.Remove(gone)
	_ = os.Remove(part)
	if _, err := m.Remove("app", "win"); err != nil {
		t.Fatal(err)
	}
}

// Registro de 2026.12.13 (sin ruta) y un instalador cuyo nombre cambió con la versión.
func TestRemoveFindsLegacyDownload(t *testing.T) {
	m, dir := removeFixture(t)
	old := filepath.Join(dir, "App-0.9.exe")
	record(t, m, "", write(t, old, "MZ1234"))
	r, err := m.Remove("app", "win")
	if err != nil || r.Files != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Fatal("el archivo viejo sigue")
	}
}

// Si la persona copió todo a una carpeta nueva, se borra la copia que ve.
func TestRemovePrefersTheCopyInTheCurrentFolder(t *testing.T) {
	m, dir := removeFixture(t)
	original := filepath.Join(t.TempDir(), "App.exe")
	fi := write(t, original, "MZ1234")
	record(t, m, original, fi)
	copied := filepath.Join(dir, "App.exe")
	write(t, copied, "MZ1234")
	if err := os.Chtimes(copied, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Remove("app", "win"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(copied); err == nil {
		t.Fatal("la copia visible sigue")
	}
	if _, err := os.Stat(original); err != nil {
		t.Fatal("tocó la otra copia")
	}
}
