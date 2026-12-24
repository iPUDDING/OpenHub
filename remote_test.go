package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"openhub/internal/catalog"
	"openhub/internal/hubcfg"
)

// ---------------------------------------------------------------- lista online

type listServer struct {
	mu     sync.Mutex
	body   []byte
	status int
	ctype  string
	etag   string
	hits   int
	srv    *httptest.Server
}

func newListServer(t *testing.T) *listServer {
	ls := &listServer{status: 200}
	ls.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ls.mu.Lock()
		defer ls.mu.Unlock()
		ls.hits++
		if ls.etag != "" {
			w.Header().Set("ETag", ls.etag)
			if r.Header.Get("If-None-Match") == ls.etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		if ls.ctype != "" {
			w.Header().Set("Content-Type", ls.ctype)
		}
		w.WriteHeader(ls.status)
		w.Write(ls.body)
	}))
	t.Cleanup(ls.srv.Close)
	return ls
}

func (ls *listServer) set(body []byte) {
	ls.mu.Lock()
	ls.body, ls.status = body, 200
	ls.mu.Unlock()
}

type remoteEnv struct {
	t        *testing.T
	priv     ed25519.PrivateKey
	pub      ed25519.PublicKey
	ls       *listServer
	embedded *Catalog
	mgr      *Manager
	rl       *remoteList
	dataDir  string
	cfg      *hubcfg.Config
}

func embeddedForTests(t *testing.T) *Catalog {
	c, err := parseCatalog(catalogJSON)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func newRemoteEnv(t *testing.T, minSeq int64) *remoteEnv {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	ls := newListServer(t)
	emb := embeddedForTests(t)
	dir := t.TempDir()
	cfg := &hubcfg.Config{V: 1, Keys: []catalog.PublicKey{catalog.NewPublicKey(pub)}, ListURL: ls.srv.URL + "/lista.json", MinSeq: minSeq}
	e := &remoteEnv{t: t, priv: priv, pub: pub, ls: ls, embedded: emb, dataDir: dir, cfg: cfg}
	e.restart()
	return e
}

// restart simula cerrar y volver a abrir OpenHub (con el catálogo incluido y la misma carpeta de datos).
func (e *remoteEnv) restart() {
	tmp := e.t.TempDir()
	cfgStore := newConfigStore(filepath.Join(tmp, "config.json"), filepath.Join(tmp, "d"))
	st := newStateStore(filepath.Join(tmp, "state.json"))
	e.mgr = newManager(embeddedForTests(e.t), cfgStore, st, "")
	e.t.Cleanup(e.mgr.Shutdown)
	e.rl = newRemoteList(e.cfg, e.mgr, e.embedded, e.dataDir, "")
	e.rl.checkURL = func(string) error { return nil }
}

func newGHApp(id, ver string) AppEntry {
	return AppEntry{
		ID: id, Name: "App " + id, Version: ver, Category: "Herramientas", Icon: "app-nook.svg",
		Tagline: "Una app.", Description: "Hace cosas.", Details: []string{"x"}, Changes: []string{"Cambió algo"},
		Downloads: []Download{{
			ID: "win", Label: "Windows", OS: "windows", Kind: "program", Primary: true, Filename: id + ".exe", Size: 5000,
			SHA256: strings.Repeat("c", 64), URL: "https://github.com/usuario/repo/releases/download/" + id + "-v" + ver + "/" + id + "-" + ver + ".exe",
		}},
	}
}

func (e *remoteEnv) signed(seq int64, mutate func(c *Catalog)) []byte {
	c := embeddedForTests(e.t)
	c.Apps = append(c.Apps, newGHApp("nueva", "1.0.0"))
	if mutate != nil {
		mutate(c)
	}
	raw, err := catalog.Sign(e.priv, &catalog.Payload{Seq: seq, Issued: time.Now().Format(time.RFC3339), Catalog: *c})
	if err != nil {
		e.t.Fatal(err)
	}
	return raw
}

func (e *remoteEnv) refresh() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return e.rl.Refresh(ctx)
}

func (e *remoteEnv) appCount() int { return len(e.mgr.Catalog().Apps) }

func TestRemoteAppliesSignedList(t *testing.T) {
	e := newRemoteEnv(t, 0)
	base := e.appCount()
	e.ls.set(e.signed(3, nil))
	if err := e.refresh(); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if e.appCount() != base+1 || e.mgr.Catalog().App("nueva") == nil {
		t.Fatal("la app nueva de la lista online no aparece en el catálogo")
	}
	if s := e.rl.Status(); !s.OK || s.Source != "online" || s.Seq != 3 || s.Error != "" || s.KeyID != catalog.KeyID(e.pub) {
		t.Fatalf("estado raro: %+v", s)
	}
	// Se bajó una lista más nueva con una versión nueva de la misma app.
	e.ls.set(e.signed(4, func(c *Catalog) { c.Apps[len(c.Apps)-1] = newGHApp("nueva", "1.1.0") }))
	if err := e.refresh(); err != nil {
		t.Fatal(err)
	}
	if got := e.mgr.Catalog().App("nueva").Version; got != "1.1.0" {
		t.Fatalf("no se aplicó la lista número 4: versión %s", got)
	}
}

