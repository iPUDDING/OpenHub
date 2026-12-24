package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"openhub/internal/catalog"
)

const (
	maxAttempts   = 5 // intentos por pieza (cada uno retoma donde quedó el anterior)
	maxConcurrent = 3 // descargas simultáneas
	driveBase     = "https://drive.usercontent.google.com"
	githubBase    = "https://github.com"
)

var (
	stallTimeout = 45 * time.Second // sin recibir un solo byte durante este tiempo = conexión muerta
	retryBackoff = 2 * time.Second  // espera antes de reintentar (se multiplica por el nro. de intento)
)

var userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) OpenHub/" + appVersion

// ------------------------------------------------------------------ errores

// userError es un mensaje pensado para mostrarse tal cual a la persona.
type userError string

func (e userError) Error() string { return string(e) }

// permError es un fallo que no tiene sentido reintentar solo.
type permError struct{ msg string }

func (e *permError) Error() string { return e.msg }

func permanent(format string, a ...any) error { return &permError{msg: fmt.Sprintf(format, a...)} }

func isPermanent(err error) bool {
	var pe *permError
	return errors.As(err, &pe)
}

var (
	errQuota = permanent("Google Drive bloqueó la descarga de este archivo por ahora porque tuvo demasiadas descargas. Probá de nuevo más tarde (puede tardar hasta 24 horas).")
	errPriv  = permanent("Este archivo ya no es público en Google Drive (pide iniciar sesión). Avisale a quien publicó la app.")
	errHTML  = permanent("Google Drive devolvió una página en lugar del archivo y no pude seguir. Probá de nuevo en un rato.")
	errStall = errors.New("la conexión se quedó sin recibir datos")
)

func httpStatusError(code int) error {
	switch code {
	case http.StatusNotFound:
		return permanent("El archivo ya no está en Google Drive (error 404). Avisale a quien publicó la app.")
	case http.StatusForbidden:
		return permanent("Google Drive rechazó la descarga (error 403). Puede ser un límite de descargas o que el archivo ya no sea público.")
	case http.StatusUnauthorized:
		return errPriv
	case http.StatusTooManyRequests:
		return errQuota
	}
	return fmt.Errorf("Google Drive respondió con el error %d", code)
}

// httpStatusErrorGH es lo mismo para los archivos que se bajan de una release de GitHub.
func httpStatusErrorGH(code int) error {
	switch code {
	case http.StatusNotFound:
		return permanent("El archivo ya no está en GitHub (error 404). Avisale a quien publicó la app.")
	case http.StatusForbidden, http.StatusTooManyRequests:
		return permanent("GitHub rechazó la descarga (error %d). Probá de nuevo más tarde.", code)
	}
	return fmt.Errorf("GitHub respondió con el error %d", code)
}

func friendly(err error) string {
	var pe *permError
	if errors.As(err, &pe) {
		return pe.msg
	}
	if isDiskFull(err) {
		return "No hay espacio suficiente en el disco. Liberá espacio o elegí otra carpeta en Configuración."
	}
	if errors.Is(err, errStall) {
		return "La conexión se quedó sin recibir datos. Tocá Reanudar: sigue desde donde quedó."
	}
	if isFileInUse(err) {
		return "No pude guardar el archivo nuevo: Windows lo tiene en uso o la carpeta no deja escribir. Si estás actualizando, cerrá la app (o su instalador) y tocá Reanudar: no hace falta bajar todo de nuevo."
	}
	var ue *url.Error
	var ne net.Error
	var dns *net.DNSError
	if errors.As(err, &dns) || errors.As(err, &ue) || errors.As(err, &ne) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return "No pude conectarme con Google Drive o GitHub, o se cortó la conexión. Revisá tu internet y tocá Reanudar: sigue desde donde quedó."
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return "No pude escribir en la carpeta de descargas (" + pathErr.Op + "). Revisá los permisos o elegí otra carpeta en Configuración."
	}
	return "La descarga se interrumpió. Tocá Reanudar para seguir desde donde quedó."
}

// ------------------------------------------------------------------ tipos públicos

