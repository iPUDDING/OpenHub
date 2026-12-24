// Package hubcfg guarda y lee la configuración de la lista online al final del propio OpenHub.exe
// (los bytes que se agregan después del programa no afectan cómo Windows lo ejecuta).
// El Publicador es quien la escribe, a partir de la plantilla de OpenHub.
package hubcfg

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"openhub/internal/catalog"
)

// Config le dice a OpenHub de dónde bajar la lista online y en qué llaves confiar.
type Config struct {
	V       int                 `json:"v"`
	Keys    []catalog.PublicKey `json:"keys"`
	ListURL string              `json:"listUrl"`
	MinSeq  int64               `json:"minSeq"` // no se acepta ninguna lista con un número menor
	Created string              `json:"created"`
}

var magic = []byte("OHCFG\x00v1") // 8 bytes

const trailerFixed = 4 + sha256.Size + 8 // largo + huella + marca
const maxConfig = 64 << 10

// Validate comprueba que la configuración sirve.
func (c *Config) Validate() error {
	if c.V != 1 {
		return errors.New("configuración de versión desconocida")
	}
	if len(c.Keys) == 0 || len(c.Keys) > 4 {
		return errors.New("tiene que haber entre 1 y 4 llaves públicas")
	}
	for _, k := range c.Keys {
		if _, err := k.Decode(); err != nil {
			return err
		}
	}
	if err := catalog.CheckListURL(c.ListURL); err != nil {
		return err
	}
	if c.MinSeq < 0 {
		return errors.New("número mínimo inválido")
	}
	return nil
}

// Append devuelve el programa con la configuración agregada al final. Si ya traía una, la reemplaza.
func Append(exe []byte, c Config) ([]byte, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	base, _ := Strip(exe)
	body, err := json.Marshal(&c)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.Grow(len(base) + len(body) + trailerFixed)
	out.Write(base)
	out.Write(body)
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(body)))
	out.Write(n[:])
	sum := sha256.Sum256(body)
	out.Write(sum[:])
	out.Write(magic)
	return out.Bytes(), nil
}

// Strip separa el programa de la configuración que tenga al final (si no tiene, devuelve lo mismo y nil).
func Strip(exe []byte) ([]byte, *Config) {
	body, start, ok := parseTrailer(exe)
	if !ok {
		return exe, nil
	}
	var c Config
	if err := json.Unmarshal(body, &c); err != nil {
		return exe[:start], nil
	}
	return exe[:start], &c
}

func parseTrailer(b []byte) (body []byte, start int, ok bool) {
	if len(b) < trailerFixed || !bytes.Equal(b[len(b)-8:], magic) {
		return nil, 0, false
	}
	n := int(binary.BigEndian.Uint32(b[len(b)-trailerFixed : len(b)-trailerFixed+4]))
	if n <= 0 || n > maxConfig || n+trailerFixed > len(b) {
		return nil, 0, false
	}
	start = len(b) - trailerFixed - n
	body = b[start : start+n]
	want := b[len(b)-trailerFixed+4 : len(b)-8]
	sum := sha256.Sum256(body)
	if !bytes.Equal(sum[:], want) {
		return nil, 0, false
	}
	return body, start, true
}

// Read lee la configuración del final de un archivo. Si no tiene, devuelve (nil, nil).
func Read(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := fi.Size()
	if size < trailerFixed {
		return nil, nil
	}
	tail := make([]byte, trailerFixed)
	if _, err := f.ReadAt(tail, size-trailerFixed); err != nil {
		return nil, err
	}
	if !bytes.Equal(tail[len(tail)-8:], magic) {
		return nil, nil
	}
	n := int64(binary.BigEndian.Uint32(tail[:4]))
	if n <= 0 || n > maxConfig || n+trailerFixed > size {
		return nil, errors.New("la configuración del final del programa está dañada")
	}
	body := make([]byte, n)
	if _, err := f.ReadAt(body, size-trailerFixed-n); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	sum := sha256.Sum256(body)
	if !bytes.Equal(sum[:], tail[4:4+sha256.Size]) {
		return nil, errors.New("la configuración del final del programa está dañada")
	}
	var c Config
	if err := json.Unmarshal(body, &c); err != nil {
		return nil, fmt.Errorf("configuración ilegible: %w", err)
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("configuración inválida: %w", err)
	}
	return &c, nil
}
