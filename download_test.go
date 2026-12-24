package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard)
	os.Exit(m.Run())
}

// ---------------------------------------------------------------- "Drive" falso

type fakeDrive struct {
	mu    sync.Mutex
	files map[string][]byte
	modes map[string]string
	hits  map[string][]string // id -> encabezados Range de cada pedido
	srv   *httptest.Server
}

func newFakeDrive() *fakeDrive {
	f := &fakeDrive{files: map[string][]byte{}, modes: map[string]string{}, hits: map[string][]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	return f
}

func (f *fakeDrive) setMode(id, mode string) {
	f.mu.Lock()
	f.modes[id] = mode
	f.mu.Unlock()
}

func (f *fakeDrive) hitsFor(id string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.hits[id]...)
}

func (f *fakeDrive) serve(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	f.mu.Lock()
	data, ok := f.files[id]
	mode := f.modes[id]
	f.hits[id] = append(f.hits[id], r.Header.Get("Range"))
	n := len(f.hits[id])
	f.mu.Unlock()
	if !ok {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(404)
		io.WriteString(w, "<html><body>Not Found</body></html>")
		return
	}
	switch mode {
	case "interstitial":
		if r.URL.Query().Get("uuid") == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<html><body><p>Google Drive can't scan this file for viruses.</p>
<form id="download-form" action="%s/download" method="get">
<input type="submit" value="Download anyway">
<input type="hidden" name="id" value="%s">
<input type="hidden" name="export" value="download">
<input type="hidden" name="confirm" value="t">
<input type="hidden" name="uuid" value="abc-123">
</form></body></html>`, f.srv.URL, id)
			return
		}
	case "quota":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, "<html><body>Sorry, you can't view or download this file at this time. Too many users have viewed or downloaded this file recently.</body></html>")
		return
	case "private":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<html><body><a href="https://accounts.google.com/ServiceLogin?x=1">Sign in</a></body></html>`)
		return
	case "flaky":
		if n == 1 {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.WriteHeader(200)
			w.Write(data[:len(data)/2])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler) // corta la conexión a la mitad
		}
	case "norange":
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		w.WriteHeader(200)
		w.Write(data)
		return
	case "slow":
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		w.WriteHeader(200)
		for off := 0; off < len(data); off += 20000 {
			end := min(off+20000, len(data))
			if _, err := w.Write(data[off:end]); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			time.Sleep(40 * time.Millisecond)
		}
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// ---------------------------------------------------------------- catálogo de prueba

