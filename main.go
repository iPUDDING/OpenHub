package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"time"
)

// repoListURL la completa la compilación de GitHub (-ldflags "-X main.repoListURL=...").
var repoListURL string

const (
	appName    = "OpenHub"
	appVersion = "2026.12.25"
	// versionMarker lo lee el Publicador (y la actualización automática) dentro del .exe.
	versionMarker = "<<OpenHubVersion=" + appVersion + ">>"
)

var errLocked = errors.New("otra copia de OpenHub ya está abierta")

type instanceInfo struct {
	Port     int    `json:"port"`
	Token    string `json:"token"`
	Instance string `json:"instance"`
	PID      int    `json:"pid"`
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // sin aleatoriedad del sistema no hay forma segura de seguir
	}
	return hex.EncodeToString(b)
}

func main() {
	noUI := flag.Bool("no-ui", false, "no abrir la ventana (sólo para pruebas)")
	port := flag.Int("port", 0, "puerto local fijo (sólo para pruebas)")
	afterUpdate := flag.Bool("after-update", false, "lo usa OpenHub al actualizarse: esperar a que cierre la versión anterior")
	flag.Parse()
	os.Exit(run(*noUI, *port, *afterUpdate))
}

func openLog(dir string) (*os.File, string) {
	path := filepath.Join(dir, "openhub.log")
	if fi, err := os.Stat(path); err == nil && fi.Size() > 1<<20 {
		_ = os.Rename(path, path+".old")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, path
	}
	log.SetOutput(f)
	log.SetFlags(log.LstdFlags)
	return f, path
}

