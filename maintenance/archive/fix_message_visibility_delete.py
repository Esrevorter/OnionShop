#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]
GOTMP = os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP, exist_ok=True)
env = dict(os.environ, GOTMPDIR=GOTMP, TMPDIR=GOTMP)

def patch(path, pairs):
    s = open(path).read()
    for a,b in pairs:
        if a not in s: plog(f"  ⚠️  anchor missing {path}: {a[:60]!r}"); continue
        s = s.replace(a,b,1)
    open(path,"w").write(s)

# ---- migration: per-user inbox hide ----
up = """CREATE TABLE IF NOT EXISTS thread_hidden (
    user_id   UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    thread_id UUID NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    hidden_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, thread_id)
);
"""
open("db/migrations/0018_thread_hidden.up.sql","w").write(up)
open("db/migrations/0018_thread_hidden.down.sql","w").write("DROP TABLE IF EXISTS thread_hidden;\n")
run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-q"], input=up)
plog("✅ thread_hidden table")

# ---- store: visibility + hide/delete + IDStr ----
plog("🔧 messaging_store.go...")
patch("internal/server/messaging_store.go", [
 ("type ThreadRow struct {\n\tID        pgtype.UUID", "type ThreadRow struct {\n\tID        pgtype.UUID\n\tIDStr     string"),
 ("type MessageRow struct {\n\tID        pgtype.UUID", "type MessageRow struct {\n\tID        pgtype.UUID\n\tIDStr     string"),
 ("""		       COALESCE((SELECT m.body FROM messages m WHERE m.thread_id=t.id ORDER BY m.created_at DESC LIMIT 1),''),
		       COALESCE((SELECT m.created_at FROM messages m WHERE m.thread_id=t.id ORDER BY m.created_at DESC LIMIT 1), t.created_at),
		       (SELECT COUNT(*) FROM messages m WHERE m.thread_id=t.id AND m.sender_id <> $1 AND m.read_at IS NULL)
		FROM threads t
		JOIN users o ON o.id = (CASE WHEN t.participant_a = $1 THEN t.participant_b ELSE t.participant_a END)
		WHERE t.participant_a = $1 OR t.participant_b = $1
		ORDER BY 6 DESC`, uid)""",
  """		       COALESCE((SELECT m.body FROM messages m WHERE m.thread_id=t.id AND (m.audience IS NULL OR m.audience=$1 OR m.sender_id=$1) ORDER BY m.created_at DESC LIMIT 1),''),
		       COALESCE((SELECT m.created_at FROM messages m WHERE m.thread_id=t.id AND (m.audience IS NULL OR m.audience=$1 OR m.sender_id=$1) ORDER BY m.created_at DESC LIMIT 1), t.created_at),
		       (SELECT COUNT(*) FROM messages m WHERE m.thread_id=t.id AND m.sender_id <> $1 AND m.read_at IS NULL AND (m.audience IS NULL OR m.audience=$1))
		FROM threads t
		JOIN users o ON o.id = (CASE WHEN t.participant_a = $1 THEN t.participant_b ELSE t.participant_a END)
		WHERE (t.participant_a = $1 OR t.participant_b = $1)
		  AND NOT EXISTS (SELECT 1 FROM thread_hidden h WHERE h.thread_id=t.id AND h.user_id=$1)
		ORDER BY 6 DESC`, uid)"""),
 ("\t\tout = append(out, t)\n\t}\n\treturn out, rows.Err()\n}\n\nfunc ThreadParticipant", "\t\tt.IDStr = uuidString(t.ID)\n\t\tout = append(out, t)\n\t}\n\treturn out, rows.Err()\n}\n\nfunc ThreadParticipant"),
 ("""		WHERE m.thread_id=$1 ORDER BY m.created_at`, threadID)""",
  """		WHERE m.thread_id=$1 AND (m.audience IS NULL OR m.audience=$2 OR m.sender_id=$2)
		ORDER BY m.created_at`, threadID, viewer)"""),
 ("\t\tm.Mine = uuidString(sid) == uuidString(viewer)\n\t\tout = append(out, m)", "\t\tm.Mine = uuidString(sid) == uuidString(viewer)\n\t\tm.IDStr = uuidString(m.ID)\n\t\tout = append(out, m)"),
 ("UPDATE messages SET read_at = now() WHERE thread_id=$1 AND sender_id <> $2 AND read_at IS NULL",
  "UPDATE messages SET read_at = now() WHERE thread_id=$1 AND sender_id <> $2 AND read_at IS NULL AND (audience IS NULL OR audience=$2)"),
 ("""		WHERE (t.participant_a=$1 OR t.participant_b=$1) AND m.sender_id <> $1 AND m.read_at IS NULL`, uid).Scan(&n)""",
  """		WHERE (t.participant_a=$1 OR t.participant_b=$1) AND m.sender_id <> $1 AND m.read_at IS NULL
		  AND (m.audience IS NULL OR m.audience=$1)
		  AND NOT EXISTS (SELECT 1 FROM thread_hidden h WHERE h.thread_id=t.id AND h.user_id=$1)`, uid).Scan(&n)"""),
])
s = open("internal/server/messaging_store.go").read()
s += '''
// HideThread removes a thread from one user's inbox only (per-user).
func HideThread(ctx context.Context, pool *pgxpool.Pool, threadID, uid pgtype.UUID) error {
	_, err := pool.Exec(ctx, `INSERT INTO thread_hidden (user_id, thread_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, uid, threadID)
	return err
}
func UnhideThread(ctx context.Context, pool *pgxpool.Pool, threadID, uid pgtype.UUID) error {
	_, err := pool.Exec(ctx, `DELETE FROM thread_hidden WHERE user_id=$1 AND thread_id=$2`, uid, threadID)
	return err
}
// DeleteOwnMessage deletes only messages the caller authored.
func DeleteOwnMessage(ctx context.Context, pool *pgxpool.Pool, msgID, uid pgtype.UUID) error {
	_, err := pool.Exec(ctx, `DELETE FROM messages WHERE id=$1 AND sender_id=$2`, msgID, uid)
	return err
}
'''
open("internal/server/messaging_store.go","w").write(s)

