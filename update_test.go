package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// upgrade imita abrir un OpenHub más nuevo: el catálogo cambia, pero la carpeta de descargas
// y el estado guardado en disco (state.json) son los mismos de antes.
func (f *fixture) upgrade(mut func(c *Catalog)) {
	f.t.Helper()
	f.mgr.Shutdown()
	raw, err := json.Marshal(f.cat)
	if err != nil {
		f.t.Fatal(err)
	}
	var c Catalog
	if err := json.Unmarshal(raw, &c); err != nil {
		f.t.Fatal(err)
	}
	mut(&c)
	if err := c.Validate(); err != nil {
		f.t.Fatalf("catálogo nuevo inválido: %v", err)
	}
	f.cat = &c
	f.st = newStateStore(filepath.Join(filepath.Dir(f.dir), "state.json"))
	f.mgr = newManager(&c, f.cfg, f.st, f.fd.srv.URL)
	f.t.Cleanup(f.mgr.Shutdown)
}

// newRelease sube un archivo nuevo al Drive falso y devuelve el cambio de catálogo que lo publica.
func (f *fixture) newRelease(id, version, filename, driveID string, data []byte, withSHA bool) func(c *Catalog) {
	f.fd.mu.Lock()
	f.fd.files[driveID] = data
	f.fd.mu.Unlock()
	return func(c *Catalog) {
		for i := range c.Apps {
			if c.Apps[i].ID != id {
				continue
			}
			a := &c.Apps[i]
			a.Version = version
			d := &a.Downloads[0]
			d.Filename, d.Size, d.Drive, d.Parts, d.SHA256 = filename, int64(len(data)), driveID, nil, ""
			if withSHA {
				d.SHA256 = sha(data)
			}
		}
	}
}

func (f *fixture) downloadDone(id string) {
	f.t.Helper()
	f.start(id)
	if p := f.wait(id); p.Phase != "done" {
		f.t.Fatalf("%s: la descarga no terminó bien: %+v", id, p)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestVersionOlder(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"0.66.0", "0.67.0", true},
		{"0.67.0", "0.66.0", false},
		{"0.67.0", "0.67.0", false},
		{"1.9", "1.10", true},
		{"2026.12.13", "2026.12.17", true},
		{"v1.0", "1.0.1", true},
		{"1.0", "1.0.0", false},
		{"", "1.0", false},
		{"1.0", "", false},
		{"1.0-beta", "1.0", false}, // no comparable: no se asume nada
		{"abc", "1.0", false},
	}
	for _, c := range cases {
		if got := versionOlder(c.a, c.b); got != c.want {
			t.Errorf("versionOlder(%q, %q) = %v, esperaba %v", c.a, c.b, got, c.want)
		}
	}
}

func TestUpdateNewFilenameRemovesOldInstaller(t *testing.T) {
	f := newFixture(t)
	f.downloadDone("single")
	oldPath := f.finalPath("single")

	v2 := randBytes(11, 310_000, true)
	f.upgrade(f.newRelease("single", "1.1", "single-setup-1.1.exe", "id-single-v2-00", v2, true))

	// Con el catálogo nuevo, la app se ofrece como actualización (no como "nunca descargada").
	p := f.mgr.Status(f.app("single"))
	if p.Phase != "idle" || !p.Update || p.OldVersion != "1.0" || p.OldPath != oldPath {
		t.Fatalf("esperaba una actualización ofrecida desde la 1.0, vino %+v", p)
	}

	// Una actualización que se pausó a medias se retoma desde donde quedó.
	f.seedPartial("single", v2[:100_000])
	p = f.mgr.Status(f.app("single"))
	if p.Phase != "partial" || p.Received != 100_000 || !p.Update {
		t.Fatalf("esperaba partial/100000 con actualización, vino %+v", p)
	}
	f.downloadDone("single")
	if hits := f.fd.hitsFor("id-single-v2-00"); len(hits) != 1 || hits[0] != "bytes=100000-" {
		t.Fatalf("esperaba un único pedido con Range, hubo %v", hits)
	}

	p = f.mgr.Status(f.app("single"))
	if p.Update || p.Replaced == nil || p.Replaced.Version != "1.0" || !p.Replaced.Deleted || p.Replaced.Path != oldPath || p.Version != "1.1" {
		t.Fatalf("esperaba una actualización terminada que borró el instalador anterior, vino %+v (replaced=%+v)", p, p.Replaced)
	}
	if !bytes.Equal(mustRead(t, f.finalPath("single")), v2) {
		t.Fatal("el archivo nuevo no es el esperado")
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatal("el instalador anterior tendría que haberse borrado")
	}
	if l := leftovers(t, f.dir); len(l) != 1 || l[0] != "single-setup-1.1.exe" {
		t.Fatalf("en la carpeta tendría que quedar sólo el instalador nuevo, quedó %v", l)
	}

	// Lo anterior sobrevive a cerrar y abrir OpenHub de nuevo.
	f.upgrade(func(c *Catalog) {})
	p = f.mgr.Status(f.app("single"))
	if p.Phase != "done" || p.Update || p.Replaced == nil || !p.Replaced.Deleted || p.Verified != "published" {
		t.Fatalf("después de reabrir: %+v", p)
	}
	// Y ya no se deja bajar otra vez.
	a, d := f.app("single")
	if err := f.mgr.Start(a.ID, d.ID); err == nil {
		t.Fatal("no debería dejar descargar de nuevo un archivo que está al día")
	}
}

