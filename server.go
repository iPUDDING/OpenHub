package main

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed all:ui
var uiFS embed.FS

const csp = "default-src 'none'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; " +
	"connect-src 'self'; font-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// App junta todo lo que vive mientras el programa está abierto.
type App struct {
	dataDir    string
	logPath    string
	profileDir string
	remote     *remoteList // lista online (nil si el programa no trae configuración)
	cfg        *ConfigStore
	st         *StateStore
	mgr        *Manager

	token    string
	instance string
	port     int
	user     string
	platform string
	noUI     bool

	lastPing atomic.Int64 // última señal de la ventana (unix nano)
	byeAt    atomic.Int64 // la ventana avisó que se cierra (unix nano), 0 si no
	online   atomic.Bool

	windowClosed   atomic.Bool // el proceso del navegador que abrimos terminó (después de estar un rato abierto)
	browserTracked atomic.Bool

	update selfUpdater // actualización del propio OpenHub

	quit     chan string
	quitOnce sync.Once
}

func (a *App) touch() {
	a.lastPing.Store(time.Now().UnixNano())
	a.byeAt.Store(0)
}

func (a *App) requestQuit(reason string) {
	a.quitOnce.Do(func() { a.quit <- reason })
}

func init() {
	// En Windows Go lee los tipos de archivo del registro, que a veces está mal (por ejemplo
	// .js como texto plano). Los fijamos acá para que la interfaz cargue siempre.
	for ext, typ := range map[string]string{
		".html": "text/html; charset=utf-8",
		".js":   "text/javascript; charset=utf-8",
		".css":  "text/css; charset=utf-8",
		".svg":  "image/svg+xml",
		".png":  "image/png",
		".ico":  "image/x-icon",
		".json": "application/json",
	} {
		_ = mime.AddExtensionType(ext, typ)
	}
}

func (a *App) handler() http.Handler {
	sub, err := fs.Sub(uiFS, "ui")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/hello", a.handleHello)
	mux.HandleFunc("POST /api/bye", a.handleBye)
	mux.HandleFunc("GET /api/state", a.api(a.handleState))
	mux.HandleFunc("POST /api/download", a.api(a.handleDownload))
	mux.HandleFunc("POST /api/pause", a.api(a.handlePause))
	mux.HandleFunc("POST /api/open", a.api(a.handleOpen))
	mux.HandleFunc("POST /api/delete", a.api(a.handleDelete))
	mux.HandleFunc("POST /api/selfupdate", a.api(a.handleSelfUpdate))
	mux.HandleFunc("GET /shot/{sha}", a.handleShot)
	mux.HandleFunc("POST /api/reveal", a.api(a.handleReveal))
	mux.HandleFunc("POST /api/config", a.api(a.handleConfig))
	mux.HandleFunc("POST /api/openfolder", a.api(a.handleOpenFolder))
	mux.HandleFunc("POST /api/openlog", a.api(a.handleOpenLog))
	mux.HandleFunc("POST /api/catalog/refresh", a.api(a.handleCatalogRefresh))
	mux.HandleFunc("POST /api/quit", a.api(a.handleQuit))
	registerTestRoutes(mux, a)
	mux.Handle("GET /", http.FileServer(http.FS(sub)))
	return a.guard(mux)
}

func (a *App) hostOK(host string) bool {
	return host == fmt.Sprintf("127.0.0.1:%d", a.port) || host == fmt.Sprintf("localhost:%d", a.port)
}

func (a *App) originOK(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" {
		return false
	}
	return a.hostOK(u.Host)
}