func sha(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func randBytes(seed int64, n int, exe bool) []byte {
	r := rand.New(rand.NewSource(seed))
	b := make([]byte, n)
	r.Read(b)
	if exe {
		b[0], b[1] = 'M', 'Z'
	}
	return b
}

type fixture struct {
	t    *testing.T
	fd   *fakeDrive
	cat  *Catalog
	mgr  *Manager
	cfg  *ConfigStore
	st   *StateStore
	dir  string
	data map[string][]byte // nombre de archivo final -> contenido
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	stallTimeout = 3 * time.Second
	retryBackoff = 50 * time.Millisecond
	fd := newFakeDrive()
	t.Cleanup(fd.srv.Close)

	single := randBytes(1, 300_000, true)
	nohash := randBytes(2, 120_000, true)
	multiAll := randBytes(3, 277_777, true)
	notexe := randBytes(4, 50_000, false)
	arch := randBytes(5, 150_000, false)
	big := randBytes(6, 900_000, true)

	fd.files["id-single-0000"] = single
	fd.files["id-nohash-0000"] = nohash
	fd.files["id-multi-part0"] = multiAll[:200_000]
	fd.files["id-multi-part1"] = multiAll[200_000:]
	fd.files["id-notexe-0000"] = notexe
	fd.files["id-arch-000000"] = arch
	fd.files["id-badhash-000"] = single
	fd.files["id-big-0000000"] = big

	c := &Catalog{Categories: []string{"Herramientas"}}
	add := func(id, name string, d Download) {
		c.Apps = append(c.Apps, AppEntry{ID: id, Name: name, Version: "1.0", Category: "Herramientas", Icon: "x.svg", Downloads: []Download{d}})
	}
	add("single", "Single", Download{ID: "win", OS: "windows", Kind: "installer", Filename: "single-setup.exe", Size: int64(len(single)), SHA256: sha(single), Drive: "id-single-0000"})
	add("nohash", "Nohash", Download{ID: "win", OS: "windows", Kind: "program", Filename: "nohash.exe", Size: int64(len(nohash)), Drive: "id-nohash-0000"})
	add("multi", "Multi", Download{ID: "win", OS: "windows", Kind: "installer", Filename: "multi.exe", Size: int64(len(multiAll)), SHA256: sha(multiAll),
		Parts: []Part{{Name: "multi.exe.parte00", Size: 200_000, Drive: "id-multi-part0"}, {Name: "multi.exe.parte01", Size: int64(len(multiAll)) - 200_000, Drive: "id-multi-part1"}}})
	add("badhash", "Badhash", Download{ID: "win", OS: "windows", Kind: "installer", Filename: "bad.exe", Size: int64(len(single)), SHA256: strings.Repeat("ab", 32), Drive: "id-badhash-000"})
	add("notexe", "Notexe", Download{ID: "win", OS: "windows", Kind: "installer", Filename: "notexe.exe", Size: int64(len(notexe)), Drive: "id-notexe-0000"})
	add("arch", "Arch", Download{ID: "lin", OS: "linux", Kind: "archive", Filename: "pkg.tar.gz", Size: int64(len(arch)), SHA256: sha(arch), Drive: "id-arch-000000"})
	add("wrongsize", "Wrongsize", Download{ID: "win", OS: "windows", Kind: "installer", Filename: "ws.exe", Size: int64(len(single)) + 10, Drive: "id-single-0000"})
	add("gone", "Gone", Download{ID: "win", OS: "windows", Kind: "installer", Filename: "gone.exe", Size: 1000, Drive: "id-does-not-exist"})
	add("big", "Big", Download{ID: "win", OS: "windows", Kind: "installer", Filename: "big.exe", Size: int64(len(big)), SHA256: sha(big), Drive: "id-big-0000000"})
	if err := c.Validate(); err != nil {
		t.Fatalf("catálogo de prueba inválido: %v", err)
	}
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "descargas")
	cfg := newConfigStore(filepath.Join(tmp, "config.json"), dir)
	st := newStateStore(filepath.Join(tmp, "state.json"))
	mgr := newManager(c, cfg, st, fd.srv.URL)
	t.Cleanup(mgr.Shutdown)
	return &fixture{t: t, fd: fd, cat: c, mgr: mgr, cfg: cfg, st: st, dir: dir, data: map[string][]byte{
		"single": single, "nohash": nohash, "multi": multiAll, "notexe": notexe, "arch": arch, "big": big,
	}}
}

func (f *fixture) app(id string) (*AppEntry, *Download) {
	a, d := f.cat.Find(id, f.cat.Apps[0].Downloads[0].ID)
	if a == nil {
		for i := range f.cat.Apps {
			if f.cat.Apps[i].ID == id {
				return &f.cat.Apps[i], &f.cat.Apps[i].Downloads[0]
			}
		}
	}
	return a, d
}

func (f *fixture) start(id string) {
	f.t.Helper()
	a, d := f.app(id)
	if err := f.mgr.Start(a.ID, d.ID); err != nil {
		f.t.Fatalf("Start(%s): %v", id, err)
	}
}

// wait espera a que la descarga deje de estar en curso.
func (f *fixture) wait(id string) Progress {
	f.t.Helper()
	a, d := f.app(id)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		p := f.mgr.Status(a, d)
		switch p.Phase {
		case "downloading", "joining", "verifying":
			time.Sleep(20 * time.Millisecond)
		default:
			return p
		}
	}
	f.t.Fatalf("%s: se quedó esperando", id)
	return Progress{}
}

