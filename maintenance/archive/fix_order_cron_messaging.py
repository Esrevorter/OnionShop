#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0] + ":" + lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

path = "internal/server/order_cron.go"
s = open(path).read()

# Replace the invalid type assertions with direct messaging calls
# We'll send messages via the messaging store functions

old_pattern = '''		// Message buyer
		if msgStore, ok := pool.(interface{ SendSystemMessage(context.Context, pgtype.UUID, string, string) error }); ok {
			_ = msgStore.SendSystemMessage(ctx, id, "system", "Your order was cancelled (payment not received within 12 hours).")
		}'''

new_pattern = '''		// Message buyer (via direct DB insert into order_messages)
		_, _ = pool.Exec(ctx, `
			INSERT INTO order_messages (order_id, sender_type, body, created_at)
			VALUES ($1, 'system', $2, now())`, id, "Your order was cancelled (payment not received within 12 hours).")'''

s = s.replace(old_pattern, new_pattern)

old_pattern2 = '''		// Message buyer
		if msgStore, ok := pool.(interface{ SendSystemMessage(context.Context, pgtype.UUID, string, string) error }); ok {
			_ = msgStore.SendSystemMessage(ctx, id, "system", "Your order was cancelled (vendor did not ship within 3 days). Refund issued.")
		}'''

new_pattern2 = '''		// Message buyer
		_, _ = pool.Exec(ctx, `
			INSERT INTO order_messages (order_id, sender_type, body, created_at)
			VALUES ($1, 'system', $2, now())`, id, "Your order was cancelled (vendor did not ship within 3 days). Refund issued.")'''

s = s.replace(old_pattern2, new_pattern2)

old_pattern3 = '''		// Message both buyer and vendor
		if msgStore, ok := pool.(interface{ SendSystemMessage(context.Context, pgtype.UUID, string, string) error }); ok {
			msg := fmt.Sprintf("Order #%s finalized (auto-release). Funds released to vendor.", uuidString(rel.id)[:8])
			_ = msgStore.SendSystemMessage(ctx, rel.id, "system", msg)
		}'''

new_pattern3 = '''		// Message both buyer and vendor
		msg := fmt.Sprintf("Order #%s finalized (auto-release). Funds released to vendor.", uuidString(rel.id)[:8])
		_, _ = pool.Exec(ctx, `
			INSERT INTO order_messages (order_id, sender_type, body, created_at)
			VALUES ($1, 'system', $2, now())`, rel.id, msg)'''

s = s.replace(old_pattern3, new_pattern3)

open(path, "w").write(s)
print("  ✅ order_cron.go messaging fixed (direct DB inserts)")

print("🧪 Gates...")
for cmd in (["go","build","./..."], ["go","vet","./internal/server"], ["go","test","./internal/server/...","-count=1"]):
    g = run(cmd)
    if g.returncode != 0:
        print("❌ " + " ".join(cmd)); print((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0:
    print("❌ docker build"); print((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
print("  ✅ gates pass")

print("📦 Commit + push...")
subprocess.run(["git","add",path], check=True)
if subprocess.run(["git","diff","--cached","--quiet"]).returncode == 0:
    print("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(orders): use direct DB inserts for order messages"], check=True)
    r = subprocess.run(["git"] + GIT_AUTH + ["push"])
    if r.returncode != 0:
        print("❌ push failed"); sys.exit(1)
    print("  ✅ committed + pushed")

print("✅ Order cron fixed. Continue with order handlers and template.")
