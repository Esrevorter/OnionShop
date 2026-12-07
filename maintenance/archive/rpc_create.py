
import urllib.request, json, sys, base64
url = 'http://monero-wallet-rpc:18083/json_rpc'
auth = base64.b64encode(b'monero:monero').decode()
headers = {'Content-Type': 'application/json', 'Authorization': 'Basic ' + auth}

def call(method, params):
    data = json.dumps({'jsonrpc': '2.0', 'id': '0', 'method': method, 'params': params}).encode()
    req = urllib.request.Request(url, data=data, headers=headers)
    try:
        resp = urllib.request.urlopen(req, timeout=15)
        return json.loads(resp.read())
    except Exception as e:
        print(f'RPC error: {e}')
        sys.exit(1)

# Try to create, ignore if already exists
print("Creating wallet 'onionshop'...")
res = call('create_wallet', {'filename': 'onionshop', 'password': 'testpass123', 'language': 'English'})
if 'error' in res and 'already exists' not in res['error'].get('message', ''):
    print(f"Create failed: {res['error']}")
    sys.exit(1)

print("Opening wallet...")
res = call('open_wallet', {'filename': 'onionshop', 'password': 'testpass123'})
if 'error' in res:
    print(f"Open failed: {res['error']}")
    sys.exit(1)

print("Fetching primary address...")
res = call('get_address', {'account_index': 0})
if 'result' in res and 'address' in res['result']:
    print(f"ADDRESS:{res['result']['address']}")
else:
    print(f"Address fetch failed: {res}")
    sys.exit(1)