// Progress es lo que ve la interfaz de cada descarga.
type Progress struct {
	Phase    string  `json:"phase"` // idle | partial | downloading | joining | verifying | done | error
	Received int64   `json:"received"`
	Total    int64   `json:"total"`
	Speed    float64 `json:"speed"`
	Part     int     `json:"part,omitempty"`
	Parts    int     `json:"parts,omitempty"`
	Error    string  `json:"error,omitempty"`
	SHA256   string  `json:"sha256,omitempty"`   // la que calculó OpenHub
	Verified string  `json:"verified,omitempty"` // published | none | unchecked
	Path     string  `json:"path,omitempty"`
	DoneAt   string  `json:"doneAt,omitempty"`
	Version  string  `json:"version,omitempty"`

	// Actualizaciones: hay una copia vieja de esta descarga (bajada por OpenHub y sin tocar)
	// y el catálogo trae otro archivo.
	Update     bool      `json:"update,omitempty"`
	OldVersion string    `json:"oldVersion,omitempty"`
	OldPath    string    `json:"oldPath,omitempty"`
	Replaced   *Replaced `json:"replaced,omitempty"` // lo que pasó con la copia anterior, si ésta fue una actualización
}

type job struct {
	key     string
	app     *AppEntry
	dl      *Download
	cancel  context.CancelFunc
	started time.Time

	received   atomic.Int64
	phaseDone  atomic.Int64
	phaseTotal atomic.Int64

	mu    sync.Mutex
	phase string
	part  int
	speed float64
	lastB int64
	lastT time.Time
}

func (j *job) setPhase(p string) {
	j.mu.Lock()
	j.phase = p
	j.mu.Unlock()
}

func (j *job) setPart(i int) {
	j.mu.Lock()
	j.part = i
	j.mu.Unlock()
}

func (j *job) snapshot() Progress {
	j.mu.Lock()
	defer j.mu.Unlock()
	p := Progress{Phase: j.phase, Part: j.part + 1, Parts: len(j.dl.Items()), Total: j.dl.Size}
	if j.phase == "downloading" {
		now := time.Now()
		rcv := j.received.Load()
		p.Received = rcv
		if j.lastT.IsZero() {
			j.lastT, j.lastB = now, rcv
		}
		if dt := now.Sub(j.lastT).Seconds(); dt >= 0.8 {
			inst := float64(rcv-j.lastB) / dt
			if inst < 0 {
				inst = 0
			}
			if j.speed == 0 {
				j.speed = inst
			} else {
				j.speed = 0.6*j.speed + 0.4*inst
			}
			j.lastT, j.lastB = now, rcv
		}
		p.Speed = j.speed
	} else {
		p.Received = j.phaseDone.Load()
		p.Total = j.phaseTotal.Load()
	}
	return p
}

// ------------------------------------------------------------------ administrador

type Manager struct {
	cat      atomic.Pointer[Catalog] // se puede reemplazar mientras corre (lista online)
	cfg      *ConfigStore
	st       *StateStore
	base     string
	baseHost string
	ghBase   string // dónde están las releases de GitHub (se cambia sólo en las pruebas)
	client   *http.Client

	rootCtx    context.Context
	rootCancel context.CancelFunc
	wg         sync.WaitGroup

	mu   sync.Mutex
	jobs map[string]*job
	errs map[string]string
}

func newManager(cat *Catalog, cfg *ConfigStore, st *StateStore, base string) *Manager {
	if base == "" {
		base = driveBase
	}
	base = strings.TrimRight(base, "/")
	bu, _ := url.Parse(base)
	host := ""
	if bu != nil {
		host = bu.Host
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		cfg: cfg, st: st, base: base, baseHost: host, ghBase: githubBase,
		client:  newHTTPClient(host),
		rootCtx: ctx, rootCancel: cancel,
		jobs: map[string]*job{}, errs: map[string]string{},
	}
	m.cat.Store(cat)
	return m
}

// Catalog devuelve el catálogo vigente.
func (m *Manager) Catalog() *Catalog { return m.cat.Load() }

// SetCatalog cambia el catálogo vigente. Las descargas en curso siguen con el que tenían.
func (m *Manager) SetCatalog(c *Catalog) { m.cat.Store(c) }

func allowedHost(u *url.URL, baseHost string) bool {
	if baseHost != "" && u.Host == baseHost {
		return true
	}
	if u.Scheme != "https" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	for _, suf := range []string{"google.com", "googleusercontent.com", "googleapis.com"} {
		if h == suf || strings.HasSuffix(h, "."+suf) {
			return true
		}
	}
	return catalog.GitHubHost(h)
}

func newHTTPClient(baseHost string) *http.Client {
	jar, _ := cookiejar.New(nil)
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: time.Second,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport: tr,
		Jar:       jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 8 {
				return errors.New("demasiadas redirecciones")
			}
			if !allowedHost(req.URL, baseHost) {
				return permanent("El servidor de descargas redirigió a un sitio que OpenHub no permite (%s).", req.URL.Host)
			}
			return nil
		},
	}
}

