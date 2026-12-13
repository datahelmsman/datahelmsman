package secret_test

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/secret"
)

func box(t *testing.T, key []byte) *secret.Box {
	t.Helper()
	b, err := secret.NewBox(key)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSealOpenRoundTrip(t *testing.T) {
	b := box(t, bytes.Repeat([]byte{1}, 32))
	sealed, err := b.Seal("mongodb://u:pw@h", "conn-1")
	if err != nil || strings.Contains(sealed, "pw") {
		t.Fatalf("sealed = %q, %v", sealed, err)
	}
	if plain, err := b.Open(sealed, "conn-1"); err != nil || plain != "mongodb://u:pw@h" {
		t.Errorf("open = %q, %v", plain, err)
	}
	again, _ := b.Seal("mongodb://u:pw@h", "conn-1")
	if again == sealed {
		t.Error("nonce is reused")
	}
}

func TestOpenRefusesWrongKeyContextOrTampering(t *testing.T) {
	b := box(t, bytes.Repeat([]byte{1}, 32))
	sealed, _ := b.Seal("secret", "a")
	if _, err := box(t, bytes.Repeat([]byte{2}, 32)).Open(sealed, "a"); err == nil {
		t.Error("wrong key accepted")
	}
	if _, err := b.Open(sealed, "b"); err == nil {
		t.Error("value moved to another record accepted")
	}
	if _, err := b.Open(sealed[:len(sealed)-2]+"AA", "a"); err == nil {
		t.Error("tampered value accepted")
	}
	for _, bad := range []string{"", "plain", "v1:", "v1:!!!"} {
		if _, err := b.Open(bad, "a"); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := secret.NewBox([]byte("short")); err == nil {
		t.Error("short key accepted")
	}
}

func TestLoadKey(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	for _, configured := range []string{hex.EncodeToString(key), base64.StdEncoding.EncodeToString(key)} {
		got, err := secret.LoadKey(configured, "/nonexistent")
		if err != nil || !bytes.Equal(got, key) {
			t.Errorf("configured %q: %x, %v", configured, got, err)
		}
	}
	if _, err := secret.LoadKey("tooshort", "/nonexistent"); err == nil {
		t.Error("bad configured key accepted")
	}

	path := filepath.Join(t.TempDir(), "secret.key")
	first, err := secret.LoadKey("", path)
	if err != nil || len(first) != 32 {
		t.Fatalf("generate: %x, %v", first, err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode().Perm())
	}
	second, err := secret.LoadKey("", path)
	if err != nil || !bytes.Equal(first, second) {
		t.Errorf("reload differs: %v", err)
	}
}
