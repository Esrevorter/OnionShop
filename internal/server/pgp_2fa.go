package server

// PGP second factor, decrypt-based. The server encrypts a random challenge to the
// user's stored PUBLIC key; the user decrypts it with their private key and
// returns the plaintext. Properties that motivated replacing TOTP:
//
//   - no durable shared secret at rest (totp_secret sat in plaintext);
//   - no client clock involvement, so time skew and stale codes cannot lock out;
//   - works with encryption-only keys, which vendors already upload for delivery
//     instructions, so enrolment is zero for them.
//
// The purpose string lives INSIDE the encrypted plaintext so a decrypted delivery
// instruction can never be replayed as a login proof.

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
)

// pgpChallengePrefix domain-separates the plaintext.
const pgpChallengePrefix = "ONIONSHOP-2FA:"

// ErrPGPNoEncryptionKey is returned when the stored key cannot be encrypted to.
var ErrPGPNoEncryptionKey = errors.New("server: key is not encryption-capable")

// pgpEncryptionCapable reports whether the key has a usable encryption key
// (primary or subkey). Signing capability is NOT required.
func pgpEncryptionCapable(armored string) bool {
	ring, err := openpgp.ReadArmoredKeyRing(strings.NewReader(armored))
	if err != nil {
		return false
	}
	for _, e := range ring {
		if e.PrimaryKey != nil && e.PrimaryKey.PubKeyAlgo.CanEncrypt() {
			return true
		}
		for _, sub := range e.Subkeys {
			if sub.PublicKey != nil && sub.PublicKey.PubKeyAlgo.CanEncrypt() {
				return true
			}
		}
	}
	return false
}

// newPGPChallenge returns a single-line plaintext challenge so the decrypted
// value can be copied without newline ambiguity.
func newPGPChallenge() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return pgpChallengePrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// sealPGPChallenge encrypts the challenge to the stored public key, reusing the
// primitive that protects delivery instructions.
func sealPGPChallenge(armoredPub, challenge string) (string, error) {
	if !strings.HasPrefix(challenge, pgpChallengePrefix) {
		return "", errors.New("server: malformed challenge")
	}
	if !pgpEncryptionCapable(armoredPub) {
		return "", ErrPGPNoEncryptionKey
	}
	return encryptToKey(armoredPub, challenge)
}

// verifyPGPResponse compares the returned plaintext with the issued challenge.
// Surrounding whitespace is tolerated (gpg prints a trailing newline); the
// comparison is constant-time and the domain prefix is mandatory.
func verifyPGPResponse(expected, submitted string) bool {
	e := strings.TrimSpace(expected)
	g := strings.TrimSpace(submitted)
	if !strings.HasPrefix(e, pgpChallengePrefix) || !strings.HasPrefix(g, pgpChallengePrefix) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(e), []byte(g)) == 1
}
