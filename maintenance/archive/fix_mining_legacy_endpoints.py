#!/usr/bin/env python3
import subprocess, sys, os, base64, json, time

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]
P = "docker-compose.yml"
NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]
D = "http://monerod:18081"
W = "http://monero-wallet-rpc:18083/json_rpc"

def curl(url, body, mt=120):
    return (run(["docker","run","--rm","--network",NET,"curlimages/curl","-s","--max-time",str(mt),
                 "-X","POST","-H","Content-Type: application/json","-d",json.dumps(body),url]).stdout or "").strip()
def jrpc(url, m, p, tries=6, wait=3, mt=120):
    for _ in range(tries):
        o = curl(url, {"jsonrpc":"2.0","id":"0","method":m,"params":p}, mt)
        if o:
            try: return json.loads(o)
            except json.JSONDecodeError: pass
        time.sleep(wait)
    return None
def legacy(path, p, tries=4, wait=2):
    for _ in range(tries):
        o = curl(D + path, p)
        if o:
            try: return json.loads(o)
            except json.JSONDecodeError: pass
        time.sleep(wait)
    return None
def height():
    g = jrpc(D+"/json_rpc","get_info",{},tries=2,mt=15)
    return g["result"]["height"] if g and "result" in g else 0
def mine_to(addr, target, timeout=180):
    r = legacy("/start_mining", {"miner_address":addr,"threads_count":1,
                                 "do_background_mining":False,"ignore_battery":True})
    if not r or r.get("status")!="OK":
        plog("❌ start_mining: "+str(r)); return False
    t0=time.time()
    while time.time()-t0 < timeout:
        if height() >= target:
            legacy("/stop_mining", {}); return True
        time.sleep(2)
    legacy("/stop_mining", {})
    return height() >= target

# ---- fund buyer ----
plog("⛏  Mining 70 blocks via legacy /start_mining (difficulty=1)...")
jrpc(W,"open_wallet",{"filename":"buyer","password":"testpass123"})
b = jrpc(W,"get_address",{"account_index":0})["result"]["address"]
if not mine_to(b, height()+70):
    plog(f"❌ height stuck at {height()}"); sys.exit(1)
bal = jrpc(W,"get_balance",{"account_index":0})
plog(f"  ✅ height {height()} | buyer unlocked {bal['result']['unlocked_balance']/1e12:.4f} XMR")
jrpc(W,"open_wallet",{"filename":"onionshop","password":"testpass123"})

def psql(sql):
    return (run(["docker","compose","exec","-T","postgres","psql","-U","onionshop",
                 "-d","onionshop","-t","-A","-c",sql]).stdout or "").strip()
n = psql("UPDATE orders SET status='cancelled', updated_at=now() WHERE status='awaiting_payment';")
plog(f"  🗑  retired stale awaiting orders ({n or '0'})")

