package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"openhub/internal/catalog"
	"openhub/internal/hubcfg"
)

// La lista online: OpenHub viene con un catálogo adentro (internal/seed/catalog.json). Si el programa fue armado
// con una configuración (dirección de la lista y llaves de confianza, ver internal/hubcfg), además
// baja una lista firmada por el Publicador, comprueba la firma, y si es más nueva reemplaza el
// catálogo. Si algo falla (sin internet, firma mala, lista vieja) sigue con lo último que sirvió.

var (
	remoteInterval = 30 * time.Minute
	remoteTimeout  = 20 * time.Second
	remoteFirst    = 800 * time.Millisecond // primera consulta, poco después de abrir
	remoteMinKick  = 10 * time.Second       // entre consultas pedidas a mano
)

// Modo repositorio: cuando OpenHub lo compila GitHub (ver .github/workflows) lleva anotada la
// dirección de la lista de su propio repositorio. Esa lista no viene firmada: se confía en quien
// puede escribir en el repositorio (los mismos que ya controlan el programa que se descarga), y por
// eso se le permite menos que a la firmada (ver checkRepoList).

// RemoteStatus es lo que ve la persona sobre la lista online.
type RemoteStatus struct {
	Enabled bool   `json:"enabled"`
	Signed  bool   `json:"signed"`            // la lista viene firmada (Publicador)
	OK      bool   `json:"ok"`                // la última consulta salió bien
	Source  string `json:"source"`            // online | guardada | incluida
	Seq     int64  `json:"seq"`               // número de la lista en uso (0 = la que viene con el programa)
	Checked string `json:"checked,omitempty"` // última consulta (RFC 3339)
	Error   string `json:"error,omitempty"`
	KeyID   string `json:"keyId,omitempty"`
}

type remoteCache struct {
	Envelope string `json:"envelope"` // la lista tal cual se bajó: se vuelve a verificar al leerla
	Saved    string `json:"saved"`
	Base     string `json:"base,omitempty"` // modo repositorio: con qué lista de fábrica se guardó
}

type remoteList struct {
	cfg       *hubcfg.Config
	mgr       *Manager
	embedded  *Catalog
	cachePath string
	client    *http.Client
	checkURL  func(string) error
	repo      bool   // modo repositorio (lista sin firma)
	base      string // huella de la lista de fábrica
	lastRaw   []byte // modo repositorio: la lista aplicada

	mu       sync.Mutex
	status   RemoteStatus
	seq      int64
	etag     string
	lastKick time.Time
	kick     chan struct{}
}

func newRemoteList(cfg *hubcfg.Config, mgr *Manager, embedded *Catalog, dataDir string, extraHost string) *remoteList {
	r := &remoteList{
		cfg: cfg, mgr: mgr, embedded: embedded,
		cachePath: dataDir + string(os.PathSeparator) + "lista-online.json",
		checkURL:  listURLCheck,
		kick:      make(chan struct{}, 1),
		status:    RemoteStatus{Enabled: true, Signed: true, OK: false, Source: "incluida"},
	}
	r.client = &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
			MaxIdleConns:          2,
			IdleConnTimeout:       20 * time.Second,
			ForceAttemptHTTP2:     true,
		},
		Timeout: remoteTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("demasiadas redirecciones")
			}
			if !allowedHost(req.URL, extraHost) {
				return fmt.Errorf("la lista online redirigió a un sitio no permitido (%s)", req.URL.Host)
			}
			return nil
		},
	}
	return r
}

func newRepoList(listURL string, mgr *Manager, embedded *Catalog, embeddedRaw []byte, dataDir, extraHost string) *remoteList {
	r := newRemoteList(&hubcfg.Config{ListURL: listURL}, mgr, embedded, dataDir, extraHost)
	r.repo = true
	sum := sha256.Sum256(embeddedRaw)
	r.base = hex.EncodeToString(sum[:])
	r.status.Signed = false
	r.lastRaw = bytes.TrimSpace(embeddedRaw)
	return r
}

