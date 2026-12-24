package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// "GitHub" de mentira: /usuario/repo/releases/download/<tag>/<archivo> redirige a un "CDN" que
// entiende rangos, como hace GitHub de verdad.
type fakeGH struct {
	mu    sync.Mutex
	files map[string][]byte // ruta de la release -> contenido
	modes map[string]string
	hits  map[string][]string
	srv   *httptest.Server
}

func newFakeGH(t *testing.T) *fakeGH {
	g := &fakeGH{files: map[string][]byte{}, modes: map[string]string{}, hits: map[string][]string{}}
	g.srv = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGH) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/cdn/") {
		key := strings.TrimPrefix(r.URL.Path, "/cdn")
		g.mu.Lock()
		data := g.files[key]
		mode := g.modes[key]
		g.hits[key] = append(g.hits[key], r.Header.Get("Range"))
		n := len(g.hits[key])
		g.mu.Unlock()
		switch mode {
		case "flaky":
			if n == 1 {
				w.Header().Set("Content-Length", fmt.Sprint(len(data)))
				w.WriteHeader(200)
				w.Write(data[:len(data)/2])
				w.(http.Flusher).Flush()
				panic(http.ErrAbortHandler)
			}
		case "html":
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<html>Rate limit</html>")
			return
		case "bigger":
			data = append(append([]byte(nil), data...), 'x', 'x', 'x')
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.WriteHeader(200)
			w.Write(data)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
		return
	}
	g.mu.Lock()
	_, ok := g.files[r.URL.Path]
	g.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/cdn/"+strings.TrimPrefix(r.URL.Path, "/")+"?sig=abc", http.StatusFound)
}

func (g *fakeGH) put(path string, data []byte) {
	g.mu.Lock()
	g.files[path] = data
	g.mu.Unlock()
}

func (g *fakeGH) setMode(path, mode string) {
	g.mu.Lock()
	g.modes[path] = mode
	g.mu.Unlock()
}

func (g *fakeGH) rangesFor(path string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.hits[path]...)
}

type ghFixture struct {
	t    *testing.T
	gh   *fakeGH
	mgr  *Manager
	cat  *Catalog
	dir  string
	data []byte
}

func newGHFixture(t *testing.T) *ghFixture {
	stallTimeout = 3 * time.Second
	retryBackoff = 30 * time.Millisecond
	gh := newFakeGH(t)
	data := randBytes(11, 400_000, true)
	path := "/usuario/repo/releases/download/mi-app-v1.0.0/MiApp-1.0.0.exe"
	gh.put(path, data)
	c := &Catalog{Categories: []string{"Herramientas"}, Apps: []AppEntry{{
		ID: "mi-app", Name: "Mi App", Version: "1.0.0", Category: "Herramientas", Icon: "x.svg",
		Downloads: []Download{{ID: "win", OS: "windows", Kind: "program", Filename: "MiApp.exe", Size: int64(len(data)), SHA256: sha(data),
			URL: "https://github.com" + path}},
	}}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "descargas")
	cfg := newConfigStore(filepath.Join(tmp, "config.json"), dir)
	st := newStateStore(filepath.Join(tmp, "state.json"))
	mgr := newManager(c, cfg, st, gh.srv.URL) // el host del "GitHub" falso es el permitido en las redirecciones
	mgr.ghBase = gh.srv.URL
	t.Cleanup(mgr.Shutdown)
	return &ghFixture{t: t, gh: gh, mgr: mgr, cat: c, dir: dir, data: data}
}

func (f *ghFixture) run() Progress {
	f.t.Helper()
	if err := f.mgr.Start("mi-app", "win"); err != nil {
		f.t.Fatal(err)
	}
	a, d := f.cat.Find("mi-app", "win")
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		p := f.mgr.Status(a, d)
		switch p.Phase {
		case "downloading", "joining", "verifying":
			time.Sleep(15 * time.Millisecond)
		default:
			return p
		}
	}
	f.t.Fatal("se quedó esperando")
	return Progress{}
}