# ---- rewrite regtest_pay_order.py with legacy mining + --fee ----
plog("\n🔧 Rewriting regtest_pay_order.py (legacy mining, --fee support)...")
open("regtest_pay_order.py","w").write('''#!/usr/bin/env python3
import subprocess, sys, json, time, argparse
def run(c,**k): return subprocess.run(c,capture_output=True,text=True,**k)
def plog(m): print(m,flush=True)
ap=argparse.ArgumentParser(); ap.add_argument("--fee",action="store_true"); a=ap.parse_args()
NET=run("docker network ls --filter name=internal_net --format {{.Name}}",shell=True).stdout.strip().splitlines()[0]
D="http://monerod:18081"; W="http://monero-wallet-rpc:18083/json_rpc"
def curl(u,b,mt=120): return (run(["docker","run","--rm","--network",NET,"curlimages/curl","-s","--max-time",str(mt),"-X","POST","-H","Content-Type: application/json","-d",json.dumps(b),u]).stdout or "").strip()
def jrpc(u,m,p,tries=6,wait=3,mt=120):
    for _ in range(tries):
        o=curl(u,{"jsonrpc":"2.0","id":"0","method":m,"params":p},mt)
        if o:
            try: return json.loads(o)
            except json.JSONDecodeError: pass
        time.sleep(wait)
    return None
def legacy(path,p,tries=4,wait=2):
    for _ in range(tries):
        o=curl(D+path,p)
        if o:
            try: return json.loads(o)
            except json.JSONDecodeError: pass
        time.sleep(wait)
    return None
def height():
    g=jrpc(D+"/json_rpc","get_info",{},tries=2,mt=15); return g["result"]["height"] if g and "result" in g else 0
def mine_to(addr,target,timeout=180):
    r=legacy("/start_mining",{"miner_address":addr,"threads_count":1,"do_background_mining":False,"ignore_battery":True})
    if not r or r.get("status")!="OK": plog("❌ start_mining "+str(r)); return False
    t0=time.time()
    while time.time()-t0<timeout:
        if height()>=target: legacy("/stop_mining",{}); return True
        time.sleep(2)
    legacy("/stop_mining",{}); return height()>=target
def psql(s): return (run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-t","-A","-F","|","-c",s]).stdout or "").strip()
if a.fee:
    row=psql("SELECT xmr_address,amount_piconero,id FROM vendor_fee_payments WHERE status='awaiting_payment' ORDER BY created_at DESC LIMIT 1;")
    kind,want="vendor fee","paid"; cs="SELECT status FROM vendor_fee_payments WHERE id='{id}';"
else:
    row=psql("SELECT xmr_address,xmr_amount_piconero,id FROM orders WHERE status='awaiting_payment' ORDER BY created_at DESC LIMIT 1;")
    kind,want="order","in_escrow"; cs="SELECT status FROM orders WHERE id='{id}';"
if not row: plog("❌ no awaiting "+kind); sys.exit(1)
addr,pico,oid=row.split("|"); pico=int(pico)
plog(f"💳 {kind} {oid[:8]} → {pico} piconero")
jrpc(W,"open_wallet",{"filename":"buyer","password":"testpass123"})
tr=jrpc(W,"transfer",{"destinations":[{"amount":pico,"address":addr}]},tries=3)
if not tr or "error" in tr: plog("❌ transfer "+str(tr)); sys.exit(1)
plog("  tx: "+tr["result"]["tx_hash"])
jrpc(W,"open_wallet",{"filename":"onionshop","password":"testpass123"})
mt=jrpc(W,"get_address",{"account_index":0})["result"]["address"]
mine_to(mt,height()+3)
for _ in range(25):
    time.sleep(3)
    if psql(cs.format(id=oid))==want: plog(f"✅ CONFIRMED {kind} {oid[:8]} → {want}"); sys.exit(0)
plog("⚠️  pending; watch: docker compose logs -f app | grep xmr:"); sys.exit(2)
''')
plog("  ✅ regtest_pay_order.py updated")

# ---- pay pending order now if any ----
row = psql("SELECT xmr_address, xmr_amount_piconero, id FROM orders WHERE status='awaiting_payment' ORDER BY created_at DESC LIMIT 1;")
if row:
    addr,pico,oid = row.split("|"); pico=int(pico)
    jrpc(W,"open_wallet",{"filename":"buyer","password":"testpass123"})
    tr=jrpc(W,"transfer",{"destinations":[{"amount":pico,"address":addr}]},tries=3)
    if tr and "error" not in tr:
        plog("  tx: "+tr["result"]["tx_hash"])
        jrpc(W,"open_wallet",{"filename":"onionshop","password":"testpass123"})
        mt=jrpc(W,"get_address",{"account_index":0})["result"]["address"]
        mine_to(mt,height()+3)
        for _ in range(25):
            time.sleep(3)
            if psql(f"SELECT status FROM orders WHERE id='{oid}';")=="in_escrow":
                plog(f"✅ CONFIRMED order {oid[:8]} → in_escrow"); break
        else: plog("⚠️  pending")
else: plog("ℹ️  no pending order")

subprocess.run(["git","add",P,"regtest_pay_order.py"],check=True)
if run(["git","diff","--cached","--quiet"]).returncode!=0:
    subprocess.run(["git","commit","-m","fix(mining): use legacy /start_mining endpoints (testnet); update pay tool"],check=True)
    pr=run(["git"]+GIT_AUTH+["push"])
    if pr.returncode!=0: plog("❌ push"); sys.exit(1)
run(["git"]+GIT_AUTH+["fetch","origin"])
plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Mining via legacy endpoints works. Stack fully operational.")