func TestRemoteCacheSurvivesRestart(t *testing.T) {
	e := newRemoteEnv(t, 0)
	e.ls.set(e.signed(5, nil))
	if err := e.refresh(); err != nil {
		t.Fatal(err)
	}
	e.ls.srv.Close() // sin internet ni servidor
	e.restart()
	if e.mgr.Catalog().App("nueva") != nil {
		t.Fatal("antes de cargar lo guardado no tendría que estar la app")
	}
	e.rl.LoadCache()
	if e.mgr.Catalog().App("nueva") == nil || e.rl.Status().Source != "guardada" || e.rl.Status().Seq != 5 {
		t.Fatalf("la lista guardada no se aplicó: %+v", e.rl.Status())
	}
	if err := e.refresh(); err == nil {
		t.Fatal("sin servidor tendría que dar error")
	}
	if s := e.rl.Status(); s.OK || !strings.Contains(s.Error, "No pude consultar") || e.mgr.Catalog().App("nueva") == nil {
		t.Fatalf("sin internet tiene que seguir con lo guardado y avisar: %+v", s)
	}
}

func TestRemoteRejectsBadSignatureAndKeepsCurrent(t *testing.T) {
	e := newRemoteEnv(t, 0)
	e.ls.set(e.signed(2, nil))
	if err := e.refresh(); err != nil {
		t.Fatal(err)
	}
	// Un atacante que controla el sitio pone una lista firmada con otra llave.
	_, evil, _ := ed25519.GenerateKey(rand.Reader)
	c := embeddedForTests(t)
	c.Apps = append(c.Apps, newGHApp("malware", "9.9.9"))
	raw, _ := catalog.Sign(evil, &catalog.Payload{Seq: 99, Issued: "x", Catalog: *c})
	e.ls.set(raw)
	if err := e.refresh(); err == nil {
		t.Fatal("una lista con firma ajena tendría que rechazarse")
	}
	if e.mgr.Catalog().App("malware") != nil || e.mgr.Catalog().App("nueva") == nil {
		t.Fatal("la lista falsa no puede tocar el catálogo en uso")
	}
	if s := e.rl.Status(); s.OK || !strings.Contains(s.Error, "firma") || s.Seq != 2 {
		t.Fatalf("estado después de un rechazo: %+v", s)
	}
	// Una lista buena con el contenido adulterado después de firmar.
	good := e.signed(7, nil)
	var env catalog.Envelope
	_ = json.Unmarshal(good, &env)
	env.Payload = strings.Replace(env.Payload, "usuario/repo", "atacante/repo", 1)
	tampered, _ := json.Marshal(env)
	e.ls.set(tampered)
	if err := e.refresh(); err == nil || e.rl.Status().Seq != 2 {
		t.Fatalf("una lista adulterada tendría que rechazarse: %v", err)
	}
}

func TestRemoteIgnoresOlderLists(t *testing.T) {
	e := newRemoteEnv(t, 0)
	e.ls.set(e.signed(5, nil))
	_ = e.refresh()
	// El sitio todavía sirve la lista vieja (la firma es buena, pero es anterior).
	e.ls.set(e.signed(4, func(c *Catalog) { c.Apps = c.Apps[:1] }))
	if err := e.refresh(); err != nil {
		t.Fatalf("una lista vieja no es un error: %v", err)
	}
	if e.appCount() < 5 || e.rl.Status().Seq != 5 {
		t.Fatal("no se puede volver a una lista anterior")
	}
	// Una configuración con número mínimo: las menores se ignoran desde el primer momento.
	e2 := newRemoteEnv(t, 10)
	e2.ls.set(e2.signed(9, nil))
	_ = e2.refresh()
	if e2.mgr.Catalog().App("nueva") != nil || e2.rl.Status().Seq != 0 {
		t.Fatal("una lista por debajo del mínimo configurado tendría que ignorarse")
	}
	e2.ls.set(e2.signed(10, nil))
	_ = e2.refresh()
	if e2.mgr.Catalog().App("nueva") == nil {
		t.Fatal("una lista igual al mínimo tiene que aceptarse")
	}
}

func TestRemoteRejectsInvalidContent(t *testing.T) {
	cases := map[string]func(c *Catalog){
		"archivo nuevo sin huella": func(c *Catalog) { c.Apps[len(c.Apps)-1].Downloads[0].SHA256 = "" },
		"enlace fuera de GitHub": func(c *Catalog) {
			c.Apps[len(c.Apps)-1].Downloads[0].URL = "https://evil.example/u/r/releases/download/t/a.exe"
		},
		"app con carpeta mala":    func(c *Catalog) { c.Apps[len(c.Apps)-1].Folder = "../fuera" },
		"categoría que no existe": func(c *Catalog) { c.Apps[len(c.Apps)-1].Category = "Otra" },
	}
	for name, mut := range cases {
		e := newRemoteEnv(t, 0)
		e.ls.set(e.signed(2, mut))
		if err := e.refresh(); err == nil {
			t.Errorf("%s: tendría que rechazarse", name)
			continue
		}
		if e.mgr.Catalog().App("nueva") != nil || e.rl.Status().OK || !strings.Contains(e.rl.Status().Error, "datos que no puedo usar") {
			t.Errorf("%s: estado incorrecto: %+v", name, e.rl.Status())
		}
	}
}

