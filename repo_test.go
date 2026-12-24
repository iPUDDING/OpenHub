package main

import (
	"context"
	"strings"
	"testing"
)

const repoListForTests = "https://raw.githubusercontent.com/maxi/openhub/HEAD/internal/seed/catalog.json"

func TestRepoListLimits(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	mk := func(extra, url, hash string) []byte {
		return []byte(`{"categories":["X"],` + extra + `"apps":[{"id":"a","name":"A","version":"1.0","category":"X","icon":"app-generic.svg","downloads":[{"id":"win","label":"Windows","os":"windows","kind":"program","filename":"A.exe","size":10,"url":"` + url + `","sha256":"` + hash + `"}]}]}`)
	}
	own := "https://github.com/Maxi/openhub/releases/download/v1/A.exe"
	if _, err := checkRepoList(mk("", own, sum), repoListForTests); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		"sin huella":   mk("", own, ""),
		"otro usuario": mk("", "https://github.com/otro/x/releases/download/v1/A.exe", sum),
		"otro sitio":   mk("", "https://ejemplo.com/A.exe", sum),
		"no es json":   []byte("<html>"),
	} {
		if _, err := checkRepoList(raw, repoListForTests); err == nil {
			t.Errorf("%s: tenía que rechazarse", name)
		}
	}
	hub := `"hub":{"version":"9999.1.1","url":"` + own + `","size":10,"sha256":"` + sum + `"},`
	c, err := checkRepoList(mk(hub, own, sum), repoListForTests)
	if err != nil || c.Hub != nil {
		t.Fatalf("una lista sin firma no puede ofrecer otro OpenHub: %v", err)
	}
}

func TestRepoListAppliesAndKeepsGoodOne(t *testing.T) {
	ls := newListServer(t)
	emb := embeddedForTests(t)
	dir := t.TempDir()
	mgr := newManager(emb, newConfigStore(dir+"/c.json", dir+"/dl"), newStateStore(dir+"/s.json"), "")
	mk := func() *remoteList {
		r := newRepoList(ls.srv.URL+"/catalog.json", mgr, emb, catalogJSON, dir, "")
		r.checkURL = func(string) error { return nil }
		return r
	}
	r := mk()
	newer := strings.Replace(string(catalogJSON), `"version": "1.6.0"`, `"version": "1.7.0"`, 1)
	ls.set([]byte(newer))
	if err := r.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	version := func() string {
		for _, a := range mgr.Catalog().Apps {
			if a.ID == "openuninstaller" {
				return a.Version
			}
		}
		return ""
	}
	if version() != "1.7.0" || r.Status().Signed {
		t.Fatalf("no se aplicó: %q %+v", version(), r.Status())
	}
	ls.set([]byte(`{"apps":`))
	if err := r.Refresh(context.Background()); err == nil || version() != "1.7.0" {
		t.Fatal("una lista rota no tiene que cambiar nada")
	}
	mgr.SetCatalog(emb)
	mk().LoadCache()
	if version() != "1.7.0" {
		t.Fatal("sin internet tiene que usar la guardada")
	}
}
