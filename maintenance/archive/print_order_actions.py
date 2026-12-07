#!/usr/bin/env python3
import subprocess
def run(c,**k): return subprocess.run(c,capture_output=True,text=True,**k)
def plog(m): print(m,flush=True)
plog("===== internal/server/order_actions.go =====")
plog(open("internal/server/order_actions.go").read())
plog("\n🔍 order detail GET handler (friction minting?):")
plog(run(["grep","-rn","handleOrderDetail","internal/server/"]).stdout)
