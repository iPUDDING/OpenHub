package main

import (
	"io/fs"
	"testing"

	"openhub/internal/catalog"
)

// Cada ícono que usa la lista de fábrica tiene que estar dentro del programa; si no, se ve una imagen rota.
func TestSeedIconsExistInOpenHub(t *testing.T) {
	c, err := catalog.Parse(catalogJSON)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{"app-generic.svg": true}
	for _, a := range c.Apps {
		if a.Icon == "" {
			t.Errorf("%s no tiene ícono", a.ID)
			continue
		}
		names[a.Icon] = true
	}
	for n := range names {
		if b, err := fs.ReadFile(uiFS, "ui/assets/"+n); err != nil || len(b) == 0 {
			t.Errorf("falta ui/assets/%s en OpenHub: %v", n, err)
		}
	}
}