// seedPartial deja un temporal a medio bajar como lo dejaría OpenHub al pausar (con su anotación).
func (f *fixture) seedPartial(id string, data []byte) {
	f.t.Helper()
	a, d := f.app(id)
	dir := filepath.Join(f.dir, a.Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	part := filepath.Join(dir, d.Filename+".part")
	if err := os.WriteFile(part, data, 0o644); err != nil {
		f.t.Fatal(err)
	}
	if err := f.st.SetPartial(part, partTag(d.Items()[0])); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) finalPath(id string) string {
	a, d := f.app(id)
	return filepath.Join(f.dir, a.Name, d.Filename)
}

func leftovers(t *testing.T, dir string) []string {
	var out []string
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			out = append(out, filepath.Base(p))
		}
		return nil
	})
	return out
}

// ---------------------------------------------------------------- pruebas

func TestCatalogEmbedded(t *testing.T) {
	c, err := parseCatalog(catalogJSON)
	if err != nil {
		t.Fatalf("el catálogo incluido en el programa no es válido: %v", err)
	}
	if len(c.Apps) != 4 {
		t.Fatalf("esperaba 4 apps, hay %d", len(c.Apps))
	}
	_, w := c.Find("othix-studio", "win")
	if w == nil || len(w.Parts) != 2 || w.Size != 118650468 || w.SHA256 != "544b1e2d7cd1fc95d8f4ed9adc8c4edcb809da0d700fd438c53783aedd2c349b" {
		t.Fatalf("Othix Studio para Windows mal cargado: %+v", w)
	}
	app, bv := c.Find("boveda-inversiones", "win")
	if bv == nil || app.Name != "Bóveda Inversiones" || app.DirName() != "Boveda Inversiones" || app.Version != "1.4.2" ||
		bv.Size != 137424082 || bv.Drive != "1Jz1pU2PtEI_cmcS8TtG0H3fherPg_679" || bv.Kind != "program" || bv.OS != "windows" {
		t.Fatalf("Bóveda Inversiones mal cargada: %+v %+v", app, bv)
	}
	ouApp, ou := c.Find("openuninstaller", "win")
	if ou == nil || ouApp.Version != "1.6.0" || ou.Size != 66553168 || ou.Drive != "1huIb0JsfrvZfbbWiawiSN2aAdjVCravx" || ou.Filename != "OpenUninstaller.exe" {
		t.Fatalf("OpenUninstaller 1.6.0 mal cargado: %+v", ou)
	}
}

