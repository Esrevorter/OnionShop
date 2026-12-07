#!/usr/bin/env python3
import subprocess, sys, os, base64, re, collections
def run(c,**k): return subprocess.run(c,capture_output=True,text=True,**k)
def plog(m): print(m,flush=True)
cred=[l.strip() for l in open("CRED") if l.strip()]
BASIC=base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH=["-c","http.extraHeader=Authorization: Basic "+BASIC]
GOTMP=os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP,exist_ok=True)
env=dict(os.environ,GOTMPDIR=GOTMP,TMPDIR=GOTMP)

# ── 1) money parser: strict-positive + explicit allow-zero variant ──
open("internal/server/money_parse.go","w").write('''package server

import (
	"fmt"
	"strings"
)

// parseDecimalUnits converts a decimal string to integer minor units EXACTLY.
// No float anywhere in the money path (TASKS.md §10.4). Rejects zero, junk,
// excess precision and int64 overflow. decimals=2 → cents, 12 → piconero.
func parseDecimalUnits(s string, decimals int) (int64, error) {
	return parseDecimal(s, decimals, false)
}

// parseDecimalUnitsAllowZero is for settings where 0 is meaningful
// (e.g. vendor registration fee = disabled).
func parseDecimalUnitsAllowZero(s string, decimals int) (int64, error) {
	return parseDecimal(s, decimals, true)
}

func parseDecimal(s string, decimals int, allowZero bool) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" { return 0, fmt.Errorf("empty amount") }
	if strings.HasPrefix(s, "-") { return 0, fmt.Errorf("negative amount") }
	whole, frac := s, ""
	if i := strings.IndexAny(s, ".,"); i >= 0 {
		whole, frac = s[:i], s[i+1:]
		if strings.ContainsAny(frac, ".,") { return 0, fmt.Errorf("malformed amount") }
	}
	if whole == "" { whole = "0" }
	for _, c := range whole + frac {
		if c < '0' || c > '9' { return 0, fmt.Errorf("malformed amount") }
	}
	if len(frac) > decimals { return 0, fmt.Errorf("too many decimal places (max %d)", decimals) }
	frac += strings.Repeat("0", decimals-len(frac))
	var scale int64 = 1
	for i := 0; i < decimals; i++ { scale *= 10 }
	const maxI = int64(9223372036854775807)
	var w int64
	for _, c := range whole {
		d := int64(c - '0')
		if w > (maxI-d)/10 { return 0, fmt.Errorf("amount too large") }
		w = w*10 + d
	}
	if w > maxI/scale { return 0, fmt.Errorf("amount too large") }
	var fr int64
	for _, c := range frac { fr = fr*10 + int64(c-'0') }
	if fr > maxI-w*scale { return 0, fmt.Errorf("amount too large") }
	total := w*scale + fr
	if total == 0 && !allowZero { return 0, fmt.Errorf("amount must be positive") }
	return total, nil
}
''')
open("internal/server/money_parse_test.go","w").write('''package server

import "testing"

func TestParseDecimalUnits(t *testing.T) {
	cases := []struct{ in string; d int; want int64; bad bool }{
		{"0.733333", 12, 733333000000, false},
		{"1", 12, 1000000000000, false},
		{"110.00", 2, 11000, false},
		{"0,01", 2, 1, false},
		{"0.000000000001", 12, 1, false},
		{"0.0000000000001", 12, 0, true},
		{"-1", 2, 0, true},
		{"abc", 2, 0, true},
		{"0", 2, 0, true},
		{"99999999999999999999", 12, 0, true},
	}
	for _, c := range cases {
		got, err := parseDecimalUnits(c.in, c.d)
		if c.bad { if err == nil { t.Fatalf("%q: want error, got %d", c.in, got) }; continue }
		if err != nil || got != c.want { t.Fatalf("%q: got %d err %v want %d", c.in, got, err, c.want) }
	}
}

func TestParseDecimalUnitsAllowZero(t *testing.T) {
	for _, in := range []string{"0", "0.00", "0,00"} {
		got, err := parseDecimalUnitsAllowZero(in, 2)
		if err != nil || got != 0 { t.Fatalf("%q: got %d err %v", in, got, err) }
	}
	if got, err := parseDecimalUnitsAllowZero("10.00", 2); err != nil || got != 1000 {
		t.Fatalf("10.00: got %d err %v", got, err)
	}
}
''')
plog("✅ money parser: strict + allow-zero, with tests")

p="internal/server/vendor_fee.go"; s=open(p).read()
s=s.replace('cents, err := parseDecimalUnits(r.FormValue("fee_usd"), 2)',
            'cents, err := parseDecimalUnitsAllowZero(r.FormValue("fee_usd"), 2)')
open(p,"w").write(s); plog("✅ vendor fee: 0 disables again")

# ── 2) iteratively strip genuinely-unused imports reported by the compiler ──
plog("\n🔧 Resolving unused imports...")
for attempt in range(12):
    g=run(["go","build","./..."],env=env)
    if g.returncode==0:
        plog("  ✅ build clean"); break
    errout=(g.stderr or "")+(g.stdout or "")
    hits=re.findall(r'([^\s:]+\.go):(\d+):\d+: "([^"]+)" imported and not used', errout)
    if not hits:
        plog("❌ build failed (not an unused-import error):"); plog(errout); sys.exit(1)
    byfile=collections.defaultdict(list)
    for f,ln,pkg in hits: byfile[f].append((int(ln),pkg))
    for f,items in byfile.items():
        lines=open(f).read().split("\n")
        for ln,pkg in sorted(items, reverse=True):
            idx=ln-1
            if 0<=idx<len(lines) and pkg in lines[idx] and "import" not in lines[idx].split('"')[0].replace("\t","").strip()[:0]+lines[idx]:
                plog(f"  🗑  {f}:{ln} remove unused {pkg}")
                del lines[idx]
        open(f,"w").write("\n".join(lines))
else:
    plog("❌ too many import iterations"); sys.exit(1)

# ── 3) gates ──
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g=run(c,env=env)
    if g.returncode!=0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
    plog("  ✅ "+" ".join(c))
d=run(["docker","compose","build","app"])
if d.returncode!=0: plog("❌ build"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"],check=True)
plog("  ✅ app rebuilt + recreated")

subprocess.run(["git","add","-A","internal/server","web/templates"],check=True)
if run(["git","diff","--cached","--quiet"]).returncode!=0:
    subprocess.run(["git","commit","-m","fix(money): allow-zero decimal parser for fee setting; drop unused imports"],check=True)
    pr=run(["git"]+GIT_AUTH+["push"])
    if pr.returncode!=0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Green. Fee=0 disables, prices/withdrawals stay strictly positive, money path float-free.")
