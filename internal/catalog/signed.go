package catalog

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// La lista online viaja dentro de un "sobre": el contenido (Payload, como texto JSON) y la firma
// de ese texto exacto hecha con la llave privada del Publicador. OpenHub sólo acepta listas cuya
// firma coincide con alguna de las llaves públicas con las que fue armado.

// PublicKey es una llave pública de confianza.
type PublicKey struct {
	ID  string `json:"id"`
	Key string `json:"key"` // base64 de los 32 bytes de la llave pública
}

// KeyID es el identificador corto (16 caracteres) de una llave pública.
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

// NewPublicKey arma la forma que se guarda y se comparte de una llave pública.
func NewPublicKey(pub ed25519.PublicKey) PublicKey {
	return PublicKey{ID: KeyID(pub), Key: base64.StdEncoding.EncodeToString(pub)}
}

// Decode devuelve la llave pública, comprobando que el id y el contenido coinciden.
func (k PublicKey) Decode() (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(k.Key)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("llave pública ilegible")
	}
	pub := ed25519.PublicKey(b)
	if KeyID(pub) != k.ID {
		return nil, errors.New("el id de la llave no corresponde a su contenido")
	}
	return pub, nil
}

// Envelope es el archivo que se publica.
type Envelope struct {
	V       int    `json:"v"`
	KeyID   string `json:"keyId"`
	Payload string `json:"payload"` // JSON de Payload, tal cual se firmó
	Sig     string `json:"sig"`     // base64 de la firma Ed25519 de Payload
}

// Payload es lo que se firma.
type Payload struct {
	Seq     int64   `json:"seq"`    // número de publicación: crece en cada una; impide volver a una lista vieja
	Issued  string  `json:"issued"` // fecha y hora (RFC 3339)
	Catalog Catalog `json:"catalog"`
}

// MaxListBytes es lo más grande que puede ser una lista online.
const MaxListBytes = 2 << 20

var (
	ErrFormat       = errors.New("la lista online tiene un formato que no entiendo")
	ErrUnknownKey   = errors.New("la lista online está firmada con una llave en la que este OpenHub no confía")
	ErrBadSignature = errors.New("la firma de la lista online no es válida")
)

// Sign arma el sobre firmado de una lista.
func Sign(priv ed25519.PrivateKey, p *Payload) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("llave privada inválida")
	}
	body, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	pub := priv.Public().(ed25519.PublicKey)
	env := Envelope{
		V:       1,
		KeyID:   KeyID(pub),
		Payload: string(body),
		Sig:     base64.StdEncoding.EncodeToString(ed25519.Sign(priv, body)),
	}
	out, err := json.MarshalIndent(&env, "", " ")
	if err != nil {
		return nil, err
	}
	if len(out) > MaxListBytes {
		return nil, fmt.Errorf("la lista quedó demasiado grande (%d bytes; el máximo es %d)", len(out), MaxListBytes)
	}
	return append(out, '\n'), nil
}

// Open verifica el sobre y devuelve su contenido y el id de la llave que lo firmó.
// No valida el catálogo: eso lo hace quien lo usa (ValidateRemote).
func Open(raw []byte, keys []PublicKey) (*Payload, string, error) {
	if len(raw) == 0 || len(raw) > MaxListBytes {
		return nil, "", ErrFormat
	}
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil || env.V != 1 || env.Payload == "" || env.Sig == "" {
		return nil, "", ErrFormat
	}
	var pub ed25519.PublicKey
	for _, k := range keys {
		if k.ID != env.KeyID {
			continue
		}
		p, err := k.Decode()
		if err != nil {
			continue
		}
		pub = p
		break
	}
	if pub == nil {
		return nil, env.KeyID, ErrUnknownKey
	}
	sig, err := base64.StdEncoding.DecodeString(env.Sig)
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub, []byte(env.Payload), sig) {
		return nil, env.KeyID, ErrBadSignature
	}
	var p Payload
	if err := json.Unmarshal([]byte(env.Payload), &p); err != nil || p.Seq < 1 {
		return nil, env.KeyID, ErrFormat
	}
	return &p, env.KeyID, nil
}
