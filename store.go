package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// writeFileAtomic escribe en un temporal y lo renombra, para no dejar JSON a medias.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := renameRetry(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// renameRetry reintenta unos segundos: en Windows el antivirus suele tener el archivo
// abierto un instante justo después de crearlo y el renombrado falla con "acceso denegado".
func renameRetry(from, to string) error {
	var err error
	for i := 0; i < 20; i++ {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		if errors.Is(err, os.ErrNotExist) {
			return err
		}
		time.Sleep(300 * time.Millisecond)
	}
	return err
}

// removeRetry, igual que renameRetry, para borrar temporales.
func removeRetry(path string) error {
	var err error
	for i := 0; i < 10; i++ {
		err = os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return err
}

// ---------------------------------------------------------------- configuración

type Config struct {
	DownloadDir string `json:"downloadDir"`
}

type ConfigStore struct {
	mu   sync.Mutex
	path string
	cfg  Config
	def  string
}

func newConfigStore(path, defaultDir string) *ConfigStore {
	cs := &ConfigStore{path: path, def: defaultDir}
	cs.cfg.DownloadDir = defaultDir
	if b, err := os.ReadFile(path); err == nil {
		var c Config
		if json.Unmarshal(b, &c) == nil && validDownloadDir(c.DownloadDir) == nil {
			cs.cfg = c
		}
	}
	return cs
}

func (c *ConfigStore) DownloadDir() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.DownloadDir
}

func (c *ConfigStore) Default() string { return c.def }

func (c *ConfigStore) SetDownloadDir(dir string) error {
	dir = strings.TrimSpace(dir)
	dir = strings.Trim(dir, `"`)
	if err := validDownloadDir(dir); err != nil {
		return err
	}
	dir = filepath.Clean(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("no pude crear la carpeta: %v", err)
	}
	// prueba de escritura real
	probe := filepath.Join(dir, ".openhub-prueba")
	if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
		return fmt.Errorf("no puedo escribir en esa carpeta: %v", err)
	}
	_ = os.Remove(probe)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.DownloadDir = dir
	b, _ := json.MarshalIndent(c.cfg, "", " ")
	return writeFileAtomic(c.path, b)
}

func validDownloadDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("escribí la ruta de una carpeta")
	}
	if strings.ContainsAny(dir, "\"<>|*?\x00") {
		return errors.New("la ruta tiene caracteres que Windows no permite")
	}
	if !filepath.IsAbs(dir) {
		return errors.New("la ruta tiene que ser completa, por ejemplo D:\\Descargas\\OpenHub")
	}
	if len(dir) > 180 {
		return errors.New("la ruta es demasiado larga")
	}
	return nil
}

// ---------------------------------------------------------------- estado

// Replaced cuenta qué pasó con la copia anterior cuando una descarga fue una actualización.
type Replaced struct {
	Version string `json:"version,omitempty"` // versión que había antes, si se sabía
	Path    string `json:"path,omitempty"`    // dónde estaba (o está) la copia anterior; vacío si se reemplazó en el mismo lugar
	Deleted bool   `json:"deleted,omitempty"` // true si OpenHub borró el instalador anterior
}

// FileRecord guarda qué se verificó al terminar una descarga.
type FileRecord struct {
	SHA256   string    `json:"sha256"`
	Size     int64     `json:"size"`
	ModNano  int64     `json:"mod"`
	Verified string    `json:"verified"` // published | none
	Version  string    `json:"version"`
	At       string    `json:"at"`
	Path     string    `json:"path,omitempty"` // dónde quedó el archivo (las copias que bajó la versión 2026.12.13 no lo tienen)
	Replaced *Replaced `json:"replaced,omitempty"`
}

type StateStore struct {
	mu       sync.Mutex
	path     string
	Files    map[string]FileRecord `json:"files"`
	Partials map[string]string     `json:"partials"` // temporal (.part) -> de qué archivo de Drive es
	Seen     map[string]time.Time  `json:"seen"`     // app -> cuándo apareció (cero: ya estaba la primera vez)
}

func newStateStore(path string) *StateStore {
	s := &StateStore{path: path, Files: map[string]FileRecord{}, Partials: map[string]string{}}
	if b, err := os.ReadFile(path); err == nil {
		var tmp StateStore
		if json.Unmarshal(b, &tmp) == nil {
			if tmp.Files != nil {
				s.Files = tmp.Files
			}
			if tmp.Partials != nil {
				s.Partials = tmp.Partials
			}
			s.Seen = tmp.Seen
		}
	}
	return s
}

// Partial dice de qué archivo de Drive es un temporal a medio bajar (vacío si no se sabe).
func (s *StateStore) Partial(path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Partials[path]
}

func (s *StateStore) SetPartial(path, tag string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Partials[path] == tag {
		return nil
	}
	s.Partials[path] = tag
	return s.saveLocked()
}

// PrunePartials olvida los temporales que ya no existen en el disco.
func (s *StateStore) PrunePartials() {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for p := range s.Partials {
		if _, err := os.Stat(p); err != nil {
			delete(s.Partials, p)
			changed = true
		}
	}
	if changed {
		_ = s.saveLocked()
	}
}

func (s *StateStore) Get(key string) (FileRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.Files[key]
	return r, ok
}

func (s *StateStore) Put(key string, r FileRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Files[key] = r
	return s.saveLocked()
}

// Delete olvida una descarga borrada.
func (s *StateStore) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.Files, key)
	for p := range s.Partials {
		if _, err := os.Stat(p); err != nil {
			delete(s.Partials, p)
		}
	}
	return s.saveLocked()
}

// newFor es cuánto tiempo se muestra una app como «Nueva».
const newFor = 7 * 24 * time.Hour

// MarkSeen anota las apps que hay en el catálogo y devuelve cuáles son nuevas para esta PC.
// La primera vez que se llama, todas cuentan como conocidas: «Nueva» es lo que aparece después.
func (s *StateStore) MarkSeen(ids []string, now time.Time) map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	first := s.Seen == nil
	if first {
		s.Seen = map[string]time.Time{}
		changed = true
	}
	fresh := map[string]bool{}
	for _, id := range ids {
		at, ok := s.Seen[id]
		if !ok {
			if !first {
				at = now
			}
			s.Seen[id] = at
			changed = true
		}
		if !at.IsZero() && now.Sub(at) < newFor {
			fresh[id] = true
		}
	}
	if changed {
		if err := s.saveLocked(); err != nil {
			logf("no pude guardar el estado: %v", err)
		}
	}
	return fresh
}

func (s *StateStore) saveLocked() error {
	b, err := json.MarshalIndent(struct {
		Files    map[string]FileRecord `json:"files"`
		Partials map[string]string     `json:"partials"`
		Seen     map[string]time.Time  `json:"seen"`
	}{s.Files, s.Partials, s.Seen}, "", " ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.path, b)
}