func TestCatalogValidationRejectsBadData(t *testing.T) {
	good := func() *Catalog {
		return &Catalog{Categories: []string{"A"}, Apps: []AppEntry{{ID: "x", Name: "X", Category: "A", Icon: "x.svg",
			Downloads: []Download{{ID: "d", OS: "windows", Kind: "installer", Filename: "x.exe", Size: 10, Drive: "abcdefghij1"}}}}}
	}
	if err := good().Validate(); err != nil {
		t.Fatalf("el catálogo bueno falló: %v", err)
	}
	accent := good()
	accent.Apps[0].Name, accent.Apps[0].Folder = "Bóveda Inversiones", "Boveda Inversiones"
	if err := accent.Validate(); err != nil {
		t.Fatalf("un nombre con acento y carpeta sin acento tendría que valer: %v", err)
	}
	if got := accent.Apps[0].DirName(); got != "Boveda Inversiones" {
		t.Fatalf("la carpeta tendría que ser la indicada, salió %q", got)
	}
	cases := map[string]func(c *Catalog){
		"ruta con ..":                     func(c *Catalog) { c.Apps[0].Downloads[0].Filename = "..\\evil.exe" },
		"ruta con barra":                  func(c *Catalog) { c.Apps[0].Downloads[0].Filename = "a/b.exe" },
		"nombre de app con ..":            func(c *Catalog) { c.Apps[0].Name = "../X" },
		"id de Drive inválido":            func(c *Catalog) { c.Apps[0].Downloads[0].Drive = "x y" },
		"hash inválido":                   func(c *Catalog) { c.Apps[0].Downloads[0].SHA256 = "123" },
		"nombre con acento y sin carpeta": func(c *Catalog) { c.Apps[0].Name = "Bóveda" },
		"carpeta con acento":              func(c *Catalog) { c.Apps[0].Folder = "Bóveda" },
		"carpeta con ruta":                func(c *Catalog) { c.Apps[0].Folder = "a/b" },
		"carpeta con ..":                  func(c *Catalog) { c.Apps[0].Folder = "a..b" },
		"carpeta que termina en punto":    func(c *Catalog) { c.Apps[0].Folder = "abc." },
		"carpeta que termina en espacio":  func(c *Catalog) { c.Apps[0].Folder = "abc " },
		"nombre con salto de línea":       func(c *Catalog) { c.Apps[0].Name = "X\nY"; c.Apps[0].Folder = "XY" },
		"categoría inexistente":           func(c *Catalog) { c.Apps[0].Category = "Z" },
		"partes que no suman": func(c *Catalog) {
			d := &c.Apps[0].Downloads[0]
			d.Drive = ""
			d.Parts = []Part{{Name: "x.exe.p0", Size: 4, Drive: "abcdefghij1"}, {Name: "x.exe.p1", Size: 4, Drive: "abcdefghij2"}}
		},
	}
	for name, mut := range cases {
		c := good()
		mut(c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: debería rechazarse", name)
		}
	}
}

func TestSingleDownloadVerified(t *testing.T) {
	f := newFixture(t)
	f.start("single")
	p := f.wait("single")
	if p.Phase != "done" || p.Verified != "published" {
		t.Fatalf("esperaba done/published, vino %+v", p)
	}
	got, err := os.ReadFile(f.finalPath("single"))
	if err != nil || !bytes.Equal(got, f.data["single"]) {
		t.Fatalf("el archivo final no coincide (err=%v)", err)
	}
	if p.SHA256 != sha(f.data["single"]) {
		t.Fatalf("SHA-256 informada distinta")
	}
	if l := leftovers(t, f.dir); len(l) != 1 {
		t.Fatalf("sobraron archivos temporales: %v", l)
	}
}

func TestSingleWithoutPublishedHash(t *testing.T) {
	f := newFixture(t)
	f.start("nohash")
	p := f.wait("nohash")
	if p.Phase != "done" || p.Verified != "none" || p.SHA256 != sha(f.data["nohash"]) {
		t.Fatalf("esperaba done/none con SHA calculada, vino %+v", p)
	}
}

func TestMultiPartJoin(t *testing.T) {
	f := newFixture(t)
	f.start("multi")
	p := f.wait("multi")
	if p.Phase != "done" || p.Verified != "published" {
		t.Fatalf("esperaba done/published, vino %+v", p)
	}
	got, _ := os.ReadFile(f.finalPath("multi"))
	if !bytes.Equal(got, f.data["multi"]) {
		t.Fatalf("el archivo unido no coincide con el original")
	}
	if l := leftovers(t, f.dir); len(l) != 1 || l[0] != "multi.exe" {
		t.Fatalf("debería quedar sólo multi.exe, quedó %v", l)
	}
}

func TestHashMismatchDeletesEverything(t *testing.T) {
	f := newFixture(t)
	f.start("badhash")
	p := f.wait("badhash")
	if p.Phase != "error" || !strings.Contains(p.Error, "SHA-256") {
		t.Fatalf("esperaba error de huella, vino %+v", p)
	}
	if l := leftovers(t, f.dir); len(l) != 0 {
		t.Fatalf("no debería quedar nada, quedó %v", l)
	}
}

func TestNotAProgramIsRejected(t *testing.T) {
	f := newFixture(t)
	f.start("notexe")
	p := f.wait("notexe")
	if p.Phase != "error" || !strings.Contains(p.Error, "no es un programa de Windows") {
		t.Fatalf("vino %+v", p)
	}
	if l := leftovers(t, f.dir); len(l) != 0 {
		t.Fatalf("quedó %v", l)
	}
}