func TestGitHubDownloadVerifiesAndSaves(t *testing.T) {
	f := newGHFixture(t)
	p := f.run()
	if p.Phase != "done" || p.Verified != "published" {
		t.Fatalf("la descarga de GitHub tendría que terminar verificada con la huella publicada: %+v", p)
	}
	got, err := os.ReadFile(filepath.Join(f.dir, "Mi App", "MiApp.exe"))
	if err != nil || !bytes.Equal(got, f.data) {
		t.Fatalf("el archivo guardado no es el de la release: %v", err)
	}
	if left := leftovers(t, f.dir); len(left) != 1 {
		t.Fatalf("no tienen que quedar temporales: %v", left)
	}
}

func TestGitHubDownloadResumesWithRange(t *testing.T) {
	f := newGHFixture(t)
	key := "/usuario/repo/releases/download/mi-app-v1.0.0/MiApp-1.0.0.exe"
	f.gh.setMode(key, "flaky")
	p := f.run()
	if p.Phase != "done" || p.Verified != "published" {
		t.Fatalf("tendría que haber retomado y terminado: %+v", p)
	}
	hits := f.gh.rangesFor(key)
	if len(hits) < 2 || hits[0] != "" || !strings.HasPrefix(hits[1], "bytes=") {
		t.Fatalf("el segundo intento tendría que pedir un rango: %v", hits)
	}
}

func TestGitHubDownloadErrors(t *testing.T) {
	key := "/usuario/repo/releases/download/mi-app-v1.0.0/MiApp-1.0.0.exe"
	// El archivo ya no está.
	f := newGHFixture(t)
	f.gh.mu.Lock()
	delete(f.gh.files, key)
	f.gh.mu.Unlock()
	if p := f.run(); p.Phase != "error" || !strings.Contains(p.Error, "GitHub") || !strings.Contains(p.Error, "404") || strings.Contains(p.Error, "Drive") {
		t.Fatalf("un 404 de GitHub tiene que decir GitHub: %+v", p)
	}
	// GitHub contesta con una página en lugar del archivo.
	f = newGHFixture(t)
	f.gh.setMode(key, "html")
	if p := f.run(); p.Phase != "error" || !strings.Contains(p.Error, "GitHub devolvió una página") {
		t.Fatalf("una página HTML no es el archivo: %+v", p)
	}
	// El archivo es más grande de lo que dice el catálogo.
	f = newGHFixture(t)
	f.gh.setMode(key, "bigger")
	if p := f.run(); p.Phase != "error" || !strings.Contains(p.Error, "GitHub") {
		t.Fatalf("un tamaño distinto tiene que rechazarse: %+v", p)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "Mi App", "MiApp.exe")); err == nil {
		t.Fatal("no tiene que quedar un archivo a medias como si fuera el final")
	}
}

func TestGitHubTempFileFromDriveIsNotMixed(t *testing.T) {
	f := newGHFixture(t)
	dir := filepath.Join(f.dir, "Mi App")
	_ = os.MkdirAll(dir, 0o755)
	part := filepath.Join(dir, "MiApp.exe.part")
	_ = os.WriteFile(part, f.data[:1000], 0o644)
	// Lo que había quedado a medias era de un archivo de Drive: no se puede seguir con eso.
	if err := f.mgr.st.SetPartial(part, "idDeDrive|"+fmt.Sprint(len(f.data))); err != nil {
		t.Fatal(err)
	}
	p := f.run()
	if p.Phase != "done" || p.Verified != "published" {
		t.Fatalf("tendría que haber descartado el temporal ajeno y bajado todo de nuevo: %+v", p)
	}
	for _, h := range f.gh.rangesFor("/usuario/repo/releases/download/mi-app-v1.0.0/MiApp-1.0.0.exe") {
		if h != "" {
			t.Fatalf("no tendría que haber pedido un rango sobre un temporal ajeno: %q", h)
		}
	}
}

func TestSwappingCatalogDoesNotBreakRunningCode(t *testing.T) {
	f := newGHFixture(t)
	// Se reemplaza el catálogo por uno sin la app: Start tiene que decir que no existe, sin romperse.
	f.mgr.SetCatalog(&Catalog{Categories: []string{"Herramientas"}})
	if err := f.mgr.Start("mi-app", "win"); err == nil {
		t.Fatal("una app que ya no está en el catálogo no se puede bajar")
	}
	f.mgr.SetCatalog(f.cat)
	if p := f.run(); p.Phase != "done" {
		t.Fatalf("con el catálogo de vuelta tendría que andar: %+v", p)
	}
}
