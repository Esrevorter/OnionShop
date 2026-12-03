package server

import "testing"

// Enrolment challenges expire on SERVER time only; the client clock is never
// consulted. That is the property removing TOTP's skew/stale-code lockouts.
func TestPGP2FAChallengeFreshness(t *testing.T) {
	now := int64(1796300000)
	if !pgp2faChallengeFresh(now, now) {
		t.Fatal("fresh challenge rejected")
	}
	if !pgp2faChallengeFresh(now-599, now) {
		t.Fatal("challenge just inside TTL rejected")
	}
	if pgp2faChallengeFresh(now-600, now) {
		t.Fatal("challenge at TTL accepted")
	}
	if pgp2faChallengeFresh(now-99999, now) {
		t.Fatal("ancient challenge accepted")
	}
	if pgp2faChallengeFresh(0, now) || pgp2faChallengeFresh(-1, now) {
		t.Fatal("missing issuance accepted")
	}
	if pgp2faChallengeFresh(now+60, now) {
		t.Fatal("future issuance accepted")
	}
}