func TestSizeMismatchIsRejected(t *testing.T) {
	f := newFixture(t)
	f.start("wrongsize")
	p := f.wait("wrongsize")
	if p.Phase != "error" || !strings.Contains(p.Error, "otro tamaño") {
		t.Fatalf("vino %+v", p)
	}
}

func TestResumeUsesRange(t *testing.T) {
	f := newFixture(t)
	f.seedPartial("single", f.data["single"][:100_000])
	if p := f.mgr.Status(f.app("single")); p.Phase != "partial" || p.Received != 100_000 {
		t.Fatalf("antes de retomar esperaba partial/100000, vino %+v", p)
	}
	f.start("single")
	p := f.wait("single")
	if p.Phase != "done" {
		t.Fatalf("vino %+v", p)
	}
	got, _ := os.ReadFile(f.finalPath("single"))
	if !bytes.Equal(got, f.data["single"]) {
		t.Fatal("contenido distinto después de retomar")
	}
	hits := f.fd.hitsFor("id-single-0000")
	if len(hits) != 1 || hits[0] != "bytes=100000-" {
		t.Fatalf("esperaba un pedido con Range bytes=100000-, hubo %v", hits)
	}
}

func TestServerIgnoresRange(t *testing.T) {
	f := newFixture(t)
	f.fd.setMode("id-single-0000", "norange")
	f.seedPartial("single", f.data["single"][:100_000])
	f.start("single")
	p := f.wait("single")
	got, _ := os.ReadFile(f.finalPath("single"))
	if p.Phase != "done" || !bytes.Equal(got, f.data["single"]) {
		t.Fatalf("vino %+v", p)
	}
}

func TestRetriesAfterConnectionCut(t *testing.T) {
	f := newFixture(t)
	f.fd.setMode("id-single-0000", "flaky")
	f.start("single")
	p := f.wait("single")
	got, _ := os.ReadFile(f.finalPath("single"))
	if p.Phase != "done" || !bytes.Equal(got, f.data["single"]) {
		t.Fatalf("vino %+v", p)
	}
	hits := f.fd.hitsFor("id-single-0000")
	if len(hits) < 2 || hits[0] != "" || !strings.HasPrefix(hits[1], "bytes=") {
		t.Fatalf("esperaba un segundo pedido con Range, hubo %v", hits)
	}
}

func TestDriveConfirmationPage(t *testing.T) {
	f := newFixture(t)
	f.fd.setMode("id-single-0000", "interstitial")
	f.start("single")
	p := f.wait("single")
	got, _ := os.ReadFile(f.finalPath("single"))
	if p.Phase != "done" || !bytes.Equal(got, f.data["single"]) {
		t.Fatalf("vino %+v", p)
	}
}

func TestQuotaPage(t *testing.T) {
	f := newFixture(t)
	f.fd.setMode("id-single-0000", "quota")
	f.start("single")
	p := f.wait("single")
	if p.Phase != "error" || !strings.Contains(p.Error, "demasiadas descargas") {
		t.Fatalf("vino %+v", p)
	}
	if n := len(f.fd.hitsFor("id-single-0000")); n != 1 {
		t.Fatalf("no debería reintentar un límite de Drive (pedidos: %d)", n)
	}
}

func TestPrivateFilePage(t *testing.T) {
	f := newFixture(t)
	f.fd.setMode("id-single-0000", "private")
	f.start("single")
	p := f.wait("single")
	if p.Phase != "error" || !strings.Contains(p.Error, "ya no es público") {
		t.Fatalf("vino %+v", p)
	}
}

func TestFileNotFound(t *testing.T) {
	f := newFixture(t)
	f.start("gone")
	p := f.wait("gone")
	if p.Phase != "error" || !strings.Contains(p.Error, "ya no está en Google Drive") {
		t.Fatalf("vino %+v", p)
	}
}

