package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The front-door gate is a no-JavaScript interstitial: a signed single-use pass
// plus a server-enforced minimum dwell. It raises the cost of naive scripted
// clients and gives the marketplace a branded threshold. It is NOT a DDoS
// defense — volumetric traffic never reaches this handler. Real onion DoS
// mitigation is Tor's proof-of-work intro-point defense plus connection
// backstops (deploy/torrc-pow.example, nginx/limits.conf.example).
const (
	gateMinWait    = 5 * time.Second
	gateMaxAge     = 10 * time.Minute
	gateSessionKey = "gate_ok"
)

var gateDevKeyWarn sync.Once

func gateEnabled() bool { return os.Getenv("ONION_GATE") == "1" }

func gateKey() []byte {
	if k := os.Getenv("SESSION_HASH_KEY"); k != "" {
		return []byte(k)
	}
	gateDevKeyWarn.Do(func() {
		alertf("high", "ops", "SESSION_HASH_KEY unset; gate passes use the development key and are forgeable")
	})
	return []byte("onionshop-gate-development-key")
}

// issued is Unix milliseconds: whole-second stamps truncate, which would let
// a pass mature up to a second early and made the boundary untestable.
func gateToken(session string, issued int64) string {
	m := hmac.New(sha256.New, gateKey())
	_, _ = fmt.Fprintf(m, "%s|%d", session, issued)
	return strconv.FormatInt(issued, 10) + "." + hex.EncodeToString(m.Sum(nil))
}

func gateVerify(tok, session string) (int64, bool) {
	i := strings.IndexByte(tok, '.')
	if i <= 0 {
		return 0, false
	}
	issued, err := strconv.ParseInt(tok[:i], 10, 64)
	if err != nil {
		return 0, false
	}
	if !hmac.Equal([]byte(gateToken(session, issued)), []byte(tok)) {
		return 0, false
	}
	return issued, true
}

// gateReady is the enforcement point: the animation is UX, this is the rule.
func gateReady(issued int64, now time.Time) bool {
	age := now.Sub(time.UnixMilli(issued))
	return age >= gateMinWait && age <= gateMaxAge
}

func (a *App) onionGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !gateEnabled() || r.URL.Path != "/" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			next.ServeHTTP(w, r)
			return
		}
		if CurrentUserID(r.Context(), a.sm) != "" || a.sm.GetBool(r.Context(), gateSessionKey) {
			next.ServeHTTP(w, r)
			return
		}
		a.renderGate(w, r, "")
	})
}

func (a *App) handleGateContinue(w http.ResponseWriter, r *http.Request) {
	if !gateEnabled() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	if honeypotTriggered(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if os.Getenv("APP_ENV") == "production" && a.deps.RDB == nil {
		a.renderGate(w, r, "The door is unavailable right now. Please try again shortly.")
		return
	}
	sess := a.sm.Token(r.Context())
	issued, ok := gateVerify(r.FormValue("gate_token"), sess)
	if !ok {
		a.renderGate(w, r, "That pass expired. A fresh one is waiting below.")
		return
	}
	if !gateReady(issued, time.Now()) {
		if time.Since(time.UnixMilli(issued)) < gateMinWait {
			a.renderGate(w, r, "The door opens after five seconds. Let the ring finish.")
			return
		}
		a.renderGate(w, r, "That pass expired. A fresh one is waiting below.")
		return
	}
	if a.deps.RDB != nil {
		burn, err := a.deps.RDB.SetNX(r.Context(),
			"gate:burn:"+hashKey(sess+":"+strconv.FormatInt(issued, 10)), 1, gateMaxAge).Result()
		if err == nil && !burn {
			a.renderGate(w, r, "That pass was already used. A fresh one is waiting below.")
			return
		}
	}
	a.sm.Put(r.Context(), gateSessionKey, true)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *App) renderGate(w http.ResponseWriter, r *http.Request, notice string) {
	sess := a.sm.Token(r.Context())
	tok := gateToken(sess, time.Now().UnixMilli())
	csrf := CSRFToken(r.Context(), a.sm)
	hp := ""
	if f := os.Getenv("HONEYPOT_FIELD"); f != "" {
		hp = `<input type="text" name="` + f + `" class="gate-hp" tabindex="-1" autocomplete="off" aria-hidden="true">`
	}
	noticeHTML := ""
	if notice != "" {
		noticeHTML = `<p class="gate-notice" role="status">` + template.HTMLEscapeString(notice) + `</p>`
	}
	page := gatePage
	page = strings.ReplaceAll(page, "__TOKEN__", tok)
	page = strings.ReplaceAll(page, "__CSRF__", csrf)
	page = strings.ReplaceAll(page, "__HONEYPOT__", hp)
	page = strings.ReplaceAll(page, "__NOTICE__", noticeHTML)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(page))
}