func (m *Manager) appDir(app *AppEntry) string {
	return filepath.Join(m.cfg.DownloadDir(), app.DirName())
}

// itemURL arma la dirección de donde se baja la pieza.
func (m *Manager) itemURL(it item) string {
	if it.URL != "" {
		return m.ghBase + strings.TrimPrefix(it.URL, githubBase)
	}
	return m.driveURL(it.Drive)
}

func (m *Manager) driveURL(id string) string {
	q := url.Values{}
	q.Set("id", id)
	q.Set("export", "download")
	q.Set("confirm", "t")
	return m.base + "/download?" + q.Encode()
}

func (m *Manager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.jobs)
}

func fileSize(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return 0
	}
	return fi.Size()
}

// versionOlder dice si la versión a es más vieja que la b. Si no se pueden comparar, false.
func versionOlder(a, b string) bool { return catalog.VersionOlder(a, b) }

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// partTag identifica de qué archivo de Drive es un temporal: el id y el tamaño.
func partTag(it item) string { return it.Tag() }

// partialBytes dice cuántos bytes ya bajados de una pieza se pueden aprovechar al retomar.
// Sólo sirven si el temporal es de este mismo archivo de Drive: uno de otra versión (o de
// origen desconocido) mezclado con lo nuevo daría un archivo roto que ni se nota si el
// autor no publicó la huella.
func (m *Manager) partialBytes(part string, it item) int64 {
	n := fileSize(part)
	if n == 0 || n > it.Size || m.st.Partial(part) != partTag(it) {
		return 0
	}
	return n
}

// currentFile dice si en la carpeta está justo el archivo que describe el catálogo.
func (m *Manager) currentFile(app *AppEntry, dl *Download, key, final string) (Progress, bool) {
	fi, err := os.Stat(final)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != dl.Size {
		return Progress{}, false
	}
	p := Progress{Phase: "done", Received: dl.Size, Total: dl.Size, Path: final, Verified: "unchecked"}
	rec, ok := m.st.Get(key)
	if !ok || rec.Size != fi.Size() || rec.ModNano != fi.ModTime().UnixNano() {
		return p, true // un archivo que OpenHub no registró (por ejemplo, lo copiaron a mano)
	}
	if dl.SHA256 != "" && !strings.EqualFold(rec.SHA256, dl.SHA256) {
		// Mismo nombre y mismo tamaño, pero no es el archivo que describe el catálogo: es una versión anterior.
		return Progress{}, false
	}
	p.SHA256, p.DoneAt, p.Version, p.Replaced = rec.SHA256, rec.At, rec.Version, rec.Replaced
	p.Verified = rec.Verified
	switch {
	case dl.SHA256 != "":
		p.Verified = "published" // la huella que calculó OpenHub coincide con la publicada ahora
	case rec.Verified == "published":
		p.Verified = "unchecked" // ya no hay huella publicada con qué compararla
	}
	return p, true
}

// olderCopy busca una copia anterior de esta descarga: un archivo que OpenHub bajó antes (otra
// versión) y que sigue en el disco tal cual (mismo tamaño y fecha que cuando terminó).
func (m *Manager) olderCopy(app *AppEntry, dl *Download, key string) (FileRecord, string, bool) {
	rec, ok := m.st.Get(key)
	if !ok || rec.Size <= 0 {
		return FileRecord{}, "", false
	}
	if versionOlder(app.Version, rec.Version) && !slices.Contains(app.Withdrawn, rec.Version) {
		return FileRecord{}, "", false // lo que hay en el disco es más nuevo que lo que trae este catálogo
	}
	intact := func(path string) bool {
		fi, err := os.Stat(path)
		return err == nil && fi.Mode().IsRegular() && fi.Size() == rec.Size && fi.ModTime().UnixNano() == rec.ModNano
	}
	if rec.Path != "" {
		if intact(rec.Path) {
			return rec, rec.Path, true
		}
		return FileRecord{}, "", false
	}
	// Registro de la versión 2026.12.13 de OpenHub, que no anotaba dónde quedaba el archivo:
	// se lo busca en la carpeta de la app por tamaño y fecha.
	dir := m.appDir(app)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return FileRecord{}, "", false
	}
	for _, e := range entries {
		if !e.IsDir() && intact(filepath.Join(dir, e.Name())) {
			return rec, filepath.Join(dir, e.Name()), true
		}
	}
	return FileRecord{}, "", false
}