func TestPauseAndResume(t *testing.T) {
	f := newFixture(t)
	f.fd.setMode("id-big-0000000", "slow")
	f.start("big")
	a, d := f.app("big")
	deadline := time.Now().Add(5 * time.Second)
	for f.mgr.Status(a, d).Received < 100_000 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	f.mgr.Pause(a.ID, d.ID)
	p := f.wait("big")
	if p.Phase != "partial" || p.Received <= 0 || p.Received >= d.Size {
		t.Fatalf("después de pausar esperaba partial, vino %+v", p)
	}
	f.fd.setMode("id-big-0000000", "")
	f.start("big")
	p = f.wait("big")
	got, _ := os.ReadFile(f.finalPath("big"))
	if p.Phase != "done" || !bytes.Equal(got, f.data["big"]) {
		t.Fatalf("vino %+v", p)
	}
}

func TestConcurrencyLimit(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{"single", "nohash", "big", "arch"} {
		f.fd.setMode(map[string]string{"single": "id-single-0000", "nohash": "id-nohash-0000", "big": "id-big-0000000", "arch": "id-arch-000000"}[id], "slow")
	}
	f.start("single")
	f.start("nohash")
	f.start("big")
	a, d := f.app("arch")
	err := f.mgr.Start(a.ID, d.ID)
	if _, ok := err.(userError); !ok {
		t.Fatalf("la cuarta descarga debería rechazarse con un mensaje, vino %v", err)
	}
}

func TestOpenChecksFileHasNotChanged(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{"single", "nohash"} {
		f.start(id)
		if p := f.wait(id); p.Phase != "done" {
			t.Fatalf("%s: %+v", id, p)
		}
		a, d := f.app(id)
		path, err := f.mgr.FileToOpen(a.ID, d.ID)
		if err != nil || path != f.finalPath(id) {
			t.Fatalf("%s: FileToOpen debería andar sin cambios: %v", id, err)
		}
		// alguien cambia el archivo (mismo tamaño, otro contenido)
		time.Sleep(20 * time.Millisecond)
		b := append([]byte(nil), f.data[id]...)
		b[len(b)-1] ^= 0xff
		os.WriteFile(f.finalPath(id), b, 0o644)
		if _, err := f.mgr.FileToOpen(a.ID, d.ID); err == nil {
			t.Fatalf("%s: tendría que negarse a abrir un archivo modificado", id)
		} else if _, ok := err.(userError); !ok {
			t.Fatalf("%s: el error debería ser un mensaje para la persona: %v", id, err)
		}
	}
}

// Cambiar el contenido y volver a poner el mismo tamaño y la misma fecha no alcanza para engañar.
func TestOpenRehashesEvenWithSameSizeAndDate(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{"single", "nohash"} {
		f.start(id)
		if p := f.wait(id); p.Phase != "done" {
			t.Fatalf("%s: %+v", id, p)
		}
		a, d := f.app(id)
		before, err := os.Stat(f.finalPath(id))
		if err != nil {
			t.Fatal(err)
		}
		b := append([]byte(nil), f.data[id]...)
		b[len(b)-1] ^= 0xff
		if err := os.WriteFile(f.finalPath(id), b, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(f.finalPath(id), before.ModTime(), before.ModTime()); err != nil {
			t.Fatal(err)
		}
		if _, err := f.mgr.FileToOpen(a.ID, d.ID); err == nil {
			t.Fatalf("%s: abrió un archivo cambiado", id)
		}
	}
}

func TestStrayDLL(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "App-setup.exe"), []byte("MZ"), 0o644)
	if n := strayDLL(dir); n != "" {
		t.Fatalf("no hay ninguna DLL: %q", n)
	}
	os.WriteFile(filepath.Join(dir, "version.DLL"), []byte("MZ"), 0o644)
	if n := strayDLL(dir); n != "version.DLL" {
		t.Fatalf("tenía que verla: %q", n)
	}
}