func TestUpdateSameFilenameReplacesInPlace(t *testing.T) {
	f := newFixture(t)
	f.downloadDone("nohash") // programa .exe sin huella publicada
	path := f.finalPath("nohash")

	v2 := randBytes(12, 140_000, true)
	f.upgrade(f.newRelease("nohash", "1.1", "nohash.exe", "id-nohash-v2-0", v2, false))

	p := f.mgr.Status(f.app("nohash"))
	if p.Phase != "idle" || !p.Update || p.OldPath != path || p.OldVersion != "1.0" {
		t.Fatalf("vino %+v", p)
	}
	f.downloadDone("nohash")
	if !bytes.Equal(mustRead(t, path), v2) {
		t.Fatal("el programa no quedó reemplazado")
	}
	p = f.mgr.Status(f.app("nohash"))
	if p.Replaced == nil || p.Replaced.Version != "1.0" || p.Replaced.Path != "" || p.Replaced.Deleted {
		t.Fatalf("esperaba 'reemplazado en el mismo lugar', vino %+v", p.Replaced)
	}
	if l := leftovers(t, f.dir); len(l) != 1 || l[0] != "nohash.exe" {
		t.Fatalf("quedó %v", l)
	}
}

func TestUpdateKeepsNonInstallerCopies(t *testing.T) {
	f := newFixture(t)
	f.downloadDone("arch") // .tar.gz: no es un instalador
	oldPath := f.finalPath("arch")

	v2 := randBytes(13, 160_000, false)
	f.upgrade(f.newRelease("arch", "1.1", "pkg-1.1.tar.gz", "id-arch-v2-0000", v2, true))
	f.downloadDone("arch")

	p := f.mgr.Status(f.app("arch"))
	if p.Replaced == nil || p.Replaced.Deleted || p.Replaced.Path != oldPath {
		t.Fatalf("la copia anterior de un paquete se tiene que dejar y avisar dónde: %+v", p.Replaced)
	}
	if _, err := os.Stat(oldPath); err != nil {
		t.Fatal("el paquete anterior no se debería haber borrado")
	}
}

func TestUpdateFindsCopyFromOpenHubWithoutRecordedPath(t *testing.T) {
	f := newFixture(t)
	f.downloadDone("single")
	oldPath := f.finalPath("single")
	// La versión 2026.12.13 de OpenHub no anotaba dónde quedaba el archivo.
	rec, _ := f.st.Get("single/win")
	rec.Path = ""
	if err := f.st.Put("single/win", rec); err != nil {
		t.Fatal(err)
	}

	f.upgrade(f.newRelease("single", "1.1", "single-setup-1.1.exe", "id-single-v2-00", randBytes(11, 310_000, true), true))
	p := f.mgr.Status(f.app("single"))
	if !p.Update || p.OldPath != oldPath {
		t.Fatalf("tendría que encontrar la copia por tamaño y fecha: %+v", p)
	}
	f.downloadDone("single")
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatal("el instalador anterior tendría que haberse borrado")
	}
}