// Status junta lo que pasa ahora (descarga en curso) con lo que hay en disco.
func (m *Manager) Status(app *AppEntry, dl *Download) Progress {
	key := dlKey(app.ID, dl.ID)
	m.mu.Lock()
	j := m.jobs[key]
	errMsg := m.errs[key]
	m.mu.Unlock()
	if j != nil {
		return j.snapshot()
	}
	dir := m.appDir(app)
	final := filepath.Join(dir, dl.Filename)
	if p, ok := m.currentFile(app, dl, key, final); ok {
		return p
	}
	var have int64
	for _, it := range dl.Items() {
		dest := filepath.Join(dir, it.Name)
		if len(dl.Parts) > 0 && fileSize(dest) == it.Size {
			have += it.Size
		} else {
			have += m.partialBytes(dest+".part", it)
		}
	}
	p := Progress{Phase: "idle", Total: dl.Size, Received: have}
	if have > 0 {
		p.Phase = "partial"
	}
	if old, oldPath, ok := m.olderCopy(app, dl, key); ok {
		p.Update, p.OldVersion, p.OldPath = true, old.Version, oldPath
	}
	if errMsg != "" {
		p.Phase, p.Error = "error", errMsg
	}
	return p
}

// Start arranca (o retoma) una descarga. Es idempotente.
func (m *Manager) Start(appID, dlID string) error {
	app, dl := m.Catalog().Find(appID, dlID)
	if app == nil {
		return userError("Esa descarga no existe en el catálogo.")
	}
	key := dlKey(appID, dlID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rootCtx.Err() != nil {
		return userError("OpenHub se está cerrando.")
	}
	if _, ok := m.jobs[key]; ok {
		return nil
	}
	if len(m.jobs) >= maxConcurrent {
		return userError("Ya hay " + strconv.Itoa(maxConcurrent) + " descargas en curso. Esperá a que termine alguna.")
	}
	dir := m.appDir(app)
	final := filepath.Join(dir, dl.Filename)
	if _, ok := m.currentFile(app, dl, key, final); ok {
		return userError("Ese archivo ya está descargado.")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return userError("No pude crear la carpeta de descargas. Elegí otra en Configuración.")
	}
	delete(m.errs, key)
	ctx, cancel := context.WithCancel(m.rootCtx)
	j := &job{key: key, app: app, dl: dl, cancel: cancel, started: time.Now(), phase: "downloading"}
	m.jobs[key] = j
	m.wg.Add(1)
	go m.runJob(ctx, j)
	return nil
}

// Pause corta la descarga y deja lo bajado para retomarla.
func (m *Manager) Pause(appID, dlID string) {
	m.mu.Lock()
	j := m.jobs[dlKey(appID, dlID)]
	m.mu.Unlock()
	if j != nil {
		j.cancel()
	}
}

// Shutdown cancela todo y espera (un rato) a que se cierren los archivos.
func (m *Manager) Shutdown() {
	m.rootCancel()
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		logf("cierre: había descargas que no terminaron de cerrarse")
	}
}

func (m *Manager) runJob(ctx context.Context, j *job) {
	defer m.wg.Done()
	err := m.run(ctx, j)
	stopped := ctx.Err() != nil // la persona pausó o se está cerrando OpenHub
	m.st.PrunePartials()
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.jobs, j.key)
	j.cancel()
	if err != nil && !stopped {
		logf("descarga %s: %v", j.key, err)
		m.errs[j.key] = friendly(err)
	} else if err != nil {
		logf("descarga %s pausada (%v)", j.key, err)
	} else {
		logf("descarga %s terminada", j.key)
	}
}

// ------------------------------------------------------------------ la descarga en sí