// repoOwner saca el usuario de https://raw.githubusercontent.com/<usuario>/<repo>/...
func repoOwner(listURL string) string {
	u, err := url.Parse(listURL)
	if err != nil {
		return ""
	}
	owner, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	return owner
}

// checkRepoList lee una lista sin firma y le aplica sus límites: pasa las validaciones de
// siempre, los enlaces de GitHub tienen que ser del mismo usuario y traer huella, y nunca puede
// ofrecer un OpenHub nuevo (eso ejecutaría un programa sin que nadie lo haya firmado).
func checkRepoList(raw []byte, listURL string) (*Catalog, error) {
	c, err := catalog.Parse(raw)
	if err != nil {
		return nil, err
	}
	prefix := "https://github.com/" + repoOwner(listURL) + "/"
	for i := range c.Apps {
		for _, d := range c.Apps[i].Downloads {
			if d.URL == "" {
				continue
			}
			if d.SHA256 == "" || len(d.URL) < len(prefix) || !strings.EqualFold(d.URL[:len(prefix)], prefix) {
				return nil, fmt.Errorf("%s/%s: el enlace tiene que ser de tu GitHub y traer huella SHA-256", c.Apps[i].ID, d.ID)
			}
		}
	}
	c.Hub = nil
	return c, nil
}