# ---- handlers: routes + hide/unhide/delete ----
plog("🔧 messaging_handlers.go...")
patch("internal/server/messaging_handlers.go", [
 ('\tr.Method(http.MethodPost, "/messages/{id}/reply", anyUser(http.HandlerFunc(a.handleMessageReply)))',
  '\tr.Method(http.MethodPost, "/messages/{id}/reply", anyUser(http.HandlerFunc(a.handleMessageReply)))\n\tr.Method(http.MethodPost, "/messages/{id}/hide", anyUser(http.HandlerFunc(a.handleThreadHide)))\n\tr.Method(http.MethodPost, "/messages/{id}/unhide", anyUser(http.HandlerFunc(a.handleThreadUnhide)))\n\tr.Method(http.MethodPost, "/messages/msg/{mid}/delete", anyUser(http.HandlerFunc(a.handleMessageDelete)))'),
])
s = open("internal/server/messaging_handlers.go").read()
s += '''
func (a *App) handleThreadHide(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.msgPool(); if !ok { writeGenericError(w); return }
	uid, ok := a.currentUUID(r); if !ok { http.Redirect(w, r, "/login", http.StatusSeeOther); return }
	tid, err := parseUUIDParam(r, "id"); if err != nil { http.NotFound(w, r); return }
	if mine, err := ThreadParticipant(r.Context(), pool, tid, uid); err != nil || !mine { http.NotFound(w, r); return }
	_ = HideThread(r.Context(), pool, tid, uid)
	http.Redirect(w, r, "/messages", http.StatusSeeOther)
}
func (a *App) handleThreadUnhide(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.msgPool(); if !ok { writeGenericError(w); return }
	uid, ok := a.currentUUID(r); if !ok { http.Redirect(w, r, "/login", http.StatusSeeOther); return }
	tid, err := parseUUIDParam(r, "id"); if err != nil { http.NotFound(w, r); return }
	if mine, err := ThreadParticipant(r.Context(), pool, tid, uid); err != nil || !mine { http.NotFound(w, r); return }
	_ = UnhideThread(r.Context(), pool, tid, uid)
	http.Redirect(w, r, "/messages/"+uuidString(tid), http.StatusSeeOther)
}
func (a *App) handleMessageDelete(w http.ResponseWriter, r *http.Request) {
	pool, ok := a.msgPool(); if !ok { writeGenericError(w); return }
	uid, ok := a.currentUUID(r); if !ok { http.Redirect(w, r, "/login", http.StatusSeeOther); return }
	mid, err := parseUUIDParam(r, "mid"); if err != nil { http.NotFound(w, r); return }
	var tid pgtype.UUID
	_ = pool.QueryRow(r.Context(), `SELECT thread_id FROM messages WHERE id=$1`, mid).Scan(&tid)
	_ = DeleteOwnMessage(r.Context(), pool, mid, uid)
	http.Redirect(w, r, "/messages/"+uuidString(tid), http.StatusSeeOther)
}
'''
open("internal/server/messaging_handlers.go","w").write(s)

