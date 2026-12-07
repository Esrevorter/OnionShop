#!/usr/bin/env python3
import subprocess, sys, os, base64, glob

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]
GOTMP = os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP, exist_ok=True)
env = dict(os.environ, GOTMPDIR=GOTMP, TMPDIR=GOTMP)

# ---- 1) locate + print the messaging handler (ground truth) ----
plog("🔍 Messaging handler source:")
cand = run(["grep","-rl","MessagesUnread","internal/server/"]).stdout.strip().splitlines()
plog("  files: " + ", ".join(cand))
for f in cand:
    if f.endswith(".go"):
        plog("\n===== " + f + " =====")
        plog(open(f).read())
plog("\n🔍 /messages routes in router:")
plog(run(["grep","-n","messages","internal/server/router.go"]).stdout)

# ---- 2) audience column ----
up = "ALTER TABLE messages ADD COLUMN IF NOT EXISTS audience UUID REFERENCES users(id);\n"
run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-q"], input=up)
open("db/migrations/0017_message_audience.up.sql","w").write(up)
open("db/migrations/0017_message_audience.down.sql","w").write("ALTER TABLE messages DROP COLUMN IF EXISTS audience;\n")
plog("  ✅ audience column added")

# ---- 3) notifyOrder: set audience + order so buyer preview shows incoming ----
p = "internal/server/order_notifications.go"
s = open(p).read()
s = s.replace("INSERT INTO messages (thread_id, sender_id, body) VALUES ($1,$2,$3)",
              "INSERT INTO messages (thread_id, sender_id, body, audience) VALUES ($1,$2,$3,$4)")
s = s.replace("insert := func(sender pgtype.UUID, body string) error {\n\t\t_, err := pool.Exec(ctx, `INSERT INTO messages (thread_id, sender_id, body, audience) VALUES ($1,$2,$3,$4)`,\n\t\t\tthreadID, sender, body)\n\t\treturn err\n\t}",
              "insert := func(sender pgtype.UUID, body string, aud pgtype.UUID) error {\n\t\t_, err := pool.Exec(ctx, `INSERT INTO messages (thread_id, sender_id, body, audience) VALUES ($1,$2,$3,$4)`,\n\t\t\tthreadID, sender, body, aud)\n\t\treturn err\n\t}")
s = s.replace('return insert(vendor, fmt.Sprintf(\n\t\t\t"Order #%s received.', 'return insert(vendor, fmt.Sprintf(\n\t\t\t"Order #%s received.')
# rewrite the switch bodies with audience args
s = s.replace('short, xmr))\n\tcase "paid":', 'short, xmr), customer)\n\tcase "paid":')
s = s.replace(' Funds are now in escrow.", short, xmr)); err != nil {', ' Funds are now in escrow.", short, xmr), customer); err != nil {')
s = s.replace('please prepare and mark the order as shipped.", short))', 'please prepare and mark the order as shipped.", short), vendor)')
open(p,"w").write(s)
plog("  ✅ notifyOrder audience wired")

# ---- 4) backfill audience for existing messages ----
def psql(sql):
    return (run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-t","-A","-c",sql]).stdout or "").strip()
psql("""UPDATE messages m SET audience = o.customer_id FROM threads t JOIN orders o ON o.id=t.order_ref
        WHERE m.thread_id=t.id AND m.sender_id=o.vendor_id AND m.audience IS NULL;""")
psql("""UPDATE messages m SET audience = v.user_id FROM threads t JOIN orders o ON o.id=t.order_ref JOIN vendors v ON v.id=o.vendor_id
        WHERE m.thread_id=t.id AND m.sender_id=o.customer_id AND m.audience IS NULL;""")
plog("  ✅ backfilled audience")

for c in (["go","build","./..."],["go","vet","./internal/server"]):
    g = run(c, env=env)
    if g.returncode != 0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ build"); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
subprocess.run(["git","add",p,"db/migrations/0017_message_audience.up.sql","db/migrations/0017_message_audience.down.sql"], check=True)
if run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","feat(messages): audience column + targeted lifecycle notifications"], check=True)
    run(["git"]+GIT_AUTH+["push"])
plog("\n✅ Prep done. Paste the printed handler source above; I'll apply per-recipient visibility + inbox delete against it.")
