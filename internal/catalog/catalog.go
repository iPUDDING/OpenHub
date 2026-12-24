// Package catalog tiene los tipos del catálogo de apps de OpenHub, sus reglas de validación y
// el sobre firmado con el que el Publicador entrega la lista online. Lo usan OpenHub (para leer)
// y el Publicador (para armar y firmar).
package catalog

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Part es una parte de un archivo grande que se publicó dividido (parte00, parte01…).
type Part struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Drive string `json:"drive"`
}

// Download es un archivo (o un conjunto de partes) que se puede bajar de una app.
// Se baja de Google Drive (Drive, o Parts si está dividido) o de una release de GitHub (URL).
type Download struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	OS       string `json:"os"`   // windows | linux | any
	Kind     string `json:"kind"` // installer | program | archive | source
	Primary  bool   `json:"primary"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256,omitempty"`
	Drive    string `json:"drive,omitempty"`
	URL      string `json:"url,omitempty"`
	Parts    []Part `json:"parts,omitempty"`
}

// Shot es una captura de pantalla de una app: una imagen publicada en una release de GitHub.
// Va por enlace (no dentro de la lista) y con su huella, que OpenHub comprueba antes de mostrarla.
type Shot struct {
	URL    string `json:"url"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// HubRelease es la versión de OpenHub que el autor ofrece a quienes ya lo tienen instalado.
type HubRelease struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

// AppEntry es una app del catálogo.
type AppEntry struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Folder      string     `json:"folder,omitempty"` // carpeta donde se guardan sus archivos; si falta, se usa el nombre. Sólo letras sin acento, números, espacio, punto y guion.
	Version     string     `json:"version"`
	Category    string     `json:"category"`
	Featured    bool       `json:"featured,omitempty"`
	Icon        string     `json:"icon"`               // ícono que ya viene dentro de OpenHub (nombre.svg)
	IconData    string     `json:"iconData,omitempty"` // ícono propio: PNG cuadrado como data:image/png;base64,…
	Admin       bool       `json:"admin,omitempty"`    // la app pide permisos de administrador al abrirse
	Tagline     string     `json:"tagline"`
	Description string     `json:"description"`
	Details     []string   `json:"details"`
	Changes     []string   `json:"changes,omitempty"` // novedades de esta versión
	Downloads   []Download `json:"downloads"`
	Shots       []Shot     `json:"shots,omitempty"`     // capturas de pantalla
	Withdrawn   []string   `json:"withdrawn,omitempty"` // versiones retiradas: a quien las tenga se le ofrece la actual
}

// DirName es el nombre de la carpeta de la app dentro de la carpeta de descargas.
func (a *AppEntry) DirName() string {
	if a.Folder != "" {
		return a.Folder
	}
	return a.Name
}

// Catalog es la lista completa de apps y categorías.
type Catalog struct {
	Categories []string    `json:"categories"`
	Apps       []AppEntry  `json:"apps"`
	Hub        *HubRelease `json:"hub,omitempty"`
}

// Item es una pieza que se baja (el archivo entero, o una de sus partes).
type Item struct {
	Name  string
	Size  int64
	Drive string
	URL   string
}

// Tag identifica de dónde sale la pieza: sirve para saber si un temporal es de este archivo.
func (it Item) Tag() string {
	src := it.Drive
	if it.URL != "" {
		src = it.URL
	}
	return fmt.Sprintf("%s|%d", src, it.Size)
}

// Items devuelve las piezas que hay que bajar para armar este archivo.
func (d *Download) Items() []Item {
	if len(d.Parts) == 0 {
		return []Item{{Name: d.Filename, Size: d.Size, Drive: d.Drive, URL: d.URL}}
	}
	out := make([]Item, len(d.Parts))
	for i, p := range d.Parts {
		out[i] = Item{Name: p.Name, Size: p.Size, Drive: p.Drive}
	}
	return out
}

// Find busca una descarga por id de app y de descarga.
func (c *Catalog) Find(appID, dlID string) (*AppEntry, *Download) {
	for i := range c.Apps {
		a := &c.Apps[i]
		if a.ID != appID {
			continue
		}
		for j := range a.Downloads {
			if a.Downloads[j].ID == dlID {
				return a, &a.Downloads[j]
			}
		}
	}
	return nil, nil
}

// App busca una app por id.
func (c *Catalog) App(appID string) *AppEntry {
	for i := range c.Apps {
		if c.Apps[i].ID == appID {
			return &c.Apps[i]
		}
	}
	return nil
}

// Límites de tamaño: protegen la pantalla y la memoria de datos desmedidos.
const (
	MaxApps        = 60
	MaxDownloads   = 8
	MaxTagline     = 120
	MaxDescription = 600
	MaxDetails     = 12
	MaxDetailLen   = 200
	MaxChanges     = 10
	MaxLabel       = 60
	MaxShots       = 5
	MaxShotBytes   = 600 * 1024
	MaxShotSide    = 2000
	MaxWithdrawn   = 10
	MaxHubBytes    = 100 << 20
	MaxIconBytes   = 48 * 1024 // PNG ya decodificado
	minIconSide    = 16
	maxIconSide    = 512
	iconDataPrefix = "data:image/png;base64,"
)

var (
	reID       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
	reFilename = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._ -]{0,120}$`)
	reDrive    = regexp.MustCompile(`^[A-Za-z0-9_-]{10,100}$`)
	reSHA      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reIcon     = regexp.MustCompile(`^[a-z0-9-]+\.svg$`)
	reVersion  = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]{0,30}$`)
	reGHPath   = regexp.MustCompile(`^/[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9._-]{1,100}/releases/download/[A-Za-z0-9._-]{1,100}/[A-Za-z0-9._-]{1,120}$`)
)

// ValidFilename dice si sirve como nombre de archivo o de carpeta dentro de la carpeta de descargas.
func ValidFilename(s string) bool {
	return reFilename.MatchString(s) && !strings.Contains(s, "..") && !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, " ")
}

// ValidSHA256 dice si es una huella SHA-256 en hexadecimal minúscula.
func ValidSHA256(s string) bool { return reSHA.MatchString(s) }

// ValidID dice si sirve como id de app o de descarga.
func ValidID(s string) bool { return reID.MatchString(s) }

// ValidVersion dice si es una etiqueta de versión aceptable.
func ValidVersion(s string) bool { return reVersion.MatchString(s) }

// Parse lee y valida un catálogo.
func Parse(raw []byte) (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("catálogo ilegible: %w", err)
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func cleanText(s string) bool { return strings.IndexFunc(s, unicode.IsControl) < 0 }

func runes(s string) int { return len([]rune(s)) }

// CheckDownloadURL acepta sólo enlaces de descarga de una release de GitHub:
// https://github.com/<usuario>/<repositorio>/releases/download/<tag>/<archivo>
func CheckDownloadURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("enlace de descarga no permitido")
	}
	if !reGHPath.MatchString(u.EscapedPath()) || strings.Contains(u.EscapedPath(), "..") {
		return fmt.Errorf("el enlace de descarga no es de una release de GitHub")
	}
	return nil
}

// CheckListURL acepta sólo los lugares de donde OpenHub baja la lista online.
func CheckListURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Port() != "" {
		return fmt.Errorf("dirección de la lista no permitida")
	}
	switch u.Hostname() {
	case "raw.githubusercontent.com", "drive.usercontent.google.com":
		return nil
	}
	return fmt.Errorf("la lista tiene que estar en GitHub (raw.githubusercontent.com) o en Google Drive")
}

// GitHubHost dice si el host pertenece a GitHub (para seguir redirecciones de las descargas).
func GitHubHost(host string) bool {
	h := strings.ToLower(host)
	return h == "github.com" || h == "githubusercontent.com" || strings.HasSuffix(h, ".githubusercontent.com")
}

func checkIconData(s string) error {
	if !strings.HasPrefix(s, iconDataPrefix) {
		return fmt.Errorf("ícono propio inválido (tiene que ser un PNG)")
	}
	if len(s) > MaxIconBytes*4/3+len(iconDataPrefix)+8 {
		return fmt.Errorf("ícono propio demasiado grande")
	}
	b, err := base64.StdEncoding.DecodeString(s[len(iconDataPrefix):])
	if err != nil || len(b) > MaxIconBytes {
		return fmt.Errorf("ícono propio ilegible o demasiado grande")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("el ícono propio no es un PNG válido")
	}
	if cfg.Width != cfg.Height || cfg.Width < minIconSide || cfg.Width > maxIconSide {
		return fmt.Errorf("el ícono propio tiene que ser cuadrado, de %d a %d píxeles", minIconSide, maxIconSide)
	}
	return nil
}

// Validate rechaza cualquier dato que pueda terminar escribiendo fuera de la carpeta de descargas,
// pidiendo algo que no sea un archivo de Drive o de una release de GitHub, o rompiendo la pantalla.
func (c *Catalog) Validate() error {
	if len(c.Apps) > MaxApps {
		return fmt.Errorf("demasiadas apps (máximo %d)", MaxApps)
	}
	cats := map[string]bool{}
	for _, n := range c.Categories {
		if strings.TrimSpace(n) == "" || runes(n) > 40 || !cleanText(n) {
			return fmt.Errorf("categoría inválida")
		}
		cats[n] = true
	}
	if h := c.Hub; h != nil {
		if !Comparable(h.Version) || !reVersion.MatchString(h.Version) || h.Size <= 0 || h.Size > MaxHubBytes ||
			!reSHA.MatchString(h.SHA256) || CheckDownloadURL(h.URL) != nil {
			return fmt.Errorf("la versión nueva de OpenHub que trae la lista es inválida")
		}
	}
	seen := map[string]bool{}
	for i := range c.Apps {
		a := &c.Apps[i]
		if !reID.MatchString(a.ID) {
			return fmt.Errorf("app %q: id inválido", a.ID)
		}
		if seen[a.ID] {
			return fmt.Errorf("app %q repetida", a.ID)
		}
		seen[a.ID] = true
		if strings.TrimSpace(a.Name) == "" || runes(a.Name) > 80 || !cleanText(a.Name) {
			return fmt.Errorf("app %q: nombre inválido", a.ID)
		}
		if !ValidFilename(a.DirName()) {
			return fmt.Errorf("app %q: nombre inválido para usarlo como carpeta (si lleva acentos, poné un «folder» sin ellos)", a.ID)
		}
		if a.Version != "" && !reVersion.MatchString(a.Version) {
			return fmt.Errorf("app %q: versión inválida", a.ID)
		}
		if !cats[a.Category] {
			return fmt.Errorf("app %q: categoría %q no existe", a.ID, a.Category)
		}
		switch {
		case a.IconData != "":
			if err := checkIconData(a.IconData); err != nil {
				return fmt.Errorf("app %q: %w", a.ID, err)
			}
			if a.Icon != "" && !reIcon.MatchString(a.Icon) {
				return fmt.Errorf("app %q: ícono inválido", a.ID)
			}
		case !reIcon.MatchString(a.Icon):
			return fmt.Errorf("app %q: ícono inválido", a.ID)
		}
		if runes(a.Tagline) > MaxTagline || !cleanText(a.Tagline) {
			return fmt.Errorf("app %q: la frase corta es inválida o muy larga (máximo %d caracteres)", a.ID, MaxTagline)
		}
		if runes(a.Description) > MaxDescription || !cleanText(strings.ReplaceAll(a.Description, "\n", " ")) {
			return fmt.Errorf("app %q: la descripción es inválida o muy larga (máximo %d caracteres)", a.ID, MaxDescription)
		}
		if len(a.Details) > MaxDetails || len(a.Changes) > MaxChanges {
			return fmt.Errorf("app %q: demasiadas características o novedades", a.ID)
		}
		for _, l := range append(append([]string{}, a.Details...), a.Changes...) {
			if strings.TrimSpace(l) == "" || runes(l) > MaxDetailLen || !cleanText(l) {
				return fmt.Errorf("app %q: una característica o novedad es inválida o muy larga (máximo %d caracteres)", a.ID, MaxDetailLen)
			}
		}
		if len(a.Shots) > MaxShots {
			return fmt.Errorf("app %q: demasiadas capturas (máximo %d)", a.ID, MaxShots)
		}
		for _, s := range a.Shots {
			if s.Size <= 0 || s.Size > MaxShotBytes || !reSHA.MatchString(s.SHA256) ||
				s.Width <= 0 || s.Height <= 0 || s.Width > MaxShotSide || s.Height > MaxShotSide || CheckDownloadURL(s.URL) != nil {
				return fmt.Errorf("app %q: captura de pantalla inválida", a.ID)
			}
		}
		if len(a.Withdrawn) > MaxWithdrawn {
			return fmt.Errorf("app %q: demasiadas versiones retiradas", a.ID)
		}
		for _, v := range a.Withdrawn {
			if !reVersion.MatchString(v) || v == a.Version {
				return fmt.Errorf("app %q: versión retirada inválida", a.ID)
			}
		}
		if len(a.Downloads) == 0 {
			return fmt.Errorf("app %q: sin descargas", a.ID)
		}
		if len(a.Downloads) > MaxDownloads {
			return fmt.Errorf("app %q: demasiadas descargas (máximo %d)", a.ID, MaxDownloads)
		}
		dseen := map[string]bool{}
		for j := range a.Downloads {
			d := &a.Downloads[j]
			if !reID.MatchString(d.ID) || dseen[d.ID] {
				return fmt.Errorf("app %q: descarga %q con id inválido o repetido", a.ID, d.ID)
			}
			dseen[d.ID] = true
			if runes(d.Label) > MaxLabel || !cleanText(d.Label) {
				return fmt.Errorf("%s/%s: nombre de la descarga inválido", a.ID, d.ID)
			}
			switch d.OS {
			case "windows", "linux", "any":
			default:
				return fmt.Errorf("%s/%s: os inválido", a.ID, d.ID)
			}
			switch d.Kind {
			case "installer", "program", "archive", "source":
			default:
				return fmt.Errorf("%s/%s: tipo inválido", a.ID, d.ID)
			}
			if !reFilename.MatchString(d.Filename) || strings.Contains(d.Filename, "..") {
				return fmt.Errorf("%s/%s: nombre de archivo inválido", a.ID, d.ID)
			}
			if d.Size <= 0 {
				return fmt.Errorf("%s/%s: tamaño inválido", a.ID, d.ID)
			}
			if d.SHA256 != "" && !reSHA.MatchString(d.SHA256) {
				return fmt.Errorf("%s/%s: SHA-256 inválido", a.ID, d.ID)
			}
			if d.URL != "" {
				if d.Drive != "" || len(d.Parts) > 0 {
					return fmt.Errorf("%s/%s: tiene un enlace y también un id de Drive o partes", a.ID, d.ID)
				}
				if err := CheckDownloadURL(d.URL); err != nil {
					return fmt.Errorf("%s/%s: %w", a.ID, d.ID, err)
				}
				continue
			}
			if len(d.Parts) == 0 {
				if !reDrive.MatchString(d.Drive) {
					return fmt.Errorf("%s/%s: id de Drive inválido", a.ID, d.ID)
				}
				continue
			}
			if d.Drive != "" {
				return fmt.Errorf("%s/%s: tiene partes y también un id suelto", a.ID, d.ID)
			}
			var sum int64
			pseen := map[string]bool{}
			for _, p := range d.Parts {
				if !reFilename.MatchString(p.Name) || strings.Contains(p.Name, "..") || p.Name == d.Filename || pseen[p.Name] {
					return fmt.Errorf("%s/%s: parte %q inválida", a.ID, d.ID, p.Name)
				}
				pseen[p.Name] = true
				if p.Size <= 0 || !reDrive.MatchString(p.Drive) {
					return fmt.Errorf("%s/%s: parte %q con datos inválidos", a.ID, d.ID, p.Name)
				}
				sum += p.Size
			}
			if sum != d.Size {
				return fmt.Errorf("%s/%s: las partes suman %d y el archivo dice %d", a.ID, d.ID, sum, d.Size)
			}
		}
	}
	return nil
}

// sameSource dice si la descarga es la misma que otra ya conocida (mismo archivo de Drive).
func sameSource(a, b *Download) bool {
	if a.Size != b.Size || a.Drive != b.Drive || a.URL != b.URL || len(a.Parts) != len(b.Parts) {
		return false
	}
	for i := range a.Parts {
		if a.Parts[i] != b.Parts[i] {
			return false
		}
	}
	return true
}

// ValidateRemote aplica, además de Validate, las reglas de una lista que llega por internet:
// todo archivo tiene que traer su huella SHA-256, salvo que sea exactamente uno que ya viene
// con el programa (los que se publicaron antes de que existieran las huellas).
func (c *Catalog) ValidateRemote(embedded *Catalog) error {
	if err := c.Validate(); err != nil {
		return err
	}
	for i := range c.Apps {
		a := &c.Apps[i]
		for j := range a.Downloads {
			d := &a.Downloads[j]
			if strings.TrimSpace(d.Label) == "" {
				return fmt.Errorf("%s/%s: falta el nombre de la descarga", a.ID, d.ID)
			}
			if d.SHA256 != "" {
				continue
			}
			if embedded != nil && d.URL == "" {
				if _, ed := embedded.Find(a.ID, d.ID); ed != nil && sameSource(d, ed) {
					continue
				}
			}
			return fmt.Errorf("%s/%s: falta la huella SHA-256", a.ID, d.ID)
		}
	}
	return nil
}

// ------------------------------------------------------------------ nombres

var foldAccents = strings.NewReplacer(
	"á", "a", "à", "a", "â", "a", "ä", "a", "ã", "a", "å", "a",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i",
	"ó", "o", "ò", "o", "ô", "o", "ö", "o", "õ", "o",
	"ú", "u", "ù", "u", "û", "u", "ü", "u",
	"ñ", "n", "ç", "c", "ß", "ss",
	"Á", "A", "À", "A", "Â", "A", "Ä", "A", "Ã", "A", "Å", "A",
	"É", "E", "È", "E", "Ê", "E", "Ë", "E",
	"Í", "I", "Ì", "I", "Î", "I", "Ï", "I",
	"Ó", "O", "Ò", "O", "Ô", "O", "Ö", "O", "Õ", "O",
	"Ú", "U", "Ù", "U", "Û", "U", "Ü", "U",
	"Ñ", "N", "Ç", "C",
)

// ASCIIName saca los acentos y deja sólo letras, números, espacio, punto y guion, para usarlo
// como nombre de carpeta o de archivo. Si no queda nada utilizable devuelve "app".
func ASCIIName(s string) string {
	s = foldAccents.Replace(s)
	var b strings.Builder
	lastSpace := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-':
			b.WriteRune(r)
			lastSpace = false
		case r == ' ' || r == '_':
			if !lastSpace {
				b.WriteRune(' ')
			}
			lastSpace = true
		}
	}
	out := strings.Trim(b.String(), " .-")
	if len(out) > 60 {
		out = strings.Trim(out[:60], " .-")
	}
	out = strings.ReplaceAll(out, "..", ".")
	if out == "" || !ValidFilename(out) {
		return "app"
	}
	return out
}

// Slug arma un id de app a partir del nombre: "Bóveda Inversiones" -> "boveda-inversiones".
func Slug(name string) string {
	s := strings.ToLower(ASCIIName(name))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			b.WriteRune('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 40 {
		out = strings.Trim(out[:40], "-")
	}
	if out == "" {
		return "app"
	}
	return out
}

// ------------------------------------------------------------------ versiones

// versionParts separa "0.67.0" (o "v0.67.0") en números. Si no son sólo números separados
// por puntos, no se puede comparar y devuelve false.
func versionParts(v string) ([]int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" {
		return nil, false
	}
	fields := strings.Split(v, ".")
	out := make([]int, len(fields))
	for i, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 {
			return nil, false
		}
		out[i] = n
	}
	return out, true
}

// Comparable dice si la versión se puede comparar con otras (sólo números separados por puntos).
func Comparable(v string) bool { _, ok := versionParts(v); return ok }

// VersionOlder dice si la versión a es más vieja que la b. Si no se pueden comparar, false.
func VersionOlder(a, b string) bool {
	pa, oka := versionParts(a)
	pb, okb := versionParts(b)
	if !oka || !okb {
		return false
	}
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			return x < y
		}
	}
	return false
}
