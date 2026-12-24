package main

import "sync"

// Registro de acciones "simuladas" (abrir un archivo, mostrar una carpeta) para las pruebas
// en Linux. En Windows no se usa: ahí las acciones se ejecutan de verdad.
var testEvents struct {
	mu   sync.Mutex
	list []string
}

func recordEvent(kind, arg string) {
	testEvents.mu.Lock()
	testEvents.list = append(testEvents.list, kind+" "+arg)
	testEvents.mu.Unlock()
	logf("[simulado] %s %s", kind, arg)
}

func snapshotEvents() []string {
	testEvents.mu.Lock()
	defer testEvents.mu.Unlock()
	return append([]string(nil), testEvents.list...)
}
