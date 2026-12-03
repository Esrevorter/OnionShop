package server

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
)

func factorKey(t *testing.T) (pub string, ent *openpgp.Entity) {
	t.Helper()
	e, err := openpgp.NewEntity("Factor", "", "factor@example.com", nil)
	if err != nil {
		t.Fatalf("NewEntity: %v", err)
	}
	var bin bytes.Buffer
	if err := e.Serialize(&bin); err != nil {
		t.Fatalf("serialize: %v", err)
	}
	var ab bytes.Buffer
	aw, _ := armor.Encode(&ab, openpgp.PublicKeyType, nil)
	if _, err := aw.Write(bin.Bytes()); err != nil {
		t.Fatalf("armor: %v", err)
	}
	_ = aw.Close()
	return ab.String(), e
}

// Proves the ACTUAL user flow: server seals, user decrypts with the private key
// (what `gpg --decrypt` does), returns the plaintext, server accepts it.
func TestPGPDecryptFactorRoundTrip(t *testing.T) {
	pub, ent := factorKey(t)
	if !pgpEncryptionCapable(pub) {
		t.Fatal("a normal key must be encryption-capable")
	}
	ch, err := newPGPChallenge()
	if err != nil || !strings.HasPrefix(ch, pgpChallengePrefix) || strings.Contains(ch, "\n") {
		t.Fatalf("bad challenge %q err=%v", ch, err)
	}
	ct, err := sealPGPChallenge(pub, ch)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	blk, err := armor.Decode(strings.NewReader(ct))
	if err != nil {
		t.Fatalf("message armor: %v", err)
	}
	md, err := openpgp.ReadMessage(blk.Body, openpgp.EntityList{ent}, nil, nil)
	if err != nil {
		t.Fatalf("DECRYPT with the private key failed: %v", err)
	}
	got, err := io.ReadAll(md.UnverifiedBody)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != ch {
		t.Fatalf("decrypted %q want %q", got, ch)
	}
	if !verifyPGPResponse(ch, string(got)) {
		t.Fatal("correct plaintext rejected")
	}
	if !verifyPGPResponse(ch, string(got)+"\n") {
		t.Fatal("gpg trailing newline rejected")
	}
	if verifyPGPResponse(ch, "ONIONSHOP-2FA:wrong") {
		t.Fatal("wrong token accepted")
	}
	other, _ := newPGPChallenge()
	if verifyPGPResponse(ch, other) {
		t.Fatal("a different challenge's token accepted")
	}
	if verifyPGPResponse(ch, "Leave at the usual drop") {
		t.Fatal("a delivery instruction accepted as a login proof")
	}
	if verifyPGPResponse("no-prefix", "no-prefix") {
		t.Fatal("missing domain prefix accepted")
	}
	if _, err := sealPGPChallenge("not a key", ch); err == nil {
		t.Fatal("garbage key accepted")
	}
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		c, _ := newPGPChallenge()
		if seen[c] {
			t.Fatal("challenge repeated")
		}
		seen[c] = true
	}
}