func TestOpenRefusesNonPrograms(t *testing.T) {
	f := newFixture(t)
	f.start("arch")
	if p := f.wait("arch"); p.Phase != "done" {
		t.Fatalf("%+v", p)
	}
	a, d := f.app("arch")
	if _, err := f.mgr.FileToOpen(a.ID, d.ID); err == nil {
		t.Fatal("un .tar.gz no se debería abrir desde OpenHub")
	}
	if p, err := f.mgr.PathToReveal(a.ID, d.ID); err != nil || p != f.finalPath("arch") {
		t.Fatalf("mostrar en carpeta: %v %v", p, err)
	}
}

func TestStartingTwiceAfterDoneIsRefused(t *testing.T) {
	f := newFixture(t)
	f.start("nohash")
	f.wait("nohash")
	a, d := f.app("nohash")
	if err := f.mgr.Start(a.ID, d.ID); err == nil {
		t.Fatal("no debería volver a bajar un archivo ya descargado")
	}
}

func TestRedirectsToOtherSitesAreBlocked(t *testing.T) {
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "MZ evil") }))
	defer evil.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/x", http.StatusFound)
	}))
	defer redir.Close()
	f := newFixture(t)
	f.mgr = newManager(f.cat, f.cfg, f.st, redir.URL) // "Drive" que redirige a otro host
	t.Cleanup(f.mgr.Shutdown)
	f.start("nohash")
	p := f.wait("nohash")
	if p.Phase != "error" || !strings.Contains(p.Error, "no permite") {
		t.Fatalf("vino %+v", p)
	}
}

func TestParseInterstitialRejectsForeignAction(t *testing.T) {
	body := []byte(`<form id="download-form" action="https://evil.example.com/get" method="get"><input type="hidden" name="id" value="1"></form>`)
	cur, _ := url.Parse("https://drive.usercontent.google.com/download?id=1")
	if _, err := parseInterstitial(body, cur, "drive.usercontent.google.com"); err == nil {
		t.Fatal("tendría que rechazar un formulario que apunta a otro sitio")
	}
	ok := []byte(`<form id="download-form" action="https://drive.usercontent.google.com/download" method="get">
<input type="hidden" name="id" value="ABC"><input type="hidden" name="uuid" value="u&amp;1"></form>`)
	got, err := parseInterstitial(ok, cur, "drive.usercontent.google.com")
	if err != nil || !strings.Contains(got, "id=ABC") || !strings.Contains(got, "uuid=u%261") {
		t.Fatalf("vino %q %v", got, err)
	}
}

// A qué sitios puede mandar una redirección: sólo a los de Google y GitHub por https (y al servidor de pruebas, si lo hay).
func TestAllowedHostForRedirects(t *testing.T) {
	for _, c := range []struct {
		url, base string
		want      bool
	}{
		{"https://github.com/u/r/releases/download/t/a.exe", "", true},
		{"https://objects.githubusercontent.com/x", "", true},
		{"https://release-assets.githubusercontent.com/x", "", true},
		{"http://objects.githubusercontent.com/x", "", false},
		{"http://github.com/x", "", false},
		{"https://evilgithub.com/x", "", false},
		{"https://github.com.evil.example/x", "", false},
		{"https://githubusercontent.com.evil.example/x", "", false},
		{"https://drive.google.com/uc?id=1", "", true},
		{"https://doc-0g-0g-docs.googleusercontent.com/x", "", true},
		{"http://drive.google.com/x", "", false},
		{"https://evilgoogle.com/x", "", false},
		{"https://google.com.evil.example/x", "", false},
		{"http://127.0.0.1:1234/x", "127.0.0.1:1234", true},
		{"http://127.0.0.1:9999/x", "127.0.0.1:1234", false},
		{"http://127.0.0.1:1234/x", "", false},
	} {
		u, err := url.Parse(c.url)
		if err != nil {
			t.Fatal(err)
		}
		if got := allowedHost(u, c.base); got != c.want {
			t.Errorf("allowedHost(%s, %q) = %v, tenía que ser %v", c.url, c.base, got, c.want)
		}
	}
}
