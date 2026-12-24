//go:build devtest

package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"

	"openhub/internal/hubcfg"
)

// Sólo para pruebas (go build -tags devtest): permite apuntar a un "Drive" falso y a un
// catálogo de prueba. Este archivo NO entra en el OpenHub.exe que se entrega.
type testOptions struct {
	DataDir, CatalogPath, DriveBase, DownloadDir, FakeOS string
	GitHubBase                                           string // dónde están las "releases" de mentira
	RemoteHost                                           string // host de la lista online de mentira (se permite en redirecciones)
	RemoteCfg                                            string // archivo JSON con la configuración de la lista online
}

func loadTestOptions() testOptions {
	return testOptions{
		DataDir:     os.Getenv("OPENHUB_DATA"),
		CatalogPath: os.Getenv("OPENHUB_CATALOG"),
		DriveBase:   os.Getenv("OPENHUB_DRIVE_BASE"),
		DownloadDir: os.Getenv("OPENHUB_DOWNLOADS"),
		FakeOS:      os.Getenv("OPENHUB_FAKE_OS"),
		GitHubBase:  os.Getenv("OPENHUB_GITHUB_BASE"),
		RemoteHost:  os.Getenv("OPENHUB_REMOTE_HOST"),
		RemoteCfg:   os.Getenv("OPENHUB_REMOTE_CFG"),
	}
}

func registerTestRoutes(mux *http.ServeMux, a *App) {
	mux.HandleFunc("GET /api/_test/events", a.api(func(r *http.Request) (any, error) {
		return map[string]any{"events": snapshotEvents()}, nil
	}))
}

// En las pruebas la lista puede estar en un servidor local sin https.
var listURLCheck = func(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() != "127.0.0.1" {
		return errors.New("dirección de prueba no permitida")
	}
	return nil
}

func loadRemoteConfig(to testOptions) (*hubcfg.Config, error) {
	if to.RemoteCfg == "" {
		return nil, nil
	}
	b, err := os.ReadFile(to.RemoteCfg)
	if err != nil {
		return nil, err
	}
	var c hubcfg.Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}
