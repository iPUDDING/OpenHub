//go:build !devtest

package main

import (
	"net/http"
	"os"

	"openhub/internal/catalog"
	"openhub/internal/hubcfg"
)

// En el programa que se entrega no existe ninguna forma de cambiar de dónde se baja ni
// qué catálogo se usa: todo eso queda fijo.
type testOptions struct {
	DataDir, CatalogPath, DriveBase, DownloadDir, FakeOS string
	GitHubBase                                           string
	RemoteHost                                           string
}

func loadTestOptions() testOptions { return testOptions{} }

func registerTestRoutes(mux *http.ServeMux, a *App) {}

// La lista de dónde bajar la lista online sólo puede ser GitHub (raw) o Drive.
var listURLCheck = catalog.CheckListURL

// loadRemoteConfig lee la configuración que el Publicador pegó al final del programa.
func loadRemoteConfig(testOptions) (*hubcfg.Config, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return hubcfg.Read(exe)
}