// guard pone los encabezados de seguridad y rechaza pedidos que no vengan de esta misma
// máquina con el nombre esperado (protege contra páginas web que intenten hablarle al
// programa mediante "DNS rebinding").
func (a *App) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", csp)
		if !a.hostOK(r.Host) {
			http.Error(w, "host no permitido", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type apiHandler func(r *http.Request) (any, error)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (a *App) tokenOK(got string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(a.token)) == 1
}

func (a *App) api(h apiHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.tokenOK(r.Header.Get("X-OpenHub-Token")) {
			writeErr(w, http.StatusUnauthorized, "Sesión no válida. Cerrá esta ventana y abrí OpenHub de nuevo.")
			return
		}
		if r.Method == http.MethodPost {
			mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if mt != "application/json" {
				writeErr(w, http.StatusUnsupportedMediaType, "Pedido no válido.")
				return
			}
			if o := r.Header.Get("Origin"); o != "" && !a.originOK(o) {
				writeErr(w, http.StatusForbidden, "Origen no permitido.")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		}
		a.touch()
		res, err := h(r)
		if err != nil {
			var ue userError
			if errors.As(err, &ue) {
				writeErr(w, http.StatusBadRequest, ue.Error())
			} else {
				logf("api %s: %v", r.URL.Path, err)
				writeErr(w, http.StatusInternalServerError, "Error interno de OpenHub. Hay más detalle en el registro.")
			}
			return
		}
		writeJSON(w, http.StatusOK, res)
	}
}

// ---- sin token: sólo lo que otra copia de OpenHub necesita para reconocer a ésta

func (a *App) handleHello(w http.ResponseWriter, r *http.Request) {
	a.touch()
	writeJSON(w, http.StatusOK, map[string]any{"app": appName, "version": appVersion, "instance": a.instance})
}

// handleBye lo llama la página al cerrarse (con sendBeacon, que no puede mandar encabezados,
// por eso el token viaja en el cuerpo). Si en unos segundos no vuelve a haber señales,
// el programa se cierra solo.
func (a *App) handleBye(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var in struct {
		T string `json:"t"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !a.tokenOK(in.T) {
		writeErr(w, http.StatusUnauthorized, "no autorizado")
		return
	}
	if o := r.Header.Get("Origin"); o != "" && !a.originOK(o) {
		writeErr(w, http.StatusForbidden, "origen no permitido")
		return
	}
	a.byeAt.Store(time.Now().UnixNano())
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- estado completo para la interfaz

type apiDownload struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	OS       string   `json:"os"`
	Kind     string   `json:"kind"`
	Primary  bool     `json:"primary"`
	Filename string   `json:"filename"`
	Size     int64    `json:"size"`
	SHA256   string   `json:"sha256,omitempty"`
	Parts    int      `json:"parts"`
	Progress Progress `json:"progress"`
}

type apiShot struct {
	ID     string `json:"id"` // la huella: se pide en /shot/<id>
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type apiApp struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Folder      string        `json:"folder"`
	Version     string        `json:"version"`
	Category    string        `json:"category"`
	Featured    bool          `json:"featured"`
	Icon        string        `json:"icon"`
	IconData    string        `json:"iconData,omitempty"`
	Admin       bool          `json:"admin,omitempty"`
	Tagline     string        `json:"tagline"`
	Description string        `json:"description"`
	Details     []string      `json:"details"`
	Changes     []string      `json:"changes"`
	New         bool          `json:"new,omitempty"`
	Shots       []apiShot     `json:"shots,omitempty"`
	Withdrawn   []string      `json:"withdrawn,omitempty"`
	Downloads   []apiDownload `json:"downloads"`
}

type apiState struct {
	Version     string        `json:"version"`
	Platform    string        `json:"platform"`
	User        string        `json:"user"`
	Online      bool          `json:"online"`
	DownloadDir string        `json:"downloadDir"`
	DefaultDir  string        `json:"defaultDir"`
	DataDir     string        `json:"dataDir"`
	LogPath     string        `json:"logPath"`
	Busy        int           `json:"busy"`
	Categories  []string      `json:"categories"`
	Apps        []apiApp      `json:"apps"`
	Time        string        `json:"time"`
	Remote      RemoteStatus  `json:"remote"`
	HubUpdate   *apiHubUpdate `json:"hubUpdate,omitempty"`
}

func (a *App) handleState(r *http.Request) (any, error) {
	cat := a.mgr.Catalog()
	st := apiState{
		Version: appVersion, Platform: a.platform, User: a.user, Online: a.online.Load(),
		DownloadDir: a.cfg.DownloadDir(), DefaultDir: a.cfg.Default(), DataDir: a.dataDir, LogPath: a.logPath,
		Busy: a.mgr.ActiveCount(), Categories: cat.Categories, Time: time.Now().Format(time.RFC3339),
		Remote: a.remote.Status(), HubUpdate: a.hubUpdateState(),
	}
	fresh := a.st.MarkSeen(appIDs(cat), time.Now())
	for i := range cat.Apps {
		app := &cat.Apps[i]
		aa := apiApp{
			ID: app.ID, Name: app.Name, Folder: app.DirName(), Version: app.Version, Category: app.Category, Featured: app.Featured,
			Icon: app.Icon, IconData: app.IconData, Admin: app.Admin, Tagline: app.Tagline, Description: app.Description,
			Details: nonNil(app.Details), Changes: nonNil(app.Changes), New: fresh[app.ID],
			Withdrawn: app.Withdrawn,
		}
		for _, s := range app.Shots {
			aa.Shots = append(aa.Shots, apiShot{ID: s.SHA256, Width: s.Width, Height: s.Height})
		}
		for j := range app.Downloads {
			d := &app.Downloads[j]
			aa.Downloads = append(aa.Downloads, apiDownload{
				ID: d.ID, Label: d.Label, OS: d.OS, Kind: d.Kind, Primary: d.Primary, Filename: d.Filename,
				Size: d.Size, SHA256: d.SHA256, Parts: len(d.Parts), Progress: a.mgr.Status(app, d),
			})
		}
		st.Apps = append(st.Apps, aa)
	}
	return st, nil
}

type dlRef struct {
	App string `json:"app"`
	DL  string `json:"dl"`
}

func appIDs(c *Catalog) []string {
	out := make([]string, len(c.Apps))
	for i := range c.Apps {
		out[i] = c.Apps[i].ID
	}
	return out
}

func (a *App) handleDelete(r *http.Request) (any, error) {
	in, err := decodeRef(r)
	if err != nil {
		return nil, err
	}
	return a.mgr.Remove(in.App, in.DL)
}

func decodeRef(r *http.Request) (dlRef, error) {
	var in dlRef
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return in, userError("Pedido no válido.")
	}
	return in, nil
}

func (a *App) handleDownload(r *http.Request) (any, error) {
	in, err := decodeRef(r)
	if err != nil {
		return nil, err
	}
	if err := a.mgr.Start(in.App, in.DL); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

// handleCatalogRefresh pide consultar la lista online ahora (si el programa tiene una).
func (a *App) handleCatalogRefresh(r *http.Request) (any, error) {
	a.remote.Kick()
	return map[string]bool{"ok": true}, nil
}

func (a *App) handlePause(r *http.Request) (any, error) {
	in, err := decodeRef(r)
	if err != nil {
		return nil, err
	}
	a.mgr.Pause(in.App, in.DL)
	return map[string]bool{"ok": true}, nil
}

func (a *App) handleOpen(r *http.Request) (any, error) {
	in, err := decodeRef(r)
	if err != nil {
		return nil, err
	}
	path, err := a.mgr.FileToOpen(in.App, in.DL)
	if err != nil {
		return nil, err
	}
	logf("abriendo %s", path)
	if err := openPath(path); err != nil {
		logf("no pude abrir %s: %v", path, err)
		return nil, userError("Windows no pudo abrir el archivo. Probá con «Mostrar en carpeta» y abrilo desde ahí.")
	}
	return map[string]bool{"ok": true}, nil
}

func (a *App) handleReveal(r *http.Request) (any, error) {
	in, err := decodeRef(r)
	if err != nil {
		return nil, err
	}
	path, err := a.mgr.PathToReveal(in.App, in.DL)
	if err != nil {
		return nil, err
	}
	if err := revealPath(path); err != nil {
		logf("no pude mostrar %s: %v", path, err)
		return nil, userError("No pude abrir el Explorador de archivos.")
	}
	return map[string]bool{"ok": true}, nil
}

func (a *App) handleConfig(r *http.Request) (any, error) {
	var in struct {
		DownloadDir string `json:"downloadDir"`
		Reset       bool   `json:"reset"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return nil, userError("Pedido no válido.")
	}
	if a.mgr.ActiveCount() > 0 {
		return nil, userError("Hay descargas en curso. Esperá a que terminen (o pausalas) para cambiar la carpeta.")
	}
	dir := in.DownloadDir
	if in.Reset {
		dir = a.cfg.Default()
	}
	if err := a.cfg.SetDownloadDir(dir); err != nil {
		return nil, userError(err.Error())
	}
	logf("carpeta de descargas: %s", a.cfg.DownloadDir())
	return map[string]string{"downloadDir": a.cfg.DownloadDir()}, nil
}

func (a *App) handleOpenFolder(r *http.Request) (any, error) {
	dir := a.cfg.DownloadDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, userError("No pude crear la carpeta de descargas.")
	}
	if err := revealPath(dir); err != nil {
		return nil, userError("No pude abrir el Explorador de archivos.")
	}
	return map[string]bool{"ok": true}, nil
}

func (a *App) handleOpenLog(r *http.Request) (any, error) {
	if err := revealPath(a.logPath); err != nil {
		return nil, userError("No pude abrir el Explorador de archivos.")
	}
	return map[string]bool{"ok": true}, nil
}

func (a *App) handleQuit(r *http.Request) (any, error) {
	go func() {
		time.Sleep(200 * time.Millisecond)
		a.requestQuit("pedido desde la ventana")
	}()
	return map[string]bool{"ok": true}, nil
}

// ---- conexión a internet (de verdad, no un cartel fijo)

func (a *App) checkOnline(addr string) {
	for {
		c, err := net.DialTimeout("tcp", addr, 3*time.Second)
		if err == nil {
			_ = c.Close()
		}
		a.online.Store(err == nil)
		time.Sleep(20 * time.Second)
	}
}

func hostPort(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return "drive.usercontent.google.com:443"
	}
	if u.Port() != "" {
		return u.Host
	}
	port := "443"
	if u.Scheme == "http" {
		port = "80"
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func cleanUser(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "Usuario"
	}
	if len(s) > 32 {
		s = s[:32]
	}
	return s
}