func (m *Manager) run(ctx context.Context, j *job) error {
	app, dl := j.app, j.dl
	dir := m.appDir(app)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	final := filepath.Join(dir, dl.Filename)
	items := dl.Items()
	multi := len(dl.Parts) > 0

	var have0 int64
	for _, it := range items {
		dest := filepath.Join(dir, it.Name)
		if multi && fileSize(dest) == it.Size {
			have0 += it.Size
		} else {
			have0 += m.partialBytes(dest+".part", it)
		}
	}
	j.received.Store(have0)
	logf("descarga %s: %d pieza(s), %d bytes ya en disco", j.key, len(items), have0)

	for i, it := range items {
		j.setPart(i)
		dest := filepath.Join(dir, it.Name)
		if multi && fileSize(dest) == it.Size {
			continue
		}
		target := dest
		if !multi {
			target = final
		}
		if err := m.fetchItem(ctx, j, it, target); err != nil {
			return err
		}
		if multi {
			if err := renameRetry(target+".part", dest); err != nil {
				return fmt.Errorf("no pude cerrar la parte %d: %w", i+1, err)
			}
		}
	}

	// Archivo terminado en disco: unir (si hace falta), calcular SHA-256 y comprobar.
	var tmp, sum string
	var err error
	if multi {
		j.setPhase("joining")
		tmp = final + ".joining"
		sum, err = joinParts(ctx, j, dir, tmp, items)
	} else {
		j.setPhase("verifying")
		tmp = final + ".part"
		j.phaseDone.Store(0)
		j.phaseTotal.Store(dl.Size)
		sum, err = hashFile(ctx, tmp, &j.phaseDone)
	}
	if err != nil {
		if ctx.Err() != nil {
			if multi {
				_ = os.Remove(tmp)
			}
			return ctx.Err()
		}
		return err
	}
	if err := checkFile(dl, tmp, sum); err != nil {
		logf("verificación de %s falló: %v", j.key, err)
		_ = removeRetry(tmp)
		if multi {
			for _, it := range items {
				_ = removeRetry(filepath.Join(dir, it.Name))
			}
		}
		return err
	}
	// ¿Esta descarga reemplaza a una copia anterior (otra versión que OpenHub bajó antes)?
	// Se mira antes de pisar nada: si tiene el mismo nombre, el renombrado la reemplaza.
	old, oldPath, hadOld := m.olderCopy(app, dl, j.key)
	if err := renameRetry(tmp, final); err != nil {
		return fmt.Errorf("no pude guardar el archivo final: %w", err)
	}
	markFromInternet(final)
	if multi {
		for _, it := range items {
			_ = removeRetry(filepath.Join(dir, it.Name))
		}
	}
	fi, err := os.Stat(final)
	if err != nil {
		return err
	}
	rec := FileRecord{
		SHA256: sum, Size: fi.Size(), ModNano: fi.ModTime().UnixNano(), Verified: "none",
		Version: app.Version, At: time.Now().Format(time.RFC3339), Path: final,
	}
	if dl.SHA256 != "" {
		rec.Verified = "published"
	}
	if hadOld {
		rec.Replaced = m.retireOlderCopy(dl, dir, final, old, oldPath)
	}
	if err := m.st.Put(j.key, rec); err != nil {
		logf("no pude guardar el estado: %v", err)
	}
	return nil
}

// retireOlderCopy se ocupa de la copia anterior una vez que la nueva está lista y verificada.
// Sólo borra instaladores (se usan una vez), que estén en la carpeta de la app y sigan intactos;
// todo lo demás (programas, paquetes, código fuente) se deja donde está y se avisa dónde.
func (m *Manager) retireOlderCopy(dl *Download, dir, final string, old FileRecord, oldPath string) *Replaced {
	r := &Replaced{Version: old.Version}
	if samePath(oldPath, final) {
		return r // el archivo nuevo ya pisó al viejo en el mismo lugar
	}
	r.Path = oldPath
	if dl.Kind == "installer" && samePath(filepath.Dir(oldPath), dir) {
		if err := removeRetry(oldPath); err != nil {
			logf("no pude borrar el instalador anterior %s: %v", oldPath, err)
		} else {
			r.Deleted = true
			logf("borré el instalador anterior %s", oldPath)
		}
	}
	return r
}

// checkFile hace las comprobaciones de integridad sobre el archivo ya completo.
func checkFile(dl *Download, path, sum string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.Size() != dl.Size {
		return permanent("El archivo que bajó tiene otro tamaño del esperado (%s en vez de %s). Puede que se haya publicado una versión nueva: hace falta una versión nueva de OpenHub.", humanSize(fi.Size()), humanSize(dl.Size))
	}
	if dl.OS == "windows" && (dl.Kind == "installer" || dl.Kind == "program") {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		var hdr [2]byte
		_, rerr := io.ReadFull(f, hdr[:])
		f.Close()
		if rerr != nil || hdr[0] != 'M' || hdr[1] != 'Z' {
			return permanent("El archivo que bajó no es un programa de Windows (puede ser una página de error de Drive). No lo guardé.")
		}
	}
	if dl.SHA256 != "" && !strings.EqualFold(sum, dl.SHA256) {
		return permanent("La huella SHA-256 no coincide con la publicada por el autor: el archivo llegó dañado o fue cambiado. Lo borré; probá de nuevo.")
	}
	return nil
}