func (r *remoteList) acceptRepo(raw []byte, source string) (bool, error) {
	c, err := checkRepoList(raw, r.cfg.ListURL)
	if err != nil {
		return false, fmt.Errorf("%w: %v", errBadList, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if bytes.Equal(bytes.TrimSpace(raw), r.lastRaw) {
		return false, nil
	}
	r.lastRaw = bytes.Clone(bytes.TrimSpace(raw))
	r.mgr.SetCatalog(c)
	r.status.Source = source
	logf("lista del repositorio aplicada (%s, %d apps)", source, len(c.Apps))
	return true, nil
}

// Status devuelve el estado actual de la lista online.
func (r *remoteList) Status() RemoteStatus {
	if r == nil {
		return RemoteStatus{Source: "incluida"}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

// accept verifica una lista y, si sirve y es más nueva que la que se usa, la aplica.
// Devuelve si cambió el catálogo en uso.
func (r *remoteList) accept(raw []byte, source string) (bool, error) {
	if r.repo {
		return r.acceptRepo(raw, source)
	}
	p, keyID, err := catalog.Open(raw, r.cfg.Keys)
	if err != nil {
		return false, err
	}
	r.mu.Lock()
	cur := r.seq
	r.mu.Unlock()
	min := r.cfg.MinSeq
	if cur > min {
		min = cur
	}
	if p.Seq < min {
		return false, errStaleList
	}
	if err := p.Catalog.ValidateRemote(r.embedded); err != nil {
		return false, fmt.Errorf("%w: %v", errBadList, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.KeyID = keyID
	if p.Seq == r.seq {
		return false, nil
	}
	cat := p.Catalog
	r.mgr.SetCatalog(&cat)
	r.seq = p.Seq
	r.status.Seq = p.Seq
	r.status.Source = source
	logf("lista online número %d aplicada (%s, %d apps)", p.Seq, source, len(cat.Apps))
	return true, nil
}

var (
	errStaleList = errors.New("la lista online es más vieja que la que ya uso")
	errBadList   = errors.New("la lista online tiene datos que no puedo usar")
)

// LoadCache aplica la última lista buena guardada (sin internet), si la hay y sigue siendo válida.
func (r *remoteList) LoadCache() {
	b, err := os.ReadFile(r.cachePath)
	if err != nil {
		return
	}
	var c remoteCache
	if json.Unmarshal(b, &c) != nil {
		return
	}
	if r.repo && c.Base != r.base {
		return // se guardó con otra versión del programa: la de adentro puede ser más nueva
	}
	if _, err := r.accept([]byte(c.Envelope), "guardada"); err != nil {
		logf("la lista guardada no sirve (%v); la descarto", err)
		_ = os.Remove(r.cachePath)
	}
}

func (r *remoteList) saveCache(raw []byte) {
	b, _ := json.Marshal(remoteCache{Envelope: string(raw), Saved: time.Now().Format(time.RFC3339), Base: r.base})
	if err := writeFileAtomic(r.cachePath, b); err != nil {
		logf("no pude guardar la lista online: %v", err)
	}
}

func (r *remoteList) setResult(ok bool, msg string) {
	r.mu.Lock()
	r.status.OK = ok
	r.status.Error = msg
	r.status.Checked = time.Now().Format(time.RFC3339)
	r.mu.Unlock()
}

// Refresh consulta la lista online una vez.
func (r *remoteList) Refresh(ctx context.Context) error {
	if err := r.checkURL(r.cfg.ListURL); err != nil {
		r.setResult(false, "La dirección de la lista online no es válida.")
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.cfg.ListURL, nil)
	if err != nil {
		r.setResult(false, "La dirección de la lista online no es válida.")
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Cache-Control", "no-cache")
	r.mu.Lock()
	etag := r.etag
	r.mu.Unlock()
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		logf("lista online: %v", err)
		r.setResult(false, "No pude consultar la lista de apps online. Sigo con la última que tenía.")
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotModified:
		r.setResult(true, "")
		return nil
	case resp.StatusCode != http.StatusOK:
		logf("lista online: respondió %d", resp.StatusCode)
		r.setResult(false, "No pude consultar la lista de apps online. Sigo con la última que tenía.")
		return fmt.Errorf("respondió %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, catalog.MaxListBytes+1))
	if err != nil {
		r.setResult(false, "No pude consultar la lista de apps online. Sigo con la última que tenía.")
		return err
	}
	if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '{' {
		logf("lista online: no es una lista (empieza con %.20q)", string(t))
		r.setResult(false, "La dirección de la lista online devolvió algo que no es una lista. Sigo con la última que tenía.")
		return catalog.ErrFormat
	}
	changed, err := r.accept(raw, "online")
	switch {
	case errors.Is(err, errStaleList):
		// Pasa cuando el sitio todavía sirve la copia anterior (tarda unos minutos en actualizar). No es un error.
		logf("lista online: todavía sirve una lista más vieja que la que uso")
		r.setResult(true, "")
		return nil
	case errors.Is(err, catalog.ErrBadSignature), errors.Is(err, catalog.ErrUnknownKey):
		logf("lista online RECHAZADA: %v", err)
		r.setResult(false, "La lista de apps online no tiene una firma válida, así que la ignoré y sigo con la anterior.")
		return err
	case err != nil:
		logf("lista online RECHAZADA: %v", err)
		r.setResult(false, "La lista de apps online tiene datos que no puedo usar, así que la ignoré y sigo con la anterior.")
		return err
	}
	r.mu.Lock()
	r.etag = resp.Header.Get("ETag")
	r.mu.Unlock()
	if changed {
		r.saveCache(raw)
	}
	r.setResult(true, "")
	return nil
}

// Kick pide una consulta ahora (si pasó un rato desde la última pedida a mano).
func (r *remoteList) Kick() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if time.Since(r.lastKick) < remoteMinKick {
		r.mu.Unlock()
		return
	}
	r.lastKick = time.Now()
	r.mu.Unlock()
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

// Run consulta la lista poco después de abrir y después cada tanto, hasta que se cierre el programa.
func (r *remoteList) Run(ctx context.Context) {
	t := time.NewTimer(remoteFirst)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-r.kick:
			if !t.Stop() {
				select {
				case <-t.C:
				default:
				}
			}
		}
		rctx, cancel := context.WithTimeout(ctx, remoteTimeout)
		_ = r.Refresh(rctx)
		cancel()
		t.Reset(remoteInterval)
	}
}