const gatePage = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="dark">
<title>OnionShop — one moment at the door</title>
<link rel="icon" href="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E%3Ccircle cx='16' cy='18' r='11' fill='%23a855f7'/%3E%3Cpath d='M16 7c-2-3-1-5 0-6 1 1 2 3 0 6z' fill='%233ddc84'/%3E%3C/svg%3E">
<style>
:root{
  --bg:#070b09; --bg2:#0c1512; --surface:#101b16; --line:#22423a;
  --onion:#a855f7; --onion-deep:#6d28d9; --onion-hot:#e879f9;
  --leaf:#3ddc84; --amber:#ffc857; --ink:#e8f3ee; --muted:#9fb3ab;
}
*{box-sizing:border-box;margin:0;padding:0}
html,body{height:100%}
body{
  background:
    radial-gradient(1100px 700px at 18% -10%, #14251d 0%, transparent 60%),
    radial-gradient(900px 600px at 88% 110%, #1b1030 0%, transparent 62%),
    linear-gradient(160deg, var(--bg) 0%, var(--bg2) 55%, #0a0f14 100%);
  color:var(--ink);
  font:16px/1.55 ui-sans-serif,system-ui,"Segoe UI",Helvetica,Arial,sans-serif;
  display:grid;place-items:center;overflow-x:hidden;
  scrollbar-color:var(--onion-deep) var(--bg2);scrollbar-width:thin;
}
body::-webkit-scrollbar{width:10px}
body::-webkit-scrollbar-track{background:var(--bg2)}
body::-webkit-scrollbar-thumb{background:linear-gradient(var(--onion),var(--onion-deep));border-radius:8px;border:2px solid var(--bg2)}
body::-webkit-scrollbar-thumb:hover{background:var(--onion-hot)}
.aurora{position:fixed;inset:-20%;pointer-events:none;filter:blur(70px);opacity:.5;z-index:0}
.aurora i{position:absolute;border-radius:50%}
.aurora i:nth-child(1){width:46vmax;height:46vmax;left:-8%;top:-12%;background:radial-gradient(circle,#1f4d3a,transparent 65%);animation:drift1 26s ease-in-out infinite alternate}
.aurora i:nth-child(2){width:40vmax;height:40vmax;right:-10%;bottom:-14%;background:radial-gradient(circle,#3b1a63,transparent 65%);animation:drift2 31s ease-in-out infinite alternate}
.aurora i:nth-child(3){width:26vmax;height:26vmax;left:38%;top:52%;background:radial-gradient(circle,#5b21b6,transparent 65%);opacity:.5;animation:drift1 22s ease-in-out infinite alternate-reverse}
@keyframes drift1{from{transform:translate3d(0,0,0) scale(1)}to{transform:translate3d(6vmax,4vmax,0) scale(1.15)}}
@keyframes drift2{from{transform:translate3d(0,0,0) scale(1.1)}to{transform:translate3d(-5vmax,-3vmax,0) scale(.95)}}
.grain{position:fixed;inset:0;z-index:1;pointer-events:none;opacity:.06;mix-blend-mode:overlay}
main{position:relative;z-index:2;width:min(92vw,560px);padding:48px 0 40px;text-align:center}
.eyebrow{letter-spacing:.28em;text-transform:uppercase;font-size:.72rem;color:var(--leaf);font-weight:700}
h1{font-size:clamp(1.6rem,4.6vw,2.3rem);margin:.5rem 0 .4rem;letter-spacing:-.01em}
.lede{color:var(--muted);font-size:.95rem;max-width:44ch;margin:0 auto}
.stage{position:relative;width:min(78vw,380px);aspect-ratio:1/1.12;margin:26px auto 8px}
.stage svg{width:100%;height:100%;display:block;overflow:visible}
#onion{transform-box:fill-box;transform-origin:50% 62%;animation:grow 5s cubic-bezier(.22,.9,.3,1) forwards}
@keyframes grow{from{transform:scale(.78)}to{transform:scale(1)}}
.skin{transform-box:fill-box;transform-origin:50% 62%;animation:pulse 3.2s ease-in-out infinite}
.skin.s2{animation-delay:.25s}.skin.s3{animation-delay:.5s}.skin.s4{animation-delay:.75s}.skin.s5{animation-delay:1s}
@keyframes pulse{0%,100%{transform:scale(1);opacity:.9}50%{transform:scale(1.045);opacity:1}}
.sprout{transform-box:fill-box;transform-origin:50% 100%;animation:sway 4.5s ease-in-out infinite}
@keyframes sway{0%,100%{transform:rotate(-3deg)}50%{transform:rotate(4deg)}}
.ring{stroke-dasharray:942;stroke-dashoffset:942;animation:draw 5s linear forwards}
@keyframes draw{to{stroke-dashoffset:0}}
.spore{animation:rise 7s linear infinite;opacity:0}
.spore:nth-of-type(2){animation-delay:1.1s}.spore:nth-of-type(3){animation-delay:2.3s}
.spore:nth-of-type(4){animation-delay:3.4s}.spore:nth-of-type(5){animation-delay:4.6s}
.spore:nth-of-type(6){animation-delay:5.8s}.spore:nth-of-type(7){animation-delay:.6s}
.spore:nth-of-type(8){animation-delay:3.9s}
@keyframes rise{0%{transform:translateY(0);opacity:0}12%{opacity:.85}80%{opacity:.35}100%{transform:translateY(-240px);opacity:0}}
.halo{animation:breathe 3.2s ease-in-out infinite}
@keyframes breathe{0%,100%{opacity:.5}50%{opacity:.95}}
form{margin-top:10px}
.enter{
  appearance:none;border:1px solid var(--line);cursor:pointer;
  background:linear-gradient(135deg,var(--onion-deep),var(--onion) 55%,var(--onion-hot));
  color:#fff;font-weight:700;font-size:1rem;letter-spacing:.02em;
  padding:.85rem 2.1rem;border-radius:999px;
  box-shadow:0 0 0 0 rgba(168,85,247,.45),0 10px 30px -12px rgba(168,85,247,.6);
  animation:unlock .7s ease 5s forwards,glowring 3.2s ease-in-out 5s infinite;
  opacity:.28;pointer-events:none;transform:translateY(4px);
}
@keyframes unlock{to{opacity:1;pointer-events:auto;transform:translateY(0)}}
@keyframes glowring{0%,100%{box-shadow:0 0 0 0 rgba(168,85,247,.4),0 10px 30px -12px rgba(168,85,247,.6)}50%{box-shadow:0 0 0 10px rgba(168,85,247,0),0 10px 34px -10px rgba(232,121,249,.7)}}
.enter:hover{filter:brightness(1.12)}
.enter:active{transform:scale(.97)}
.enter:focus-visible{outline:2px solid var(--leaf);outline-offset:3px}
.waitline{margin-top:14px;color:var(--muted);font-size:.82rem;letter-spacing:.06em}
.waitline b{color:var(--amber);font-weight:600}
.gate-notice{margin:14px auto 0;max-width:40ch;color:var(--amber);font-size:.88rem;border:1px solid #4a3a17;background:#20180a;border-radius:10px;padding:.55rem .9rem}
.gate-hp{position:absolute;left:-9999px;width:1px;height:1px;opacity:0}
footer{margin-top:30px;color:var(--muted);font-size:.75rem;letter-spacing:.08em}
footer span{color:var(--leaf)}
@media (prefers-reduced-motion: reduce){
  .aurora i,#onion,.skin,.sprout,.spore,.halo{animation:none}
  .ring{animation:none;stroke-dashoffset:0}
  .enter{animation:none;opacity:1;pointer-events:auto;transform:none}
}
</style>
</head>
<body>
<div class="aurora" aria-hidden="true"><i></i><i></i><i></i></div>
<svg class="grain" aria-hidden="true"><filter id="n"><feTurbulence type="fractalNoise" baseFrequency="0.8" numOctaves="2" stitchTiles="stitch"/><feColorMatrix type="saturate" values="0"/></filter><rect width="100%" height="100%" filter="url(#n)"/></svg>
<main>
  <p class="eyebrow">OnionShop · Tor-only</p>
  <h1>One moment at the door.</h1>
  <p class="lede">A five-second pause and a single click keep casual scripts outside the marketplace. People pay nothing but a breath.</p>
  <div class="stage">
    <svg viewBox="0 0 400 448" role="img" aria-label="A layered onion bulb pulsing and growing while a ring completes">
      <defs>
        <radialGradient id="bulb" cx="42%" cy="34%" r="78%">
          <stop offset="0%" stop-color="#f0abfc"/><stop offset="34%" stop-color="#c084fc"/>
          <stop offset="72%" stop-color="#7c3aed"/><stop offset="100%" stop-color="#4c1d95"/>
        </radialGradient>
        <linearGradient id="leafg" x1="0" y1="1" x2="0" y2="0">
          <stop offset="0%" stop-color="#16a34a"/><stop offset="100%" stop-color="#86efac"/>
        </linearGradient>
        <linearGradient id="ringg" x1="0" y1="0" x2="1" y2="1">
          <stop offset="0%" stop-color="#3ddc84"/><stop offset="55%" stop-color="#a855f7"/><stop offset="100%" stop-color="#ffc857"/>
        </linearGradient>
        <filter id="soft" x="-60%" y="-60%" width="220%" height="220%"><feGaussianBlur stdDeviation="14"/></filter>
        <path id="bulbpath" d="M200 96 C 258 128 300 176 300 240 C 300 306 256 352 200 352 C 144 352 100 306 100 240 C 100 176 142 128 200 96 Z"/>
      </defs>
      <circle class="halo" cx="200" cy="244" r="132" fill="#7c3aed" opacity=".55" filter="url(#soft)"/>
      <circle class="ring" cx="200" cy="236" r="150" fill="none" stroke="url(#ringg)" stroke-width="3" stroke-linecap="round" transform="rotate(-90 200 236)"/>
      <g class="spores" fill="#c084fc">
        <circle class="spore" cx="120" cy="330" r="3"/><circle class="spore" cx="268" cy="342" r="2.4"/>
        <circle class="spore" cx="180" cy="352" r="2"/><circle class="spore" cx="300" cy="300" r="2.6"/>
        <circle class="spore" cx="96" cy="286" r="2.2"/><circle class="spore" cx="232" cy="356" r="3"/>
        <circle class="spore" cx="150" cy="310" r="1.8"/><circle class="spore" cx="286" cy="322" r="2"/>
      </g>
      <g id="onion">
        <g class="sprout">
          <path d="M200 96 C 190 66 192 40 200 22 C 208 40 210 66 200 96 Z" fill="url(#leafg)"/>
          <path d="M200 92 C 178 70 168 52 168 34 C 186 46 196 66 200 92 Z" fill="url(#leafg)" opacity=".8"/>
          <path d="M200 92 C 222 70 232 52 232 34 C 214 46 204 66 200 92 Z" fill="url(#leafg)" opacity=".8"/>
        </g>
        <use class="skin s1" href="#bulbpath" fill="url(#bulb)"/>
        <use class="skin s2" href="#bulbpath" fill="none" stroke="#f0abfc" stroke-opacity=".55" stroke-width="2" transform="translate(200 244) scale(.86) translate(-200 -244)"/>
        <use class="skin s3" href="#bulbpath" fill="none" stroke="#e879f9" stroke-opacity=".5" stroke-width="2" transform="translate(200 244) scale(.72) translate(-200 -244)"/>
        <use class="skin s4" href="#bulbpath" fill="none" stroke="#c084fc" stroke-opacity=".45" stroke-width="2" transform="translate(200 244) scale(.58) translate(-200 -244)"/>
        <use class="skin s5" href="#bulbpath" fill="none" stroke="#a855f7" stroke-opacity=".4" stroke-width="2" transform="translate(200 244) scale(.44) translate(-200 -244)"/>
        <path d="M200 352 C 196 366 190 374 182 380 M200 352 C 200 368 200 376 200 384 M200 352 C 204 366 210 374 218 380" stroke="#d8b4fe" stroke-opacity=".6" stroke-width="2" fill="none" stroke-linecap="round"/>
        <ellipse cx="168" cy="188" rx="26" ry="40" fill="#ffffff" opacity=".14"/>
      </g>
    </svg>
  </div>
  <form method="post" action="/gate">
    <input type="hidden" name="csrf_token" value="__CSRF__">
    <input type="hidden" name="gate_token" value="__TOKEN__">
    __HONEYPOT__
    <button class="enter" type="submit">Enter the marketplace</button>
  </form>
  __NOTICE__
  <p class="waitline">the ring completes in <b>five seconds</b> · then one click</p>
  <footer>no javascript · <span>your session stays anonymous</span> · verify the onion address</footer>
</main>
</body>
</html>`
