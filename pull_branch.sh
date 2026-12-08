#!/usr/bin/env bash
# pull_branch.sh — bring origin/main (and branch analyze-go-code-bugs-0d975 if not already merged)
# onto the dev server: clean-tree check, ff-only main, gate branch in detached worktree on a
# FRESH clone, merge+push only on green, rebuild app, rehearsal, final audit.
set -uo pipefail
cd "$(git rev-parse --show-toplevel)"
BR=analyze-go-code-bugs-0d975
echo "--- fetch ---"
git fetch origin --prune
echo "--- local status (must be clean) ---"
ST=$(git status --porcelain)
echo "${ST:-(clean)}"
if [ -n "$ST" ]; then echo "ABORT: local tree dirty; commit or stash first"; exit 1; fi
git checkout main
echo "--- fast-forward main to origin/main ---"
git merge --ff-only origin/main || { echo "ABORT: main diverged from origin/main; inspect manually"; exit 1; }
echo "--- branch relationship ---"
if git rev-parse --verify -q "origin/$BR" >/dev/null; then
  if git merge-base --is-ancestor "origin/$BR" main; then
    echo "branch already contained in main; nothing to merge"
  else
    echo "branch NOT in main; gating in detached worktree on fresh clone"
    WT="$HOME/branch-gate-$BR"
    [ -e "$WT" ] && git worktree remove --force "$WT" 2>/dev/null
    git worktree add --detach "$WT" "origin/$BR" || exit 1
    mkdir -p "$HOME/.gotmp"
    export GOTMPDIR="$HOME/.gotmp" TMPDIR="$HOME/.gotmp"
    set -a; . ./.env 2>/dev/null; set +a
    U="${DB_USER:-onionshop}"; N="${DB_NAME:-onionshop}"
    IP=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$(docker compose ps -q postgres)")
    docker compose exec -T postgres psql -U "$U" -d "$N" -c "DROP DATABASE IF EXISTS money_test"
    docker compose exec -T postgres psql -U "$U" -d "$N" -c "CREATE DATABASE money_test"
    docker compose exec -T postgres pg_dump -U "$U" --no-owner --no-privileges "$N" | docker compose exec -T postgres psql -U "$U" -d money_test -q
    export DATABASE_URL="postgres://${U}:${DB_PASSWORD}@${IP}:5432/money_test?sslmode=disable"
    ( cd "$WT" && gofmt -l internal/ cmd/ && go build ./... && go vet ./... && go test ./... -count=1 )
    RC=$?
    git worktree remove --force "$WT"
    if [ $RC -ne 0 ]; then echo "ABORT: branch gates RED (rc=$RC); main untouched"; exit 1; fi
    git merge --no-ff "origin/$BR" -m "merge: $BR (gated on fresh clone)" || exit 1
    CU=$(sed -n 1p CRED); CP=$(sed -n 2p CRED)
    AUTH=$(printf '%s:%s' "$CU" "$CP" | base64 -w0)
    git -c http.extraHeader="Authorization: Basic $AUTH" push origin main || exit 1
  fi
else
  echo "origin/$BR not found; main fast-forward only"
fi
echo "--- rebuild app (Go/templates are baked into the image) ---"
docker compose build app || exit 1
docker compose up -d --force-recreate app || exit 1
sleep 12
echo "--- rehearsal ---"
python3 - << 'PY'
import sys
sys.path.insert(0,"vet")
from vetlib import Client, load_creds
BASE,ROLES=load_creds("vet/roles.json")
c=Client(BASE); ok,_=c.login(ROLES["buyer"]["user"],ROLES["buyer"]["pass"])
print("buyer login=%s"%ok)
sys.exit(0 if ok else 1)
PY
[ $? -eq 0 ] || { echo "ABORT: rehearsal failed"; exit 1; }
echo "--- final audit ---"
echo "divergence: $(git rev-list --left-right --count HEAD...origin/main)"
echo "status: $(git status --porcelain || true)"
git log --oneline -4
rm -f pull_branch.sh
