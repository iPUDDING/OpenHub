package catalog

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
)

func realCatalog(t *testing.T) *Catalog {
	t.Helper()
	raw, err := os.ReadFile("../seed/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(raw)
	if err != nil {
		t.Fatalf("el catálogo que viene con el programa no pasa la validación: %v", err)
	}
	return c
}

func pngData(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 200, A: 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return iconDataPrefix + base64.StdEncoding.EncodeToString(b.Bytes())
}

func newApp() AppEntry {
	return AppEntry{
		ID: "mi-app", Name: "Mi App", Version: "1.0.0", Category: "Herramientas", Icon: "app-nook.svg",
		Tagline: "Hace cosas.", Description: "Una app.", Details: []string{"Una cosa"},
		Downloads: []Download{{
			ID: "win", Label: "Windows", OS: "windows", Kind: "program", Primary: true, Filename: "MiApp.exe", Size: 1000,
			SHA256: strings.Repeat("a", 64),
			URL:    "https://github.com/usuario/repo/releases/download/mi-app-v1.0.0/MiApp-1.0.0.exe",
		}},
	}
}

func TestEmbeddedCatalogIsValid(t *testing.T) {
	c := realCatalog(t)
	if len(c.Apps) != 4 {
		t.Fatalf("esperaba 4 apps, hay %d", len(c.Apps))
	}
	// Lo que ya viene con el programa también tiene que pasar las reglas de una lista online.
	if err := c.ValidateRemote(c); err != nil {
		t.Fatalf("el catálogo incluido no pasa como lista online: %v", err)
	}
}

func TestValidateAcceptsURLAndOwnIcon(t *testing.T) {
	c := realCatalog(t)
	a := newApp()
	a.Icon = ""
	a.IconData = pngData(t, 64, 64)
	a.Changes = []string{"Primera versión"}
	a.Admin = true
	c.Apps = append(c.Apps, a)
	if err := c.ValidateRemote(realCatalog(t)); err != nil {
		t.Fatalf("una app nueva válida fue rechazada: %v", err)
	}
}

func TestValidateRejectsBadData(t *testing.T) {
	cases := map[string]func(a *AppEntry){
		"enlace http":          func(a *AppEntry) { a.Downloads[0].URL = strings.Replace(a.Downloads[0].URL, "https", "http", 1) },
		"enlace de otro sitio": func(a *AppEntry) { a.Downloads[0].URL = "https://evil.example/usuario/repo/releases/download/t/a.exe" },
		"enlace a un sitio que termina en github.com": func(a *AppEntry) {
			a.Downloads[0].URL = "https://evilgithub.com/u/r/releases/download/t/a.exe"
		},
		"enlace con github.com como subdominio ajeno": func(a *AppEntry) {
			a.Downloads[0].URL = "https://github.com.evil.example/u/r/releases/download/t/a.exe"
		},
		"enlace a un subdominio de github.com": func(a *AppEntry) {
			a.Downloads[0].URL = "https://gist.github.com/u/r/releases/download/t/a.exe"
		},
		"enlace con puerto":            func(a *AppEntry) { a.Downloads[0].URL = "https://github.com:8443/u/r/releases/download/t/a.exe" },
		"enlace con usuario":           func(a *AppEntry) { a.Downloads[0].URL = "https://x@github.com/u/r/releases/download/t/a.exe" },
		"enlace con consulta":          func(a *AppEntry) { a.Downloads[0].URL += "?x=1" },
		"enlace que no es de release":  func(a *AppEntry) { a.Downloads[0].URL = "https://github.com/u/r/raw/main/a.exe" },
		"enlace con ..":                func(a *AppEntry) { a.Downloads[0].URL = "https://github.com/u/r/releases/download/../a.exe" },
		"enlace y Drive":               func(a *AppEntry) { a.Downloads[0].Drive = "1234567890abcdef" },
		"ícono PNG roto":               func(a *AppEntry) { a.Icon = ""; a.IconData = iconDataPrefix + "AAAA" },
		"ícono no cuadrado":            func(a *AppEntry) { a.Icon = ""; a.IconData = pngData(t, 64, 32) },
		"ícono enorme":                 func(a *AppEntry) { a.Icon = ""; a.IconData = pngData(t, 600, 600) },
		"ícono de otro tipo":           func(a *AppEntry) { a.Icon = ""; a.IconData = "data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=" },
		"sin ningún ícono":             func(a *AppEntry) { a.Icon = "" },
		"versión con espacios":         func(a *AppEntry) { a.Version = "1.0 beta" },
		"frase larguísima":             func(a *AppEntry) { a.Tagline = strings.Repeat("x", MaxTagline+1) },
		"descripción con control":      func(a *AppEntry) { a.Description = "hola\x07" },
		"demasiadas características":   func(a *AppEntry) { a.Details = make([]string, MaxDetails+1) },
		"novedad vacía":                func(a *AppEntry) { a.Changes = []string{"  "} },
		"nombre de descarga con ..":    func(a *AppEntry) { a.Downloads[0].Filename = "a..exe" },
		"huella mal formada":           func(a *AppEntry) { a.Downloads[0].SHA256 = "XYZ" },
		"nombre de carpeta con acento": func(a *AppEntry) { a.Name = "Máquina" },
	}
	for name, mut := range cases {
		c := realCatalog(t)
		a := newApp()
		mut(&a)
		c.Apps = append(c.Apps, a)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: tendría que rechazarse y pasó", name)
		}
	}
}

