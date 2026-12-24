package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openhub/internal/catalog"
	"openhub/internal/hubcfg"
)

const relBase = "https://github.com/usuario/repo/releases/download/"

func testApp(f *ghFixture) *App {
	return &App{dataDir: f.t.TempDir(), mgr: f.mgr, platform: "windows", token: "t", quit: make(chan string, 1)}
}

func TestShotServedOnlyIfItMatches(t *testing.T) {
	f := newGHFixture(t)
	a := testApp(f)
	img := append([]byte("\xff\xd8\xff\xe0"), randBytes(1, 2000, true)...)
	f.gh.put("/usuario/repo/releases/download/s/c.jpg", img)
	f.cat.Apps[0].Shots = []catalog.Shot{{URL: relBase + "s/c.jpg", Size: int64(len(img)), SHA256: sha(img), Width: 10, Height: 10}}
	get := func(id string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/shot/"+id, nil)
		r.SetPathValue("sha", id)
		w := httptest.NewRecorder()
		a.handleShot(w, r)
		return w
	}
	if w := get(sha(img)); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), img) || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("%d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if w := get(strings.Repeat("0", 64)); w.Code != 404 {
		t.Fatalf("una huella que no está en la lista: %d", w.Code)
	}
	// queda guardada: se sirve sin volver a bajarla
	f.gh.put("/usuario/repo/releases/download/s/c.jpg", []byte("otra cosa"))
	if w := get(sha(img)); w.Code != 200 {
		t.Fatal("tenía que estar guardada")
	}
	// si la guardada se daña y la publicada cambió, no se muestra
	if err := os.WriteFile(filepath.Join(a.shotDir(), sha(img)), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := get(sha(img)); w.Code != 502 {
		t.Fatalf("%d", w.Code)
	}
	a.pruneShots()
	f.cat.Apps[0].Shots = nil
	a.pruneShots()
	if e, _ := os.ReadDir(a.shotDir()); len(e) != 0 {
		t.Fatal("no limpió")
	}
}

func TestWithdrawnVersionIsOfferedBack(t *testing.T) {
	f := newGHFixture(t)
	f.run() // baja la 1.0.0
	app := &f.cat.Apps[0]
	old := app.Downloads[0]
	// el autor vuelve a la 0.9.0
	prev := randBytes(12, 300_000, true)
	f.gh.put("/usuario/repo/releases/download/mi-app-v0.9.0/MiApp-0.9.0.exe", prev)
	app.Version = "0.9.0"
	app.Downloads[0].Size, app.Downloads[0].SHA256, app.Downloads[0].URL = int64(len(prev)), sha(prev), relBase+"mi-app-v0.9.0/MiApp-0.9.0.exe"
	if p := f.mgr.Status(app, &app.Downloads[0]); p.Update {
		t.Fatal("sin marcarla como retirada, lo que tiene es más nuevo y no se toca")
	}
	app.Withdrawn = []string{"1.0.0"}
	p := f.mgr.Status(app, &app.Downloads[0])
	if !p.Update || p.OldVersion != "1.0.0" || old.Filename != app.Downloads[0].Filename {
		t.Fatalf("%+v", p)
	}
}

func TestSwapProgram(t *testing.T) {
	dir := t.TempDir()
	exe, staged := filepath.Join(dir, "OpenHub.exe"), filepath.Join(dir, "nuevo.exe")
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	_ = os.WriteFile(exe, []byte("viejo"), 0o755)
	_ = os.WriteFile(staged, []byte("nuevo"), 0o755)
	// si no arranca, todo vuelve a como estaba
	if err := swapProgram(exe, staged, func(string) error { return errors.New("no arranca") }); err == nil {
		t.Fatal("tenía que fallar")
	}
	if read(exe) != "viejo" {
		t.Fatalf("quedó %q", read(exe))
	}
	if _, err := os.Stat(exe + ".new"); err == nil {
		t.Fatal("quedó basura")
	}
	launched := ""
	if err := swapProgram(exe, staged, func(p string) error { launched = p; return nil }); err != nil {
		t.Fatal(err)
	}
	if read(exe) != "nuevo" || read(exe+".old") != "viejo" || launched != exe {
		t.Fatalf("%q %q %q", read(exe), read(exe+".old"), launched)
	}
}

