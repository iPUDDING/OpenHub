// Package mockgh es un GitHub de mentira para probar el Publicador y OpenHub sin tocar internet:
// la API de releases y de contenidos, la subida de archivos, la descarga pública con redirección
// y la dirección "raw" de la lista. Sólo lo usan las pruebas y tools/mockgithub.
package mockgh

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type asset struct {
	id      int64
	name    string
	data    []byte
	state   string
	release string
	count   int64
}

type release struct {
	id     int64
	tag    string
	name   string
	body   string
	assets []*asset
}

type file struct {
	content []byte
	sha     string
}

// Server es el GitHub simulado.
type Server struct {
	Owner, Repo string
	Token       string

	mu       sync.Mutex
	Private  bool
	ReadOnly bool // el token no puede escribir
	NoDigest bool // las assets no traen "digest"
	// FailUploads: cuántos intentos de subida se cortan a la mitad (error 500)
	FailUploads int
	// StaleLists: cuántos pedidos a la lista pública devuelven la versión anterior
	StaleLists int
	// FailPuts: cuántos PUT de contenidos fallan con error 500
	FailPuts int
	// StallUploads: cuántas subidas se quedan colgadas (lee un poco y deja de leer)
	StallUploads int
	// Throttle: bytes por segundo a los que se lee una subida (0 = sin límite); sirve para ver el avance
	Throttle int

	nextID   int64
	releases map[string]*release
	assets   map[int64]*asset
	files    map[string]*file
	prevList []byte
	log      []string
}

// New crea el repositorio simulado con un README (como pide la guía).
func New(owner, repo, token string) *Server {
	s := &Server{Owner: owner, Repo: repo, Token: token, nextID: 1000,
		releases: map[string]*release{}, assets: map[int64]*asset{}, files: map[string]*file{}}
	s.files["README.md"] = &file{content: []byte("# " + repo + "\n"), sha: shaOf([]byte("# " + repo + "\n"))}
	return s
}

func shaOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:20])
}

// Set cambia opciones de la simulación de forma segura.
func (s *Server) Set(f func(s *Server)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

// DeleteAssetByName borra un archivo de una release (para simular que alguien lo quitó).
func (s *Server) DeleteAssetByName(tag, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.releases[tag]; r != nil {
		for i, a := range r.assets {
			if a.name == name {
				r.assets = append(r.assets[:i], r.assets[i+1:]...)
				delete(s.assets, a.id)
				return
			}
		}
	}
}

// Requests devuelve el registro de pedidos ("MÉTODO /ruta").
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.log...)
}

// Count cuenta los pedidos cuyo registro contiene el texto.
func (s *Server) Count(sub string) int {
	n := 0
	for _, l := range s.Requests() {
		if strings.Contains(l, sub) {
			n++
		}
	}
	return n
}

// File devuelve el contenido de un archivo del repositorio.
func (s *Server) File(path string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[path]
	if f == nil {
		return nil, false
	}
	return append([]byte{}, f.content...), true
}

// SetFile pone un archivo en el repositorio (para preparar una prueba).
func (s *Server) SetFile(path string, b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[path] = &file{content: append([]byte{}, b...), sha: shaOf(b)}
}

// AssetData devuelve el contenido de un archivo de una release.
func (s *Server) AssetData(tag, name string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.releases[tag]; r != nil {
		for _, a := range r.assets {
			if a.name == name {
				return append([]byte{}, a.data...), true
			}
		}
	}
	return nil, false
}

// Tags devuelve los tags de las releases creadas.
func (s *Server) Tags() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for t := range s.releases {
		out = append(out, t)
	}
	return out
}

// Handler arma el servidor HTTP.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	api := "/repos/{owner}/{repo}"
	mux.HandleFunc("GET "+api, s.auth(s.getRepo))
	mux.HandleFunc("GET "+api+"/releases/tags/{tag}", s.auth(s.getRelease))
	mux.HandleFunc("GET "+api+"/releases", s.auth(s.listReleases))
	mux.HandleFunc("POST "+api+"/releases", s.auth(s.createRelease))
	mux.HandleFunc("DELETE "+api+"/releases/assets/{id}", s.auth(s.deleteAsset))
	mux.HandleFunc("POST /uploads"+api+"/releases/{id}/assets", s.auth(s.upload))
	mux.HandleFunc("GET "+api+"/contents/{path...}", s.auth(s.getContents))
	mux.HandleFunc("PUT "+api+"/contents/{path...}", s.auth(s.putContents))
	mux.HandleFunc("GET /{owner}/{repo}/releases/download/{tag}/{name}", s.download)
	mux.HandleFunc("GET /cdn/{id}/{name}", s.cdn)
	mux.HandleFunc("GET /{owner}/{repo}/HEAD/lista.json", s.raw)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.log = append(s.log, r.Method+" "+r.URL.Path)
		s.mu.Unlock()
		mux.ServeHTTP(w, r)
	})
}