func run(noUI bool, fixedPort int, afterUpdate bool) int {
	to := loadTestOptions()
	dataDir := to.DataDir
	if dataDir == "" {
		dataDir = platformDataDir()
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		showFatal("OpenHub", "No pude crear la carpeta de datos de OpenHub:\n"+dataDir+"\n\n"+err.Error())
		return 1
	}
	logFile, logPath := openLog(dataDir)
	if logFile != nil {
		defer logFile.Close()
	}
	profileDir := filepath.Join(dataDir, "profile")
	logf("OpenHub %s (%s) iniciando %s", appVersion, platformOS(), versionMarker)

	// Una sola copia a la vez: si ya hay una abierta, sólo le pedimos otra ventana.
	lock, err := acquireLock(filepath.Join(dataDir, "instance.lock"))
	for i := 0; afterUpdate && errors.Is(err, errLocked) && i < 80; i++ {
		time.Sleep(250 * time.Millisecond) // la versión anterior todavía se está cerrando
		lock, err = acquireLock(filepath.Join(dataDir, "instance.lock"))
	}
	if errors.Is(err, errLocked) {
		logf("ya hay otra copia abierta; abro una ventana de esa")
		if aerr := attachToRunning(dataDir, profileDir); aerr != nil {
			logf("no pude conectar con la otra copia: %v", aerr)
			showFatal("OpenHub", "OpenHub ya está abierto pero no responde.\nCerralo desde el Administrador de tareas y volvé a abrirlo.")
			return 1
		}
		return 0
	}
	if err != nil {
		showFatal("OpenHub", "No pude preparar OpenHub:\n"+err.Error())
		return 1
	}
	defer lock.release()

	catRaw := catalogJSON
	if to.CatalogPath != "" {
		if b, rerr := os.ReadFile(to.CatalogPath); rerr == nil {
			catRaw = b
		}
	}
	cat, err := parseCatalog(catRaw)
	if err != nil {
		logf("catálogo inválido: %v", err)
		showFatal("OpenHub", "El catálogo de apps no es válido:\n"+err.Error())
		return 1
	}

	defDir := platformDefaultDownloadDir()
	if to.DownloadDir != "" {
		defDir = to.DownloadDir
	}
	cfg := newConfigStore(filepath.Join(dataDir, "config.json"), defDir)
	st := newStateStore(filepath.Join(dataDir, "state.json"))
	mgr := newManager(cat, cfg, st, to.DriveBase)
	if to.GitHubBase != "" {
		mgr.ghBase = to.GitHubBase
	}
	var remote *remoteList
	if hc, herr := loadRemoteConfig(to); herr != nil {
		logf("la configuración de la lista online no sirve (%v); uso sólo el catálogo que trae el programa", herr)
	} else if hc != nil {
		remote = newRemoteList(hc, mgr, cat, dataDir, to.RemoteHost)
		remote.LoadCache()
		logf("lista online activada: %s (llaves: %d)", hc.ListURL, len(hc.Keys))
	} else if repoListURL != "" {
		remote = newRepoList(repoListURL, mgr, cat, catRaw, dataDir, to.RemoteHost)
		remote.LoadCache()
		logf("lista del repositorio: %s", repoListURL)
	}

	st.MarkSeen(appIDs(mgr.Catalog()), time.Now()) // lo que ya estaba no es «nuevo»

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", fixedPort))
	if err != nil {
		logf("no pude abrir el puerto local: %v", err)
		showFatal("OpenHub", "No pude iniciar el servidor local de OpenHub:\n"+err.Error())
		return 1
	}

	a := &App{
		dataDir: dataDir, logPath: logPath, profileDir: profileDir,
		cfg: cfg, st: st, mgr: mgr, remote: remote,
		token: randHex(24), instance: randHex(8), port: ln.Addr().(*net.TCPAddr).Port,
		user: cleanUser(firstEnv("USERNAME", "USER")), platform: platformOS(), noUI: noUI,
		quit: make(chan string, 1),
	}
	if to.FakeOS != "" {
		a.platform = to.FakeOS
	}
	a.touch()
	// Si justo se está cambiando el .exe, se espera a que termine antes de salir: cortar a la
	// mitad dejaría la carpeta sin programa.
	defer a.update.swapping.Lock()

	infoPath := filepath.Join(dataDir, "instance.json")
	info, _ := json.Marshal(instanceInfo{Port: a.port, Token: a.token, Instance: a.instance, PID: os.Getpid()})
	if err := writeFileAtomic(infoPath, info); err != nil {
		logf("no pude escribir instance.json: %v", err)
	}
	defer os.Remove(infoPath)

	srv := &http.Server{
		Handler:           a.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          log.New(logWriter{}, "http: ", 0),
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logf("servidor: %v", err)
			a.requestQuit("error del servidor")
		}
	}()
	go a.checkOnline(hostPort(mgr.base))
	go removeOldProgram()
	go a.pruneShots()
	go a.watchdog()
	bgCtx, bgCancel := context.WithCancel(context.Background())
	defer bgCancel()
	if remote != nil {
		go remote.Run(bgCtx)
	}

	url := fmt.Sprintf("http://127.0.0.1:%d/#t=%s", a.port, a.token)
	var child *exec.Cmd
	if noUI {
		fmt.Println(url) // las pruebas leen la dirección de acá
	} else {
		child = a.openWindow(url)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	select {
	case reason := <-a.quit:
		logf("cerrando: %s", reason)
	case s := <-sig:
		logf("cerrando: señal %v", s)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = srv.Shutdown(ctx)
	cancel()
	mgr.Shutdown()
	if child != nil && child.Process != nil && !a.windowClosed.Load() {
		_ = child.Process.Kill() // la ventana que abrimos nosotros
	}
	logf("OpenHub cerrado")
	return 0
}

type logWriter struct{}

func (logWriter) Write(p []byte) (int, error) { logf("%s", string(p)); return len(p), nil }

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// openWindow abre la ventana de OpenHub. Si no hay Edge ni Chrome usa el navegador de siempre.
func (a *App) openWindow(url string) *exec.Cmd {
	started := time.Now()
	cmd, err := launchAppWindow(url, a.profileDir)
	if err == nil {
		a.browserTracked.Store(true)
		go func() {
			_ = cmd.Wait()
			// Si terminó enseguida, Windows le pasó el trabajo a otro proceso del navegador:
			// no podemos saber cuándo se cierra la ventana, nos guiamos por las señales de la página.
			if time.Since(started) > 5*time.Second {
				a.windowClosed.Store(true)
				logf("la ventana se cerró")
			} else {
				a.browserTracked.Store(false)
			}
		}()
		return cmd
	}
	logf("sin ventana propia (%v); uso el navegador predeterminado", err)
	if err := openURL(url); err != nil {
		logf("no pude abrir el navegador: %v", err)
		showFatal("OpenHub", "No pude abrir la ventana de OpenHub.\nInstalá Microsoft Edge o Google Chrome y volvé a intentar.")
		a.requestQuit("no hay navegador")
	}
	return nil
}

// attachToRunning le pide a la copia que ya está abierta una ventana nueva.
func attachToRunning(dataDir, profileDir string) error {
	deadline := time.Now().Add(8 * time.Second)
	client := &http.Client{Timeout: 2 * time.Second}
	for {
		var info instanceInfo
		if b, err := os.ReadFile(filepath.Join(dataDir, "instance.json")); err == nil && json.Unmarshal(b, &info) == nil && info.Port > 0 {
			if instanceAlive(client, info) {
				url := "http://127.0.0.1:" + strconv.Itoa(info.Port) + "/#t=" + info.Token
				if _, err := launchAppWindow(url, profileDir); err != nil {
					return openURL(url)
				}
				return nil
			}
		}
		if time.Now().After(deadline) {
			return errors.New("la otra copia no respondió")
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func instanceAlive(c *http.Client, info instanceInfo) bool {
	resp, err := c.Get("http://127.0.0.1:" + strconv.Itoa(info.Port) + "/api/hello")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var out struct {
		App      string `json:"app"`
		Instance string `json:"instance"`
	}
	return resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&out) == nil &&
		out.App == appName && out.Instance == info.Instance
}

// watchdog cierra el programa cuando ya nadie lo está mirando.
func (a *App) watchdog() {
	if a.noUI {
		return
	}
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	last := time.Now()
	for range t.C {
		now := time.Now()
		if now.Sub(last) > 20*time.Second {
			a.touch() // la PC estuvo dormida: darle tiempo a la página para que vuelva a avisar
		}
		last = now
		idle := now.Sub(time.Unix(0, a.lastPing.Load()))
		active := a.mgr.ActiveCount() > 0
		switch {
		case a.byeAt.Load() != 0 && now.Sub(time.Unix(0, a.byeAt.Load())) > 6*time.Second:
			a.requestQuit("se cerró la ventana")
		case a.windowClosed.Load() && idle > 8*time.Second:
			a.requestQuit("se cerró la ventana (proceso)")
		case !(active && a.browserTracked.Load()) && idle > idleLimit(active):
			a.requestQuit("sin señales de la ventana")
		}
	}
}

func idleLimit(active bool) time.Duration {
	if active {
		return 20 * time.Minute
	}
	return 5 * time.Minute
}