func TestValidateRemoteRequiresHashExceptLegacy(t *testing.T) {
	emb := realCatalog(t)

	c := realCatalog(t)
	a := newApp()
	a.Downloads[0].SHA256 = ""
	c.Apps = append(c.Apps, a)
	if err := c.ValidateRemote(emb); err == nil || !strings.Contains(err.Error(), "huella") {
		t.Fatalf("un archivo nuevo sin huella tendría que rechazarse: %v", err)
	}

	// Un archivo de Drive que ya venía en el programa puede seguir sin huella...
	c = realCatalog(t)
	if err := c.ValidateRemote(emb); err != nil {
		t.Fatalf("lo que ya venía sin huella tiene que seguir valiendo: %v", err)
	}
	// ...pero si cambió de archivo, ya no.
	c = realCatalog(t)
	for i := range c.Apps {
		for j := range c.Apps[i].Downloads {
			d := &c.Apps[i].Downloads[j]
			if d.SHA256 == "" && d.Drive != "" {
				d.Drive = "ZZZZZZZZZZZZZZZZ"
			}
		}
	}
	if err := c.ValidateRemote(emb); err == nil {
		t.Fatal("un archivo de Drive distinto y sin huella tendría que rechazarse")
	}
}

func TestNames(t *testing.T) {
	for in, want := range map[string]string{
		"Bóveda Inversiones": "Boveda Inversiones",
		"  Ñandú  Pro!! ":    "Nandu Pro",
		"a/b\\c":             "abc",
		"???":                "app",
		"Mi..App.":           "Mi.App",
	} {
		if got := ASCIIName(in); got != want {
			t.Errorf("ASCIIName(%q) = %q, quería %q", in, got, want)
		}
		if !ValidFilename(ASCIIName(in)) {
			t.Errorf("ASCIIName(%q) = %q no sirve como carpeta", in, ASCIIName(in))
		}
	}
	for in, want := range map[string]string{
		"Bóveda Inversiones": "boveda-inversiones",
		"Open Uninstaller":   "open-uninstaller",
		"***":                "app",
	} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, quería %q", in, got, want)
		}
		if !ValidID(Slug(in)) {
			t.Errorf("Slug(%q) no es un id válido", in)
		}
	}
}