func humanSize(n int64) string {
	const mb = 1024 * 1024
	return strconv.FormatFloat(float64(n)/mb, 'f', 1, 64) + " MB"
}

// fetchItem baja una pieza (archivo entero o una parte) a dest+".part", con reintentos que
// retoman donde quedó el intento anterior.
func (m *Manager) fetchItem(ctx context.Context, j *job, it item, dest string) error {
	part := dest + ".part"
	if fileSize(part) > 0 && m.partialBytes(part, it) == 0 {
		// El temporal no es de este archivo de Drive (otra versión, o no sé de cuál): no sirve y
		// mezclarlo con lo nuevo daría un archivo roto. Se empieza de cero.
		logf("descarto el temporal %s: no corresponde a este archivo", filepath.Base(part))
		if err := removeRetry(part); err != nil {
			return err
		}
	}
	if err := m.st.SetPartial(part, partTag(it)); err != nil {
		logf("no pude anotar el temporal %s: %v", filepath.Base(part), err)
	}
	for attempt := 1; ; attempt++ {
		have := fileSize(part)
		if have == it.Size {
			return nil
		}
		err := m.fetchOnce(ctx, j, it, part, have)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		logf("pieza %s, intento %d: %v", it.Name, attempt, err)
		if isPermanent(err) || isDiskFull(err) || attempt >= maxAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * retryBackoff):
		}
	}
}

type stallReader struct {
	r     io.Reader
	timer *time.Timer
}

func (s *stallReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 {
		s.timer.Reset(stallTimeout)
	}
	return n, err
}

func (m *Manager) get(ctx context.Context, u string, from int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Encoding", "identity") // sin gzip: el largo y los rangos tienen que ser los del archivo
	if from > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(from, 10)+"-")
	}
	return m.client.Do(req)
}

func isHTML(r *http.Response) bool {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	return strings.HasPrefix(ct, "text/html")
}

var reContentRange = regexp.MustCompile(`^bytes (\d+)-(\d+)/(\d+|\*)$`)

func parseContentRange(h string) (start, total int64, ok bool) {
	m := reContentRange.FindStringSubmatch(strings.TrimSpace(h))
	if m == nil {
		return 0, 0, false
	}
	start, _ = strconv.ParseInt(m[1], 10, 64)
	if m[3] != "*" {
		total, _ = strconv.ParseInt(m[3], 10, 64)
	}
	return start, total, true
}

