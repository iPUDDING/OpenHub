// Package seed trae el catálogo "de fábrica": el que OpenHub lleva adentro y el que el Publicador
// usa como punto de partida. Es una sola copia para que nunca queden desparejos.
package seed

import _ "embed"

// JSON es el contenido de catalog.json tal cual.
//
//go:embed catalog.json
var JSON []byte
