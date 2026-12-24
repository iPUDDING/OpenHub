package hubcfg

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"openhub/internal/catalog"
)

func sample(t *testing.T) Config {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	return Config{V: 1, Keys: []catalog.PublicKey{catalog.NewPublicKey(pub)},
		ListURL: "https://raw.githubusercontent.com/usuario/repo/main/lista.json", MinSeq: 3, Created: "2026-12-19T12:00:00Z"}
}

func TestAppendReadStrip(t *testing.T) {
	exe := append([]byte("MZ"), bytes.Repeat([]byte{0x90}, 5000)...)
	cfg := sample(t)
	out, err := Append(exe, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out, exe) || len(out) <= len(exe) {
		t.Fatal("el programa original tiene que quedar intacto al principio")
	}
	path := filepath.Join(t.TempDir(), "OpenHub.exe")
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Read(path)
	if err != nil || got == nil || got.ListURL != cfg.ListURL || got.MinSeq != 3 || got.Keys[0] != cfg.Keys[0] {
		t.Fatalf("no leí lo que escribí: %v %+v", err, got)
	}
	// Reconfigurar reemplaza la anterior y no la acumula.
	cfg2 := sample(t)
	cfg2.MinSeq = 9
	again, err := Append(out, cfg2)
	if err != nil {
		t.Fatal(err)
	}
	base, old := Strip(again)
	if !bytes.Equal(base, exe) || old == nil || old.MinSeq != 9 {
		t.Fatal("al reconfigurar tiene que quedar el programa original más una sola configuración")
	}
	// Sin configuración.
	plain := filepath.Join(t.TempDir(), "plain.exe")
	_ = os.WriteFile(plain, exe, 0o644)
	if c, err := Read(plain); c != nil || err != nil {
		t.Fatalf("un programa sin configuración tendría que dar (nil, nil): %v %v", c, err)
	}
	if b, c := Strip(exe); c != nil || !bytes.Equal(b, exe) {
		t.Fatal("Strip de un programa sin configuración tendría que devolverlo igual")
	}
}

func TestReadRejectsDamage(t *testing.T) {
	exe := bytes.Repeat([]byte{1}, 3000)
	out, _ := Append(exe, sample(t))
	// Un byte cambiado en la configuración: la huella no coincide.
	dmg := append([]byte(nil), out...)
	dmg[len(exe)+10] ^= 0xff
	path := filepath.Join(t.TempDir(), "x.exe")
	_ = os.WriteFile(path, dmg, 0o644)
	if c, err := Read(path); err == nil && c != nil {
		t.Fatal("una configuración dañada no se puede aceptar")
	}
	// Archivo cortado a la mitad del final.
	_ = os.WriteFile(path, out[:len(out)-5], 0o644)
	if c, _ := Read(path); c != nil {
		t.Fatal("un archivo cortado no tiene configuración")
	}
	// Una configuración con una dirección que no corresponde no sirve.
	bad := sample(t)
	bad.ListURL = "http://evil.example/lista.json"
	if _, err := Append(exe, bad); err == nil {
		t.Fatal("tendría que rechazar una dirección que no es de GitHub ni de Drive")
	}
	bad = sample(t)
	bad.Keys = nil
	if _, err := Append(exe, bad); err == nil {
		t.Fatal("tendría que exigir al menos una llave")
	}
}
