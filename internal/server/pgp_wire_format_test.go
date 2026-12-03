package server

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
)

// Interoperability, not self-consistency: a vendor decrypts with GnuPG, so the
// wire format must be PKESK + SEIP v1 (tag 18). An AEAD packet (tag 20) would
// round-trip happily inside go-crypto and be unreadable by older GnuPG.
func TestEncryptToKeyEmitsGnuPGCompatiblePackets(t *testing.T) {
	ent, err := openpgp.NewEntity("Wire Format", "", "wire@example.com", nil)
	if err != nil {
		t.Fatalf("NewEntity: %v", err)
	}
	var pub bytes.Buffer
	if err := ent.Serialize(&pub); err != nil {
		t.Fatalf("serialize: %v", err)
	}
	var ab bytes.Buffer
	aw, _ := armor.Encode(&ab, openpgp.PublicKeyType, nil)
	if _, err := aw.Write(pub.Bytes()); err != nil {
		t.Fatalf("armor write: %v", err)
	}
	_ = aw.Close()

	ct, err := encryptToKey(ab.String(), "delivery instructions")
	if err != nil {
		t.Fatalf("encryptToKey: %v", err)
	}
	blk, err := armor.Decode(strings.NewReader(ct))
	if err != nil {
		t.Fatalf("armor decode: %v", err)
	}
	if blk.Type != "PGP MESSAGE" {
		t.Fatalf("armor type %q, want PGP MESSAGE", blk.Type)
	}
	p1, err := packet.Read(blk.Body)
	if err != nil {
		t.Fatalf("first packet: %v", err)
	}
	ek, ok := p1.(*packet.EncryptedKey)
	if !ok {
		t.Fatalf("first packet is %T, want *packet.EncryptedKey (PKESK)", p1)
	}
	// Must be addressed to an encryption-capable subkey of the recipient.
	var want uint64
	for _, sub := range ent.Subkeys {
		if sub.PublicKey.PubKeyAlgo.CanEncrypt() {
			want = sub.PublicKey.KeyId
		}
	}
	if want != 0 && ek.KeyId != want {
		t.Fatalf("recipient key id %X, want encryption subkey %X", ek.KeyId, want)
	}
	p2, err := packet.Read(blk.Body)
	if err != nil {
		t.Fatalf("second packet: %v", err)
	}
	switch p2.(type) {
	case *packet.SymmetricallyEncrypted:
		// SEIP v1 — GnuPG reads this.
	default:
		t.Fatalf("second packet is %T; must be SEIP v1, not AEAD, for GnuPG compatibility", p2)
	}
}
