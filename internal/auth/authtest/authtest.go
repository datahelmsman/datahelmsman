// Package authtest provides a software passkey for tests: just enough of a
// FIDO2 authenticator to run both WebAuthn ceremonies against the real
// verification code, without a browser.
package authtest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

// Authenticator is a software passkey bound to one relying party.
type Authenticator struct {
	ID      []byte
	key     *ecdsa.PrivateKey
	counter uint32
	rpID    string
	origin  string
}

// New returns an authenticator for the given relying party id and origin.
func New(t *testing.T, rpID, origin string) *Authenticator {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	_, _ = rand.Read(id)
	return &Authenticator{ID: id, key: key, rpID: rpID, origin: origin}
}

func b64(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }

// CredentialID is the credential id as the application stores it.
func (a *Authenticator) CredentialID() string { return b64(a.ID) }

func (a *Authenticator) rpHash() []byte { sum := sha256.Sum256([]byte(a.rpID)); return sum[:] }

func (a *Authenticator) clientData(t *testing.T, kind, challenge string) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": a.origin, "crossOrigin": false})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Challenge extracts the challenge from the options JSON the server sent.
func Challenge(t *testing.T, options []byte) string {
	t.Helper()
	var parsed struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(options, &parsed); err != nil || parsed.PublicKey.Challenge == "" {
		t.Fatalf("options = %s, %v", options, err)
	}
	return parsed.PublicKey.Challenge
}

// Register answers a credential creation request; the result is the JSON
// body a browser would post back.
func (a *Authenticator) Register(t *testing.T, options []byte) []byte {
	t.Helper()
	point, err := a.key.PublicKey.Bytes() // 0x04 || X || Y
	if err != nil {
		t.Fatal(err)
	}
	x, y := point[1:33], point[33:65]
	cose, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
	if err != nil {
		t.Fatal(err)
	}
	var authData bytes.Buffer
	authData.Write(a.rpHash())
	authData.WriteByte(0x45) // user present, user verified, attested credential data
	_ = binary.Write(&authData, binary.BigEndian, uint32(0))
	authData.Write(make([]byte, 16)) // AAGUID
	_ = binary.Write(&authData, binary.BigEndian, uint16(len(a.ID)))
	authData.Write(a.ID)
	authData.Write(cose)
	attestation, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": authData.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"id": b64(a.ID), "rawId": b64(a.ID), "type": "public-key",
		"response": map[string]any{
			"attestationObject": b64(attestation),
			"clientDataJSON":    b64(a.clientData(t, "webauthn.create", Challenge(t, options))),
		},
	})
	return body
}

// Assert answers a sign-in request. userHandle is the user id the site
// stored when the passkey was created.
func (a *Authenticator) Assert(t *testing.T, options []byte, userHandle string) []byte {
	t.Helper()
	a.counter++
	var authData bytes.Buffer
	authData.Write(a.rpHash())
	authData.WriteByte(0x05) // user present, user verified
	_ = binary.Write(&authData, binary.BigEndian, a.counter)
	data := a.clientData(t, "webauthn.get", Challenge(t, options))
	digest := sha256.Sum256(data)
	signed := sha256.Sum256(append(append([]byte{}, authData.Bytes()...), digest[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, a.key, signed[:])
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"id": b64(a.ID), "rawId": b64(a.ID), "type": "public-key",
		"response": map[string]any{
			"authenticatorData": b64(authData.Bytes()), "clientDataJSON": b64(data),
			"signature": b64(signature), "userHandle": b64([]byte(userHandle)),
		},
	})
	return body
}

// Forged returns an authenticator that claims another's credential id but
// signs with its own key.
func (a *Authenticator) Forged(t *testing.T) *Authenticator {
	t.Helper()
	other := New(t, a.rpID, a.origin)
	other.ID = a.ID
	return other
}
