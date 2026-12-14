package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// U-95: two tests can only run against the live stack, so CI skips them. A silent
// skip means a regression can ship with nobody noticing they never ran. This
// records a durable marker when such a test actually PASSES — never on skip and
// never on failure — so scripts/smoke.sh can require the markers to be fresh.
//
// The marker is plain key=value (no JSON) so the shell gate needs no parser, and
// it carries the commit it ran against so a stale marker from unrelated history
// is visible rather than silently accepted.
func recordLiveGate(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		if t.Failed() || t.Skipped() {
			return
		}
		dir := strings.TrimSpace(os.Getenv("ONIONSHOP_LIVE_GATE_DIR"))
		if dir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				t.Logf("livegate: cannot resolve home: %v", err)
				return
			}
			dir = filepath.Join(home, ".gotmp", "livegate")
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Logf("livegate: mkdir: %v", err)
			return
		}
		sha := "unknown"
		if out, err := exec.Command("git", "rev-parse", "HEAD").Output(); err == nil {
			sha = strings.TrimSpace(string(out))
		}
		dirty := "false"
		if out, err := exec.Command("git", "status", "--porcelain").Output(); err == nil {
			if len(strings.TrimSpace(string(out))) > 0 {
				dirty = "true"
			}
		}
		now := time.Now().UTC()
		body := "result=pass\n" +
			"epoch=" + strconv.FormatInt(now.Unix(), 10) + "\n" +
			"at=" + now.Format(time.RFC3339) + "\n" +
			"sha=" + sha + "\n" +
			"dirty=" + dirty + "\n"
		tmp := filepath.Join(dir, "."+t.Name()+".tmp")
		if err := os.WriteFile(tmp, []byte(body), 0o600); err != nil {
			t.Logf("livegate: write: %v", err)
			return
		}
		if err := os.Rename(tmp, filepath.Join(dir, t.Name()+".marker")); err != nil {
			t.Logf("livegate: rename: %v", err)
		}
	})
}