func jsonOut(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func ghErr(w http.ResponseWriter, code int, msg string) {
	jsonOut(w, code, map[string]string{"message": msg})
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+s.Token {
			ghErr(w, 401, "Bad credentials")
			return
		}
		if r.PathValue("owner") != s.Owner || r.PathValue("repo") != s.Repo {
			ghErr(w, 404, "Not Found")
			return
		}
		s.mu.Lock()
		ro := s.ReadOnly
		s.mu.Unlock()
		if ro && r.Method != http.MethodGet {
			ghErr(w, 403, "Resource not accessible by personal access token")
			return
		}
		next(w, r)
	}
}

func (s *Server) getRepo(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	jsonOut(w, 200, map[string]any{
		"default_branch": "main", "private": s.Private,
		"permissions": map[string]bool{"push": !s.ReadOnly, "pull": true, "admin": false},
	})
}

func (s *Server) releaseJSON(rel *release) map[string]any {
	var assets []map[string]any
	for _, a := range rel.assets {
		m := map[string]any{"id": a.id, "name": a.name, "size": len(a.data), "state": a.state, "download_count": a.count}
		if !s.NoDigest && a.state == "uploaded" {
			h := sha256.Sum256(a.data)
			m["digest"] = "sha256:" + hex.EncodeToString(h[:])
		}
		assets = append(assets, m)
	}
	if assets == nil {
		assets = []map[string]any{}
	}
	return map[string]any{
		"id": rel.id, "tag_name": rel.tag, "name": rel.name, "body": rel.body, "assets": assets,
		"html_url": fmt.Sprintf("https://github.com/%s/%s/releases/tag/%s", s.Owner, s.Repo, rel.tag),
	}
}

func (s *Server) getRelease(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rel := s.releases[r.PathValue("tag")]
	if rel == nil {
		ghErr(w, 404, "Not Found")
		return
	}
	jsonOut(w, 200, s.releaseJSON(rel))
}

func (s *Server) listReleases(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	if p := r.URL.Query().Get("page"); p == "" || p == "1" {
		for _, rel := range s.releases {
			out = append(out, s.releaseJSON(rel))
		}
	}
	jsonOut(w, 200, out)
}