func TestRemoteNotAList(t *testing.T) {
	e := newRemoteEnv(t, 0)
	e.ls.ctype = "text/html"
	e.ls.set([]byte("<html>Se superó la cuota</html>"))
	if err := e.refresh(); err == nil || !strings.Contains(e.rl.Status().Error, "no es una lista") {
		t.Fatalf("una página HTML no es una lista: %v %+v", err, e.rl.Status())
	}
	e.ls.mu.Lock()
	e.ls.status, e.ls.body = 500, []byte("x")
	e.ls.mu.Unlock()
	if err := e.refresh(); err == nil || e.rl.Status().OK {
		t.Fatal("un error 500 tendría que figurar como falla")
	}
	big := bytes.Repeat([]byte("a"), catalog.MaxListBytes+10)
	big[0] = '{'
	e.ls.set(big)
	if err := e.refresh(); err == nil {
		t.Fatal("una lista enorme tendría que rechazarse")
	}
}

func TestRemoteUsesETag(t *testing.T) {
	e := newRemoteEnv(t, 0)
	e.ls.etag = `"v1"`
	e.ls.set(e.signed(2, nil))
	if err := e.refresh(); err != nil {
		t.Fatal(err)
	}
	if err := e.refresh(); err != nil {
		t.Fatalf("un 304 no es un error: %v", err)
	}
	if s := e.rl.Status(); !s.OK || s.Seq != 2 {
		t.Fatalf("estado tras 304: %+v", s)
	}
}

func TestRemoteTamperedCacheIsDiscarded(t *testing.T) {
	e := newRemoteEnv(t, 0)
	e.ls.set(e.signed(3, nil))
	_ = e.refresh()
	cachePath := filepath.Join(e.dataDir, "lista-online.json")
	b, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal("no se guardó la lista")
	}
	b = []byte(strings.Replace(string(b), "usuario/repo", "atacante/repo", 1))
	if err := os.WriteFile(cachePath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	e.restart()
	e.rl.LoadCache()
	if e.mgr.Catalog().App("nueva") != nil {
		t.Fatal("una lista guardada adulterada no puede aplicarse")
	}
	if _, err := os.Stat(cachePath); err == nil {
		t.Fatal("la lista guardada adulterada tendría que borrarse")
	}
}

func TestRemoteRedirectOnlyToAllowedHosts(t *testing.T) {
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"x":1}`) }))
	defer evil.Close()
	e := newRemoteEnv(t, 0)
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/lista.json", http.StatusFound)
	}))
	defer redir.Close()
	e.cfg.ListURL = redir.URL + "/lista.json"
	if err := e.refresh(); err == nil || !strings.Contains(err.Error(), "no permitido") {
		t.Fatalf("la redirección a otro sitio tendría que rechazarse: %v", err)
	}
}

func TestRemoteRunRefreshesPeriodically(t *testing.T) {
	old1, old2 := remoteFirst, remoteInterval
	remoteFirst, remoteInterval = 20*time.Millisecond, 60*time.Millisecond
	e := newRemoteEnv(t, 0)
	e.ls.set(e.signed(2, nil))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.rl.Run(ctx); close(done) }()
	// Los tiempos se restauran recién cuando el ciclo ya terminó (si no, uno los lee mientras el otro los escribe).
	defer func() {
		cancel()
		<-done
		remoteFirst, remoteInterval = old1, old2
	}()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && e.mgr.Catalog().App("nueva") == nil {
		time.Sleep(10 * time.Millisecond)
	}
	if e.mgr.Catalog().App("nueva") == nil {
		t.Fatal("la primera consulta no se hizo sola")
	}
	e.ls.set(e.signed(3, func(c *Catalog) { c.Apps[len(c.Apps)-1] = newGHApp("nueva", "2.0.0") }))
	for time.Now().Before(deadline) && e.mgr.Catalog().App("nueva").Version != "2.0.0" {
		time.Sleep(10 * time.Millisecond)
	}
	if e.mgr.Catalog().App("nueva").Version != "2.0.0" {
		t.Fatal("las consultas periódicas no se hicieron")
	}
}

func TestNoRemoteConfigMeansNoRemote(t *testing.T) {
	var rl *remoteList
	if s := rl.Status(); s.Enabled || s.Source != "incluida" {
		t.Fatalf("sin configuración el estado tiene que ser «incluida» y desactivado: %+v", s)
	}
	rl.Kick() // no tiene que romper
}
