package main

import (
	"openhub/internal/catalog"
	"openhub/internal/seed"
)

// El catálogo que viaja dentro del programa (internal/seed/catalog.json) es la base: si no hay
// lista online, o no se puede verificar, OpenHub usa éste. Las reglas y los tipos están en
// internal/catalog, compartidos con el Publicador.
var catalogJSON = seed.JSON

type (
	Part     = catalog.Part
	Download = catalog.Download
	AppEntry = catalog.AppEntry
	Catalog  = catalog.Catalog
	item     = catalog.Item
)

func parseCatalog(raw []byte) (*Catalog, error) { return catalog.Parse(raw) }

func dlKey(appID, dlID string) string { return appID + "/" + dlID }