func (s *Server) createRelease(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Tag  string `json:"tag_name"`
		Name string `json:"name"`
		Body string `json:"body"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil || in.Tag == "" {
		ghErr(w, 422, "Validation Failed")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.releases[in.Tag] != nil {
		jsonOut(w, 422, map[string]any{"message": "Validation Failed", "errors": []map[string]string{{"resource": "Release", "code": "already_exists", "field": "tag_name"}}})
		return
	}
	s.nextID++
	rel := &release{id: s.nextID, tag: in.Tag, name: in.Name, body: in.Body}
	s.releases[in.Tag] = rel
	jsonOut(w, 201, s.releaseJSON(rel))
}

func (s *Server) releaseByID(id int64) *release {
	for _, r := range s.releases {
		if r.id == id {
			return r
		}
	}
	return nil
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	name := r.URL.Query().Get("name")
	s.mu.Lock()
	rel := s.releaseByID(id)
	fail, stall := false, false
	throttle := s.Throttle
	if rel != nil && s.FailUploads > 0 {
		s.FailUploads--
		fail = true
	} else if rel != nil && s.StallUploads > 0 {
		s.StallUploads--
		stall = true
	}
	if rel != nil {
		for _, a := range rel.assets {
			if a.name == name {
				s.mu.Unlock()
				jsonOut(w, 422, map[string]any{"message": "Validation Failed", "errors": []map[string]string{{"resource": "ReleaseAsset", "code": "already_exists", "field": "name"}}})
				return
			}
		}
	}
	s.mu.Unlock()
	if rel == nil {
		ghErr(w, 404, "Not Found")
		return
	}
	if name == "" || r.Header.Get("Content-Type") != "application/octet-stream" {
		ghErr(w, 400, "Bad Request")
		return
	}
	if stall {
		// El servidor de Go no se entera de que el cliente se fue mientras no se lea todo el
		// cuerpo, así que se espera un rato acotado y se corta.
		_, _ = io.CopyN(io.Discard, r.Body, 1024)
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
		return
	}
	if fail {
		// recibe una parte y corta la conexión sin respuesta completa
		_, _ = io.CopyN(io.Discard, r.Body, 1024)
		if hj, ok := w.(http.Hijacker); ok {
			if c, _, err := hj.Hijack(); err == nil {
				_ = c.Close()
				return
			}
		}
		ghErr(w, 500, "Server Error")
		return
	}
	var body io.Reader = r.Body
	if throttle > 0 {
		body = &slowReader{r: r.Body, bps: throttle}
	}
	data, err := io.ReadAll(io.LimitReader(body, 1<<30))
	if err != nil || (r.ContentLength >= 0 && int64(len(data)) != r.ContentLength) {
		ghErr(w, 400, "Bad Request")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	a := &asset{id: s.nextID, name: name, data: data, state: "uploaded", release: rel.tag}
	rel.assets = append(rel.assets, a)
	s.assets[a.id] = a
	m := map[string]any{"id": a.id, "name": a.name, "size": len(data), "state": a.state}
	if !s.NoDigest {
		h := sha256.Sum256(data)
		m["digest"] = "sha256:" + hex.EncodeToString(h[:])
	}
	jsonOut(w, 201, m)
}

// slowReader lee a una velocidad limitada (para poder ver barras de avance en las pruebas).
type slowReader struct {
	r   io.Reader
	bps int
}

func (s *slowReader) Read(p []byte) (int, error) {
	if chunk := s.bps / 20; chunk >= 1 && len(p) > chunk {
		p = p[:chunk]
	}
	n, err := s.r.Read(p)
	if n > 0 {
		time.Sleep(time.Duration(n) * time.Second / time.Duration(s.bps))
	}
	return n, err
}

func (s *Server) deleteAsset(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.assets[id]
	if a == nil {
		ghErr(w, 404, "Not Found")
		return
	}
	if rel := s.releases[a.release]; rel != nil {
		for i, x := range rel.assets {
			if x == a {
				rel.assets = append(rel.assets[:i], rel.assets[i+1:]...)
				break
			}
		}
	}
	delete(s.assets, id)
	w.WriteHeader(204)
}

func (s *Server) getContents(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[r.PathValue("path")]
	if f == nil {
		ghErr(w, 404, "Not Found")
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "raw") {
		_, _ = w.Write(f.content)
		return
	}
	enc := base64.StdEncoding.EncodeToString(f.content)
	var lines []string
	for len(enc) > 60 {
		lines = append(lines, enc[:60])
		enc = enc[60:]
	}
	lines = append(lines, enc)
	jsonOut(w, 200, map[string]any{
		"type": "file", "encoding": "base64", "size": len(f.content), "sha": f.sha,
		"content": strings.Join(lines, "\n") + "\n", "name": r.PathValue("path"),
	})
}

func (s *Server) putContents(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Message string `json:"message"`
		Content string `json:"content"`
		SHA     string `json:"sha"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&in); err != nil || in.Message == "" {
		ghErr(w, 422, "Validation Failed")
		return
	}
	data, err := base64.StdEncoding.DecodeString(in.Content)
	if err != nil {
		ghErr(w, 422, "content is not valid Base64")
		return
	}
	p := r.PathValue("path")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.FailPuts > 0 {
		s.FailPuts--
		ghErr(w, 500, "Server Error")
		return
	}
	cur := s.files[p]
	code := 201
	switch {
	case cur != nil && in.SHA == "":
		ghErr(w, 422, "Invalid request.\n\n\"sha\" wasn't supplied.")
		return
	case cur != nil && in.SHA != cur.sha:
		ghErr(w, 409, p+" does not match "+in.SHA)
		return
	case cur == nil && in.SHA != "":
		ghErr(w, 422, "Invalid request.\n\n\"sha\" wasn't supplied.")
		return
	case cur != nil:
		code = 200
	}
	if p == "lista.json" && cur != nil {
		s.prevList = cur.content
	}
	s.files[p] = &file{content: data, sha: shaOf(data)}
	jsonOut(w, code, map[string]any{"content": map[string]any{"path": p, "sha": s.files[p].sha}, "commit": map[string]any{"message": in.Message}})
}

func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	rel := s.releases[r.PathValue("tag")]
	priv := s.Private
	var a *asset
	if rel != nil && r.PathValue("owner") == s.Owner && r.PathValue("repo") == s.Repo {
		for _, x := range rel.assets {
			if x.name == r.PathValue("name") {
				a = x
			}
		}
	}
	s.mu.Unlock()
	if a == nil || priv {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	a.count++
	s.mu.Unlock()
	http.Redirect(w, r, fmt.Sprintf("/cdn/%d/%s", a.id, a.name), http.StatusFound)
}

func (s *Server) cdn(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	a := s.assets[id]
	s.mu.Unlock()
	if a == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, a.name, time.Time{}, strings.NewReader(string(a.data)))
}

func (s *Server) raw(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Private || r.PathValue("owner") != s.Owner || r.PathValue("repo") != s.Repo {
		http.NotFound(w, r)
		return
	}
	f := s.files["lista.json"]
	if f == nil {
		http.NotFound(w, r)
		return
	}
	body := f.content
	if s.StaleLists > 0 && s.prevList != nil {
		s.StaleLists--
		body = s.prevList
	}
	etag := `"` + shaOf(body) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "max-age=300")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(body)
}
