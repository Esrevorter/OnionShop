package server

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func nginxLocationBlocks(ng string) []string {
	var blocks []string
	lines := strings.Split(ng, "\n")
	loc := regexp.MustCompile(`^\s*location\s+[^{]*\{`)
	for i := 0; i < len(lines); i++ {
		if !loc.MatchString(lines[i]) {
			continue
		}
		depth := strings.Count(lines[i], "{") - strings.Count(lines[i], "}")
		blk := []string{lines[i]}
		j := i + 1
		for j < len(lines) && depth > 0 {
			depth += strings.Count(lines[j], "{") - strings.Count(lines[j], "}")
			blk = append(blk, lines[j])
			j++
		}
		blocks = append(blocks, strings.Join(blk, "\n"))
		i = j - 1
	}
	return blocks
}

func TestNginxHeadersMatchGo(t *testing.T) {
	nb, err := os.ReadFile("../../nginx/nginx.conf")
	if err != nil {
		t.Fatalf("nginx.conf: %v", err)
	}
	sb, err := os.ReadFile("../../nginx/security_headers.conf")
	if err != nil {
		t.Fatalf("snippet: %v", err)
	}
	sn := string(sb)
	if !strings.Contains(sn, PermissionsPolicy) {
		t.Fatalf("snippet Permissions-Policy drifts from Go const")
	}
	if !strings.Contains(sn, `Cross-Origin-Opener-Policy "same-origin"`) || !strings.Contains(sn, `Cross-Origin-Embedder-Policy "require-corp"`) {
		t.Fatalf("snippet missing COOP/COEP")
	}
	ng := string(nb)
	if strings.Contains(ng, "add_header Permissions-Policy") {
		t.Fatalf("location-level Permissions-Policy duplicates remain")
	}
	seen := 0
	for _, b := range nginxLocationBlocks(ng) {
		if !strings.Contains(b, "proxy_pass") {
			continue
		}
		seen++
		ms := regexp.MustCompile(`add_header Content-Security-Policy "([^"]+)"`).FindAllStringSubmatch(b, -1)
		if len(ms) != 1 {
			t.Fatalf("proxy location must carry exactly one CSP, got %d", len(ms))
		}
		if ms[0][1] != CSP {
			t.Fatalf("nginx app CSP drifts from Go CSP:\nnginx=%s\ngo=%s", ms[0][1], CSP)
		}
	}
	if seen == 0 {
		t.Fatalf("no proxy locations found (vacuous)")
	}
}

func TestFrictionCopyUniform(t *testing.T) {
	b, err := os.ReadFile("auth_handlers.go")
	if err != nil {
		t.Fatalf("auth_handlers: %v", err)
	}
	src := string(b)
	msgs := map[string]bool{}
	for _, m := range regexp.MustCompile(`if honeypotTriggered\(r\)[^\n]*\{\s*\n?\s*fail\("([^"]+)"\)`).FindAllStringSubmatch(src, -1) {
		msgs[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`if !a\.requireFriction\([^)]*\) \{\s*\n?\s*fail\("([^"]+)"\)`).FindAllStringSubmatch(src, -1) {
		msgs[m[1]] = true
	}
	if len(msgs) == 0 {
		t.Fatalf("no friction fail sites found (vacuous)")
	}
	if len(msgs) != 1 {
		t.Fatalf("friction failure copy not uniform: %v", msgs)
	}
}