func TestUpdateNeverTouchesAChangedOrMissingOldFile(t *testing.T) {
	f := newFixture(t)
	f.downloadDone("single")
	oldPath := f.finalPath("single")
	mine := append(mustRead(t, oldPath), []byte("mis notas")...)
	if err := os.WriteFile(oldPath, mine, 0o644); err != nil { // la persona lo modificó
		t.Fatal(err)
	}

	f.upgrade(f.newRelease("single", "1.1", "single-setup-1.1.exe", "id-single-v2-00", randBytes(11, 310_000, true), true))
	p := f.mgr.Status(f.app("single"))
	if p.Update {
		t.Fatalf("un archivo que ya no es el que OpenHub bajó no se ofrece como actualización: %+v", p)
	}
	f.downloadDone("single")
	if !bytes.Equal(mustRead(t, oldPath), mine) {
		t.Fatal("OpenHub tocó un archivo que la persona había modificado")
	}
	if p := f.mgr.Status(f.app("single")); p.Replaced != nil {
		t.Fatalf("no debería decir que reemplazó nada: %+v", p.Replaced)
	}

	// Y si lo borraron a mano, se baja como una descarga nueva.
	g := newFixture(t)
	g.downloadDone("single")
	os.Remove(g.finalPath("single"))
	g.upgrade(g.newRelease("single", "1.1", "single-setup-1.1.exe", "id-single-v2-00", randBytes(11, 310_000, true), true))
	if p := g.mgr.Status(g.app("single")); p.Update || p.Phase != "idle" {
		t.Fatalf("vino %+v", p)
	}
}

func TestNoUpdateOfferedWhenDiskCopyIsNewerThanCatalog(t *testing.T) {
	f := newFixture(t)
	orig := f.data["single"]
	f.upgrade(f.newRelease("single", "2.0", "single-setup-2.0.exe", "id-single-v2-00", randBytes(11, 310_000, true), true))
	f.downloadDone("single") // la persona tiene la 2.0

	// Abre una copia vieja de OpenHub, cuyo catálogo todavía trae la 1.0.
	f.upgrade(f.newRelease("single", "1.0", "single-setup.exe", "id-single-0000", orig, true))
	p := f.mgr.Status(f.app("single"))
	if p.Update || p.Phase != "idle" {
		t.Fatalf("no se debe ofrecer 'actualizar' a una versión más vieja: %+v", p)
	}
}

func TestUpdateSameNameAndSizeButDifferentPublishedHash(t *testing.T) {
	f := newFixture(t)
	f.downloadDone("single")
	path := f.finalPath("single")

	v2 := randBytes(14, len(f.data["single"]), true) // mismo nombre y mismo tamaño, otro contenido
	f.upgrade(f.newRelease("single", "1.0.1", "single-setup.exe", "id-single-v2-00", v2, true))

	p := f.mgr.Status(f.app("single"))
	if p.Phase != "idle" || !p.Update || p.OldPath != path {
		t.Fatalf("el archivo de la carpeta ya no es el del catálogo: tendría que ofrecerse la actualización: %+v", p)
	}
	f.downloadDone("single") // no tiene que contestar "ya está descargado"
	if !bytes.Equal(mustRead(t, path), v2) {
		t.Fatal("no se reemplazó")
	}
}

func TestPublishedHashAddedLaterIsCheckedAgainstWhatOpenHubComputed(t *testing.T) {
	f := newFixture(t)
	f.downloadDone("nohash")
	if p := f.mgr.Status(f.app("nohash")); p.Verified != "none" {
		t.Fatalf("vino %+v", p)
	}
	good := sha(f.data["nohash"])
	f.upgrade(func(c *Catalog) {
		for i := range c.Apps {
			if c.Apps[i].ID == "nohash" {
				c.Apps[i].Downloads[0].SHA256 = good
			}
		}
	})
	if p := f.mgr.Status(f.app("nohash")); p.Phase != "done" || p.Verified != "published" {
		t.Fatalf("si el autor publica después la huella y coincide, queda verificado: %+v", p)
	}
	f.upgrade(func(c *Catalog) {
		for i := range c.Apps {
			if c.Apps[i].ID == "nohash" {
				c.Apps[i].Downloads[0].SHA256 = strings.Repeat("cd", 32)
			}
		}
	})
	if p := f.mgr.Status(f.app("nohash")); p.Phase == "done" {
		t.Fatalf("si la huella publicada no coincide, no está al día: %+v", p)
	}
}

func TestPartialFromAnotherVersionIsDiscarded(t *testing.T) {
	f := newFixture(t)
	// Sin huella publicada: una mezcla de dos versiones del mismo tamaño no se notaría al final.
	f.seedPartial("nohash", f.data["nohash"][:50_000]) // temporal de la versión 1 (otro id de Drive)
	v2 := randBytes(15, len(f.data["nohash"]), true)
	f.upgrade(f.newRelease("nohash", "1.1", "nohash.exe", "id-nohash-v2-0", v2, false))

	if p := f.mgr.Status(f.app("nohash")); p.Phase != "idle" || p.Received != 0 {
		t.Fatalf("el temporal de otra versión no cuenta: %+v", p)
	}
	f.downloadDone("nohash")
	if !bytes.Equal(mustRead(t, f.finalPath("nohash")), v2) {
		t.Fatal("el archivo quedó mezclado con restos de la versión anterior")
	}
	if hits := f.fd.hitsFor("id-nohash-v2-0"); len(hits) != 1 || hits[0] != "" {
		t.Fatalf("tendría que haber bajado todo de cero, hubo pedidos %v", hits)
	}
}