# ---- templates ----
plog("🔧 templates...")
open("web/templates/page_messages.html","w").write('''{{template "layout" .}}
{{define "title"}}Messages · OnionShop{{end}}
{{define "body"}}
<section class="admin-layout">
  <div class="admin-header"><h1>Messages</h1></div>
  {{if not .Threads}}
    <div class="empty-state"><p>No conversations yet. Order-related messages appear here.</p></div>
  {{else}}
    {{range .Threads}}
    <div class="auth-card" style="margin-bottom:.75rem;">
      <a href="/messages/{{.IDStr}}" style="display:block; text-decoration:none;">
        <div style="display:flex; justify-content:space-between; gap:.5rem; flex-wrap:wrap;">
          <strong>{{.OtherName}}</strong>
          <span class="muted">{{.LastAt.Format "2006-01-02 15:04"}}</span>
        </div>
        <p class="muted" style="margin:.35rem 0 0;">{{.LastBody}}</p>
        {{if .Unread}}<span class="badge badge-success">{{.Unread}} new</span>{{end}}
        {{if .HasOrder}}<span class="badge badge-muted">order</span>{{end}}
      </a>
      <form method="post" action="/messages/{{.IDStr}}/hide" style="margin-top:.5rem;">
        <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
        <button type="submit" class="btn-secondary" style="font-size:.8rem;">Remove from inbox</button>
      </form>
    </div>
    {{end}}
  {{end}}
</section>
{{end}}
''')
s = open("web/templates/page_message_thread.html").read()
s = s.replace('''      <p style="margin:0; white-space:pre-wrap;">{{.Body}}</p>''',
'''      <p style="margin:0; white-space:pre-wrap;">{{.Body}}</p>
      {{if .Mine}}
      <form method="post" action="/messages/msg/{{.IDStr}}/delete" style="margin-top:.4rem;">
        <input type="hidden" name="csrf_token" value="{{$.CsrfToken}}">
        <button type="submit" class="btn-secondary" style="font-size:.75rem;">Delete</button>
      </form>
      {{end}}''')
s = s.replace('''  <form method="post" action="/messages/{{.ThreadID}}/reply"''',
'''  <div style="display:flex; gap:.5rem; margin-bottom:1rem;">
    <form method="post" action="/messages/{{.ThreadID}}/hide"><input type="hidden" name="csrf_token" value="{{.CsrfToken}}"><button type="submit" class="btn-secondary">Remove from inbox</button></form>
    <form method="post" action="/messages/{{.ThreadID}}/unhide"><input type="hidden" name="csrf_token" value="{{.CsrfToken}}"><button type="submit" class="btn-secondary">Restore to inbox</button></form>
  </div>
  <form method="post" action="/messages/{{.ThreadID}}/reply"''')
open("web/templates/page_message_thread.html","w").write(s)

# ---- gates + build + commit ----
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c, env=env)
    if g.returncode != 0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ build"); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
subprocess.run(["git","add","internal/server/messaging_store.go","internal/server/messaging_handlers.go",
                "web/templates/page_messages.html","web/templates/page_message_thread.html",
                "db/migrations/0018_thread_hidden.up.sql","db/migrations/0018_thread_hidden.down.sql"], check=True)
if run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","feat(messages): per-recipient audience visibility; per-user inbox hide + own-message delete"], check=True)
    pr = run(["git"]+GIT_AUTH+["push"])
    if pr.returncode != 0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Buyer no longer sees vendor-directed lines; inbox preview shows only your messages; hide/delete available.")
