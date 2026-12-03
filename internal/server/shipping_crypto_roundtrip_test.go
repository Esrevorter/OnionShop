package server

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
)

// The only honest proof that the PGP path works: encrypt with the production
// helper and DECRYPT with the matching private key. "Produces an armored blob"
// was never sufficient evidence.
func TestEncryptToKeyRoundTrips(t *testing.T) {
	ent, err := openpgp.NewEntity("Vendor Test", "", "vendor@example.com", nil)
	if err != nil {
		t.Fatalf("NewEntity: %v", err)
	}
	var pub bytes.Buffer
	if err := ent.Serialize(&pub); err != nil {
		t.Fatalf("serialize: %v", err)
	}
	var ab bytes.Buffer
	aw, err := armor.Encode(&ab, openpgp.PublicKeyType, nil)
	if err != nil {
		t.Fatalf("armor: %v", err)
	}
	if _, err := aw.Write(pub.Bytes()); err != nil {
		t.Fatalf("armor write: %v", err)
	}
	if err := aw.Close(); err != nil {
		t.Fatalf("armor close: %v", err)
	}

	const secret = "Leave at the usual drop. 42 Onion Lane. Ask for the third door."
	ct, err := encryptToKey(ab.String(), secret)
	if err != nil {
		t.Fatalf("encryptToKey: %v", err)
	}
	if !strings.HasPrefix(ct, "-----BEGIN PGP MESSAGE-----") {
		t.Fatalf("not an armored message: %.60s", ct)
	}
	blk, err := armor.Decode(strings.NewReader(ct))
	if err != nil {
		t.Fatalf("message armor unreadable: %v", err)
	}
	md, err := openpgp.ReadMessage(blk.Body, openpgp.EntityList{ent}, nil, nil)
	if err != nil {
		t.Fatalf("DECRYPT FAILED with the matching private key: %v", err)
	}
	got, err := io.ReadAll(md.UnverifiedBody)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(got) != secret {
		t.Fatalf("round-trip mismatch:\n got %q\nwant %q", got, secret)
	}

	// A DIFFERENT key must not be able to read it.
	other, _ := openpgp.NewEntity("Other", "", "other@example.com", nil)
	blk2, _ := armor.Decode(strings.NewReader(ct))
	if _, err := openpgp.ReadMessage(blk2.Body, openpgp.EntityList{other}, nil, nil); err == nil {
		t.Fatal("an unrelated key decrypted the message")
	}
}