func TestPartialOfUnknownOriginIsDiscarded(t *testing.T) {
	f := newFixture(t)
	a, d := f.app("nohash")
	dir := filepath.Join(f.dir, a.Name)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, d.Filename+".part"), f.data["nohash"][:50_000], 0o644) // sin anotación

	if p := f.mgr.Status(a, d); p.Phase != "idle" {
		t.Fatalf("vino %+v", p)
	}
	f.downloadDone("nohash")
	if !bytes.Equal(mustRead(t, f.finalPath("nohash")), f.data["nohash"]) {
		t.Fatal("contenido distinto")
	}
	if hits := f.fd.hitsFor("id-nohash-0000"); len(hits) != 1 || hits[0] != "" {
		t.Fatalf("hubo pedidos %v", hits)
	}
}

func TestPartialNotesAreCleanedUp(t *testing.T) {
	f := newFixture(t)
	f.downloadDone("single")
	f.downloadDone("multi")
	if len(f.st.Partials) != 0 {
		t.Fatalf("quedaron anotaciones de temporales que ya no existen: %v", f.st.Partials)
	}
	// y se guardan en disco junto con el resto del estado
	raw := mustRead(t, filepath.Join(filepath.Dir(f.dir), "state.json"))
	var disk struct {
		Files    map[string]FileRecord
		Partials map[string]string
	}
	if err := json.Unmarshal(raw, &disk); err != nil || len(disk.Files) != 2 || len(disk.Partials) != 0 {
		t.Fatalf("state.json: %v %s", err, raw)
	}
	if rec := disk.Files["single/win"]; rec.Path != f.finalPath("single") {
		t.Fatalf("el registro tendría que anotar dónde quedó el archivo: %+v", rec)
	}
}

func TestOpenKeepsUpdateInfo(t *testing.T) {
	f := newFixture(t)
	f.downloadDone("single")
	v2 := randBytes(11, 310_000, true)
	f.upgrade(f.newRelease("single", "1.1", "single-setup-1.1.exe", "id-single-v2-00", v2, true))
	f.downloadDone("single")

	// Si el archivo cambió de fecha (por ejemplo lo copiaron), abrirlo lo vuelve a verificar con la huella
	// y no pierde el dato de qué versión reemplazó.
	path := f.finalPath("single")
	if err := os.WriteFile(path, v2, 0o644); err != nil {
		t.Fatal(err)
	}
	a, d := f.app("single")
	if _, err := f.mgr.FileToOpen(a.ID, d.ID); err != nil {
		t.Fatal(err)
	}
	rec, _ := f.st.Get("single/win")
	if rec.Path != path || rec.Verified != "published" {
		t.Fatalf("registro: %+v", rec)
	}
}

// El estado que dejó OpenHub 2026.12.13 (sin "partials", sin "path" ni "replaced") tiene que leerse bien:
// las descargas ya hechas siguen valiendo y se puede anotar un temporal nuevo sin romper nada.
func TestStateFileFromPreviousVersionStillLoads(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	legacy := `{
 "files": {
  "nook/win": {
   "sha256": "ab12",
   "size": 81922759,
   "mod": 1765600000000000000,
   "verified": "none",
   "version": "0.66.0",
   "at": "2026-12-13T12:00:00Z"
  }
 }
}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	st := newStateStore(path)
	r, ok := st.Get("nook/win")
	if !ok || r.Version != "0.66.0" || r.Size != 81922759 || r.Path != "" || r.Replaced != nil {
		t.Fatalf("no leyó el registro viejo: %+v ok=%v", r, ok)
	}
	if st.Partial(filepath.Join(dir, "x.part")) != "" {
		t.Fatal("no debería saber de ningún temporal")
	}
	if err := st.SetPartial(filepath.Join(dir, "x.part"), "id|10"); err != nil {
		t.Fatal(err)
	}
	if err := st.Put("nook/win", r); err != nil {
		t.Fatal(err)
	}
	again := newStateStore(path)
	if _, ok := again.Get("nook/win"); !ok || again.Partial(filepath.Join(dir, "x.part")) != "id|10" {
		t.Fatalf("lo guardado no se releyó: %+v", again)
	}
}