func (m *Manager) fetchOnce(parent context.Context, j *job, it item, part string, have int64) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var stalled atomic.Bool
	timer := time.AfterFunc(stallTimeout, func() { stalled.Store(true); cancel() })
	defer timer.Stop()
	wrap := func(err error) error {
		if stalled.Load() && parent.Err() == nil {
			return errStall
		}
		return err
	}

	u := m.itemURL(it)
	src, statusErr := "Google Drive", httpStatusError
	if it.URL != "" {
		src, statusErr = "GitHub", httpStatusErrorGH
	}
	var resp *http.Response
	for hop := 0; ; hop++ {
		if hop > 3 {
			return errHTML
		}
		r, err := m.get(ctx, u, have)
		if err != nil {
			return wrap(err)
		}
		timer.Reset(stallTimeout)
		if !isHTML(r) {
			resp = r
			break
		}
		if it.URL != "" { // GitHub nunca pregunta nada: una página en vez del archivo es un error
			r.Body.Close()
			if r.StatusCode >= 400 {
				return statusErr(r.StatusCode)
			}
			return permanent("GitHub devolvió una página en lugar del archivo y no pude seguir. Probá de nuevo en un rato.")
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		r.Body.Close()
		next, perr := parseInterstitial(body, r.Request.URL, m.baseHost)
		if perr == nil {
			u = next
			continue
		}
		if perr == errQuota || perr == errPriv {
			return perr
		}
		if r.StatusCode >= 400 {
			return statusErr(r.StatusCode)
		}
		return perr
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		if have > 0 { // el servidor ignoró el pedido de rango: se empieza de cero
			j.received.Add(-have)
			have = 0
			if err := os.Truncate(part, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if cl := resp.ContentLength; cl >= 0 && cl != it.Size {
			return permanent("El archivo que ofrece %s tiene otro tamaño del esperado (%s en vez de %s). Puede que se haya publicado una versión nueva: probá de nuevo más tarde o actualizá OpenHub.", src, humanSize(cl), humanSize(it.Size))
		}
	case http.StatusPartialContent:
		start, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if !ok || start != have || (total > 0 && total != it.Size) {
			return permanent("%s respondió algo inesperado al retomar la descarga. Probá de nuevo.", src)
		}
	case http.StatusRequestedRangeNotSatisfiable:
		_ = os.Remove(part)
		j.received.Add(-have)
		return errors.New("el servidor no aceptó retomar; se empieza de cero")
	default:
		return statusErr(resp.StatusCode)
	}

	f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Truncate(have); err != nil {
		return err
	}
	if _, err := f.Seek(have, io.SeekStart); err != nil {
		return err
	}
	want := it.Size - have
	body := &stallReader{r: io.LimitReader(resp.Body, want+1), timer: timer}
	buf := make([]byte, 256<<10)
	var written int64
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			written += int64(n)
			j.received.Add(int64(n))
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return wrap(rerr)
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	switch {
	case written > want:
		_ = os.Remove(part)
		j.received.Add(-(have + written))
		return permanent("El archivo que ofrece %s es más grande de lo esperado. Puede que se haya publicado una versión nueva: probá de nuevo más tarde o actualizá OpenHub.", src)
	case written < want:
		return fmt.Errorf("la descarga se cortó (llegaron %d de %d bytes)", have+written, it.Size)
	}
	return nil
}

var (
	reDLForm   = regexp.MustCompile(`(?is)<form\b[^>]*\bid="download-form"[^>]*>(.*?)</form>`)
	reFormTag  = regexp.MustCompile(`(?is)<form\b[^>]*\bid="download-form"[^>]*>`)
	reAttr     = regexp.MustCompile(`(?is)\b([a-zA-Z_:][-a-zA-Z0-9_:.]*)\s*=\s*"([^"]*)"`)
	reInputTag = regexp.MustCompile(`(?is)<input\b[^>]*>`)
)

// parseInterstitial entiende la página con la que Drive pregunta "¿descargar igual?"
// (archivos grandes que no puede revisar) y arma la URL real. Si en cambio es la página de
// "demasiadas descargas" o de "iniciá sesión", devuelve el error que corresponde.
func parseInterstitial(body []byte, cur *url.URL, baseHost string) (string, error) {
	s := string(body)
	fm := reDLForm.FindStringSubmatch(s)
	if fm == nil {
		low := strings.ToLower(s)
		for _, mk := range []string{"quota exceeded", "too many users have viewed or downloaded", "download quota", "demasiados usuarios", "cuota de descarga", "se superó la cuota", "se ha superado la cuota"} {
			if strings.Contains(low, mk) {
				return "", errQuota
			}
		}
		if strings.Contains(low, "accounts.google.com") && (strings.Contains(low, "servicelogin") || strings.Contains(low, "signin")) {
			return "", errPriv
		}
		return "", errHTML
	}
	action := ""
	for _, a := range reAttr.FindAllStringSubmatch(reFormTag.FindString(s), -1) {
		if strings.EqualFold(a[1], "action") {
			action = html.UnescapeString(a[2])
		}
	}
	if action == "" {
		return "", errHTML
	}
	au, err := cur.Parse(action)
	if err != nil || !allowedHost(au, baseHost) {
		return "", errHTML
	}
	q := au.Query()
	for _, in := range reInputTag.FindAllString(fm[1], -1) {
		attrs := map[string]string{}
		for _, a := range reAttr.FindAllStringSubmatch(in, -1) {
			attrs[strings.ToLower(a[1])] = html.UnescapeString(a[2])
		}
		if strings.EqualFold(attrs["type"], "hidden") && attrs["name"] != "" {
			q.Set(attrs["name"], attrs["value"])
		}
	}
	au.RawQuery = q.Encode()
	return au.String(), nil
}

// ------------------------------------------------------------------ unir y verificar

func joinParts(ctx context.Context, j *job, dir, tmp string, items []item) (string, error) {
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	var total int64
	for _, it := range items {
		total += it.Size
	}
	j.phaseDone.Store(0)
	j.phaseTotal.Store(total)
	h := sha256.New()
	w := io.MultiWriter(out, h)
	buf := make([]byte, 1<<20)
	fail := func(err error) (string, error) {
		out.Close()
		_ = os.Remove(tmp)
		return "", err
	}
	for _, it := range items {
		in, err := os.Open(filepath.Join(dir, it.Name))
		if err != nil {
			return fail(err)
		}
		for {
			if ctx.Err() != nil {
				in.Close()
				return fail(ctx.Err())
			}
			n, rerr := in.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					in.Close()
					return fail(werr)
				}
				j.phaseDone.Add(int64(n))
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				in.Close()
				return fail(rerr)
			}
		}
		in.Close()
	}
	if err := out.Sync(); err != nil {
		return fail(err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashFile(ctx context.Context, path string, progress *atomic.Int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			if progress != nil {
				progress.Add(int64(n))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FileToOpen devuelve la ruta del archivo listo para abrir, después de comprobar (otra vez)
// que sigue siendo el que se descargó y verificó.
func (m *Manager) FileToOpen(appID, dlID string) (string, error) {
	app, dl := m.Catalog().Find(appID, dlID)
	if app == nil {
		return "", userError("Esa descarga no existe en el catálogo.")
	}
	if dl.Kind != "installer" && dl.Kind != "program" {
		return "", userError("Este tipo de archivo no se abre desde OpenHub. Usá «Mostrar en carpeta».")
	}
	key := dlKey(appID, dlID)
	m.mu.Lock()
	_, busy := m.jobs[key]
	m.mu.Unlock()
	if busy {
		return "", userError("La descarga todavía no terminó.")
	}
	final := filepath.Join(m.appDir(app), dl.Filename)
	fi, err := os.Stat(final)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != dl.Size {
		return "", userError("No encuentro el archivo descargado. Volvé a descargarlo.")
	}
	rec, ok := m.st.Get(key)
	// El tamaño y la fecha se pueden falsificar, así que antes de ejecutar se vuelve a calcular la
	// huella del archivo entero: contra la publicada o, si no hay, contra la que se anotó al bajarlo.
	want := dl.SHA256
	if want == "" {
		if !ok || rec.SHA256 == "" || rec.Size != fi.Size() {
			return "", userError("No tengo cómo comprobar este archivo, así que por seguridad no lo abro. Usá «Mostrar en carpeta», borralo y descargalo de nuevo.")
		}
		want = rec.SHA256
	}
	ctx, cancel := context.WithTimeout(m.rootCtx, 2*time.Minute)
	defer cancel()
	sum, err := hashFile(ctx, final, nil)
	if err != nil {
		return "", userError("No pude comprobar el archivo antes de abrirlo.")
	}
	if !strings.EqualFold(sum, want) {
		if dl.SHA256 == "" {
			return "", userError("Este archivo cambió después de descargarse y no tengo una huella publicada para comprobarlo, así que por seguridad no lo abro. Usá «Mostrar en carpeta», borralo y descargalo de nuevo.")
		}
		return "", userError("El archivo no coincide con la huella SHA-256 publicada por el autor, así que no lo abro. Usá «Mostrar en carpeta», borralo y descargalo de nuevo.")
	}
	unchanged := ok && rec.Size == fi.Size() && rec.ModNano == fi.ModTime().UnixNano()
	if dl.SHA256 != "" && (!unchanged || !strings.EqualFold(rec.SHA256, sum)) {
		nr := FileRecord{SHA256: sum, Size: fi.Size(), ModNano: fi.ModTime().UnixNano(), Verified: "published", Version: app.Version, At: time.Now().Format(time.RFC3339), Path: final}
		if unchanged {
			nr.Replaced = rec.Replaced
		}
		_ = m.st.Put(key, nr)
	}
	if dl.Kind == "installer" && dl.OS == "windows" {
		if name := strayDLL(filepath.Dir(final)); name != "" {
			return "", userError("En la carpeta de este instalador hay un archivo «" + name + "» que OpenHub no bajó. Un instalador puede cargarlo sin avisar, así que no lo abro. Usá «Mostrar en carpeta», borrá ese archivo y probá de nuevo.")
		}
	}
	return final, nil
}

// strayDLL devuelve el nombre de una biblioteca (.dll) que haya junto al instalador: Windows la
// cargaría antes que la del sistema, y OpenHub nunca baja ninguna.
func strayDLL(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if strings.EqualFold(filepath.Ext(e.Name()), ".dll") {
			return e.Name()
		}
	}
	return ""
}

// PathToReveal devuelve el archivo (si existe) o la carpeta de la app.
func (m *Manager) PathToReveal(appID, dlID string) (string, error) {
	app, dl := m.Catalog().Find(appID, dlID)
	if app == nil {
		return "", userError("Esa descarga no existe en el catálogo.")
	}
	dir := m.appDir(app)
	final := filepath.Join(dir, dl.Filename)
	if fileSize(final) > 0 {
		return final, nil
	}
	if _, err := os.Stat(dir); err != nil {
		return "", userError("Todavía no hay nada descargado de esta app.")
	}
	return dir, nil
}

func logf(format string, a ...any) { log.Printf(format, a...) }