func TestSignAndOpen(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	keys := []PublicKey{NewPublicKey(pub)}
	cat := realCatalog(t)
	raw, err := Sign(priv, &Payload{Seq: 7, Issued: "2026-12-19T12:00:00Z", Catalog: *cat})
	if err != nil {
		t.Fatal(err)
	}
	p, id, err := Open(raw, keys)
	if err != nil || p.Seq != 7 || id != KeyID(pub) || len(p.Catalog.Apps) != len(cat.Apps) {
		t.Fatalf("no pude abrir lo que firmé: %v %+v", err, p)
	}

	// Cualquier cambio en el contenido invalida la firma.
	var env Envelope
	_ = json.Unmarshal(raw, &env)
	env.Payload = strings.Replace(env.Payload, `"seq":7`, `"seq":8`, 1)
	bad, _ := json.Marshal(env)
	if _, _, err := Open(bad, keys); err != ErrBadSignature {
		t.Fatalf("un contenido cambiado tendría que dar firma inválida, dio: %v", err)
	}
	// Una firma de otra llave no sirve, aunque el id diga otra cosa.
	pub2, priv2, _ := ed25519.GenerateKey(rand.Reader)
	other, _ := Sign(priv2, &Payload{Seq: 9, Issued: "x", Catalog: *cat})
	if _, _, err := Open(other, keys); err != ErrUnknownKey {
		t.Fatalf("una llave desconocida tendría que rechazarse: %v", err)
	}
	var env2 Envelope
	_ = json.Unmarshal(other, &env2)
	env2.KeyID = KeyID(pub) // se hace pasar por la llave buena
	forged, _ := json.Marshal(env2)
	if _, _, err := Open(forged, keys); err != ErrBadSignature {
		t.Fatalf("una firma ajena con el id de la llave buena tendría que dar firma inválida: %v", err)
	}
	_ = pub2
	// Basura y tamaños.
	for _, b := range [][]byte{nil, []byte("{}"), []byte("no es json"), bytes.Repeat([]byte("a"), MaxListBytes+1)} {
		if _, _, err := Open(b, keys); err != ErrFormat {
			t.Errorf("entrada inválida tendría que dar ErrFormat: %v", err)
		}
	}
	// Una llave con el id cambiado no se acepta.
	k := keys[0]
	k.ID = "0000000000000000"
	if _, err := k.Decode(); err == nil {
		t.Fatal("una llave con id que no corresponde tendría que rechazarse")
	}
	// Seq inválido.
	zero, _ := Sign(priv, &Payload{Seq: 0, Catalog: *cat})
	if _, _, err := Open(zero, keys); err != ErrFormat {
		t.Fatalf("seq 0 tendría que rechazarse: %v", err)
	}
}

// Tag distingue de dónde sale cada pieza (y de qué tamaño): sirve para reconocer un temporal a medias.
func TestItemTagTellsSourcesApart(t *testing.T) {
	drive := Download{Filename: "a.exe", Size: 10, Drive: "idDrive"}
	url := Download{Filename: "a.exe", Size: 10, URL: "https://github.com/yo/repo/releases/download/v1/a.exe"}
	url2 := Download{Filename: "a.exe", Size: 10, URL: "https://github.com/yo/repo/releases/download/v2/a.exe"}
	bigger := Download{Filename: "a.exe", Size: 11, Drive: "idDrive"}
	tags := map[string]string{}
	for name, d := range map[string]Download{"drive": drive, "url": url, "url2": url2, "bigger": bigger} {
		it := d.Items()
		if len(it) != 1 {
			t.Fatalf("%s: %d piezas", name, len(it))
		}
		tag := it[0].Tag()
		if tag == "" || tag == "|0" {
			t.Fatalf("%s: tag vacío %q", name, tag)
		}
		if other, dup := tags[tag]; dup {
			t.Errorf("%s y %s tienen el mismo tag %q", name, other, tag)
		}
		tags[tag] = name
	}
	// Una pieza con URL se identifica por la URL aunque traiga también un id de Drive
	both := Item{Name: "a.exe", Size: 10, Drive: "idDrive", URL: url.URL}
	if both.Tag() != url.Items()[0].Tag() {
		t.Errorf("con URL y Drive tendría que valer la URL: %q", both.Tag())
	}
	// Las partes de un archivo dividido son todas distintas
	split := Download{Filename: "grande.zip", Size: 30, Parts: []Part{{Name: "grande.zip.001", Size: 20, Drive: "p1"}, {Name: "grande.zip.002", Size: 10, Drive: "p2"}}}
	items := split.Items()
	if len(items) != 2 || items[0].Tag() == items[1].Tag() {
		t.Errorf("partes: %+v", items)
	}
}