func hubExe(t *testing.T, version string, keys []catalog.PublicKey) []byte {
	t.Helper()
	body := append([]byte("MZ"), randBytes(5, 50_000, true)...)
	body = append(body, []byte("<<OpenHubVersion="+version+">>")...)
	if keys == nil {
		return body
	}
	out, err := hubcfg.Append(body, hubcfg.Config{V: 1, Keys: keys, ListURL: "https://raw.githubusercontent.com/a/b/HEAD/lista.json"})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSelfUpdate(t *testing.T) {
	key := func() catalog.PublicKey {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		return catalog.NewPublicKey(pub)
	}
	mine, other := key(), key()
	const next = "2099.1.1"

	cases := []struct {
		name    string
		exe     []byte
		sha     string // vacío: la del archivo
		wantErr string
	}{
		{"bien", hubExe(t, next, []catalog.PublicKey{mine}), "", ""},
		{"huella distinta", hubExe(t, next, []catalog.PublicKey{mine}), strings.Repeat("a", 64), "huella"},
		{"otra llave", hubExe(t, next, []catalog.PublicKey{other}), "", "otra llave"},
		{"sin configuración", hubExe(t, next, nil), "", "configuración"},
		{"otra versión", hubExe(t, "2000.1.1", []catalog.PublicKey{mine}), "", "no es la versión"},
		{"no es un programa", []byte("<html>no</html>"), "", "no es un programa"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newGHFixture(t)
			a := testApp(f)
			a.remote = &remoteList{cfg: &hubcfg.Config{Keys: []catalog.PublicKey{mine}}}
			f.gh.put("/usuario/repo/releases/download/h/OpenHub.exe", c.exe)
			sum := c.sha
			if sum == "" {
				sum = sha(c.exe)
			}
			f.cat.Hub = &catalog.HubRelease{Version: next, URL: relBase + "h/OpenHub.exe", Size: int64(len(c.exe)), SHA256: sum}
			exe := filepath.Join(t.TempDir(), "OpenHub.exe")
			_ = os.WriteFile(exe, []byte("el de siempre"), 0o755)
			oldPath, oldLaunch := selfExePath, launchUpdated
			t.Cleanup(func() { selfExePath, launchUpdated = oldPath, oldLaunch })
			launched := false
			selfExePath = func() (string, error) { return exe, nil }
			launchUpdated = func(string) error { launched = true; return nil }

			j := &job{key: "openhub", cancel: func() {}, started: time.Now()}
			err := a.applyUpdate(context.Background(), j, *f.cat.Hub)
			got, _ := os.ReadFile(exe)
			if c.wantErr == "" {
				if err != nil || !launched || !bytes.Equal(got, c.exe) {
					t.Fatalf("%v %v", err, launched)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("esperaba «%s»: %v", c.wantErr, err)
			}
			if launched || string(got) != "el de siempre" {
				t.Fatal("cambió el programa")
			}
		})
	}
}

func TestOfferedHubOnlyWhenNewer(t *testing.T) {
	f := newGHFixture(t)
	a := testApp(f)
	set := func(v string) { f.cat.Hub = &catalog.HubRelease{Version: v} }
	set("2099.1.1")
	if a.offeredHub() != nil {
		t.Fatal("sin lista online no se ofrece")
	}
	a.remote = &remoteList{}
	if a.offeredHub() == nil {
		t.Fatal("tenía que ofrecerla")
	}
	for _, v := range []string{appVersion, "2020.1.1"} {
		set(v)
		if a.offeredHub() != nil {
			t.Fatalf("%s no es más nueva", v)
		}
	}
	set("2099.1.1")
	a.platform = "linux"
	if a.offeredHub() != nil {
		t.Fatal("sólo Windows")
	}
}
