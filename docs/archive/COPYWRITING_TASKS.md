> **Archived 2026-12-10.** Historical backlog/spec, superseded by `STATUS.md` (consolidated report) and `PRODUCTION_READINESS.md` (live pre-mainnet checklist). Open verification items were carried into PRODUCTION_READINESS.md; nothing here is authoritative anymore.

# COPYWRITING OVERHAUL — Implementation Spec for AI Coding Agent

## 0. Mission

Rewrite user-facing copy across `web/templates/*.html`, a few Go string
literals, and `web/static/shop.css`. Current copy is **dull and vague**
("A calmer way to trade", "thoughtfully built for Tor"). The rewrite must be:

1. **Fun** — dry, confident wit with an onion/grow metaphor. Never cringe,
   never emoji, never exclamation-mark spam. Think "a clever human wrote this".
2. **Differentiator-first** — every hero/major page must state at least one of
   the six real selling points (see §1). These are facts verified in code;
   do NOT invent new claims.
3. **Concrete over abstract** — replace adjectives ("thoughtful", "calmer")
   with numbers and nouns ("zero JavaScript", "12 hours", "3 confirmations").

## 1. Verified product facts (use ONLY these claims)

| Fact | Source of truth |
|---|---|
| No email/phone required — username + password only | `page_register.html`, no email column |
| Monero (XMR) escrow on every order | `internal/server/escrow.go` |
| Rate locked at order creation; later market moves don't change it | `page_pay.html` `.LockedRate` |
| Zero JavaScript, server-rendered, works on slow Tor | CSP/no-JS design; maintenance footer already says "no javascript" |
| Anti-phishing personal phrase shown before password field at login | `page_login.html` two-step flow |
| PGP-encrypted delivery instructions; site cannot read them | `page_account.html`, `page_help.html` item 4 |
| Payment window = 12 hours; detection after 3 confirmations | `payment_poller.go`, `XMR_CONFIRMATIONS_REQUIRED` default 3 |
| Auto-release = shipping ETA + 3-day inspection buffer (disputes pause it) | `order_actions.go` `escrowGraceDays = 3` |
| Reputation tiers Newcomer→Bronze→Silver→Gold→Platinum→Diamond from settled volume | `tiers.go` |
| Overpayments auto-refund to buyer's refund address; large excess held for operator | `overpay_store.go`, `page_pay.html` |
| Vendor registration fee (one-time XMR, admin-settable, may be 0) + admin approval | `page_vendor_fee.html` |

BANNED phrases (do not introduce): "safe", "secure" as bare marketing words,
"anonymous guaranteed", "untraceable", "legal/illegal", any promise the code
doesn't enforce. Do not name what is sold. Keep tone neutral about goods.

## 2. Voice rules

- Sentence length: ≤ 20 words in ledes. Fragments allowed for punch.
- Second person ("you"), active voice.
- Wit devices that are ON-brand: onion/growing puns ("peel back", "in season"),
  slowness-as-feature ("loads faster than your excuse"), privacy-as-luxury.
- Safety copy stays dead serious — humor is for marketing surfaces
  (home, catalog, register, vendor apply), NEVER for phishing warnings,
  error states, payment amounts, or dispute language.
- Preserve all HTML structure, classes, template actions (`{{...}}`), ids,
  names, attributes. Replace TEXT NODES only, unless a task says otherwise.

## 3. Global constraint checklist (apply to every edit)

- [ ] All `{{if}}/{{range}}/{{template}}` lines untouched.
- [ ] No copy change alters meaning of form validation hints that mirror
      server-side limits (username 3–32 chars, password ≥10, shop name 3–60,
      textarea max 2000). Numbers must stay exact.
- [ ] `grep -rn "thoughtfully\|calmer\|quieter\|at your own pace" web/` returns
      zero matches when done.
- [ ] After edits run: `go build ./... && go test ./internal/server/ -run Template -count=1`
      (and full `go test ./...` if time allows). No Go tests assert on the
      marketing strings below (verified), but header/error strings in §5 ARE
      asserted indirectly by handler tests — those tasks flag risk explicitly.

---

## TASK 1 — Homepage hero (`web/templates/page_home.html`)

**Problem:** "A marketplace, thoughtfully built for Tor." says nothing a
competitor couldn't claim. Lede lists features flatly. Hero card is a scold.

**Replace line 7 content (keep markup/classes):**

- eyebrow: `Private by design` → **`No email. No scripts. No excuses.`**
- h1: `A marketplace, thoughtfully built for Tor.` →
  **`Shop like nobody's watching. Because nobody is.`**
- lede: → **`Independent vendors, Monero escrow, and a storefront so lean it
  ships zero JavaScript. Your inbox stays out of it — sign up with just a
  username.`**
- Buttons unchanged (`Create an account` / `Sign in`).

**Hero card (line 8)** — keep the warning, add one fun line first:
- `<strong>Before you begin</strong>` → `<strong>Two rules of the road</strong>`
- body → **`Verify the full onion address through a channel you trust — we
  never email links. And read listings carefully: reviews grow slowly, like
  the good stuff.`**

**New element:** between lede and buttons insert a differentiator strip:

```html
<ul class="hero-points" aria-label="Why OnionShop">
  <li>Monero escrow on every order</li>
  <li>Zero JavaScript, tracker-free</li>
  <li>No email, ever</li>
  <li>Anti-phishing personal phrase</li>
</ul>
```

## TASK 2 — CSS for hero strip (`web/static/shop.css`)

After the `.hero-card strong{...}` rule (~line 297) add:

```css
.hero-points{list-style:none;display:flex;flex-wrap:wrap;gap:.5rem;padding:0;margin:var(--s4) 0}
.hero-points li{border:1px solid var(--line-strong);border-radius:var(--r-pill);
  padding:.3rem .7rem;font-size:.82rem;color:var(--text-dim)}
.hero-points li::before{content:"◆ ";color:var(--onion);font-size:.7em}
```

## TASK 3 — Catalog home hero (`web/templates/page_catalog_home.html`)

**Problem:** "A quieter way to shop" / "Independent shops. One thoughtful
marketplace." — vague. Search placeholder is generic.

- line 8 eyebrow: → **`Fresh picks daily-ish`**
- line 9 h1: → **`Small shops. Serious privacy.`**
- line 10 lede: → **`Browse independent vendors, compare listings without a
  single cookie popping up, and pay in Monero held safely in escrow.`**
- line 14 placeholder: → `Search listings — or browse like it's a market stall`
  (keep maxlength/attrs).
- Hero card (lines 20–22):
  - eyebrow `Privacy by design` → **`Built for the slow lane (on purpose)`**
  - strong: keep `Server-rendered. No JavaScript.`
  - muted p: → **`One plain HTML page per click. It loads fast on Tor, works
    with images off, and gives trackers nothing to chew on.`**
- line 37 section heading `Community favorites` + span `Based on completed
  sales` → heading **`Standing ovations`**, span **`Ranked by completed sales`**
- line 51 vendor callout: `Have something to offer?` →
  **`Got stock worth shilling? Vendor spots are open.** (link text unchanged)

## TASK 4 — Register page (`web/templates/page_register.html`)

**Problem:** "A calmer way to trade." Password advice emphasizes length-only
while ignoring the site's passphrase-friendly Argon2 hashing; notice is bland.

- line 7:
  - eyebrow `Join the marketplace` → **`Two fields. That's the whole form.`**
  - h1: → **`Sign up with a username. That's it.`**
  - lede: → **`No email, no phone, no confirmation links lurking in a
    mailbox someone else owns. Pick a memorable username and a password
    worth its salt — literally, we salt heavily.`**
  - notice strong `Privacy first` → **`What we never ask for`**; body →
    **`Email. Phone. Real name. What you send us stays between your
    browser, our onion service, and the vendor you choose. Store your
    password somewhere you trust — there is no reset link to click.`**
- line 12 password help: `Use a unique password with at least 10 characters.` →
  **`Long beats clever: four random words (25+ characters) crush it. Minimum
  10 either way, and never reuse one.`** (keep minlength=10 attribute)
- line 11 username help: keep charset rule, add flavor: →
  **`3–32 lowercase letters, digits, or underscores. It's your public shop-front name, so pick one you'd say out loud.`**

## TASK 5 — Login page (`web/templates/page_login.html`)

**Problem:** Intro is fine safety-wise but reads like a terms update. Step 2
phrase banner could sell the feature harder.

- line 7:
  - eyebrow `Welcome back` → **`Back for more?`**
  - h1 `Sign in securely.` → **`Prove it's you. Prove it's us.`**
  - lede: keep both requirements but tighten: →
    **`Tor Browser only. Check the onion address, check your personal
    phrase, then type the password — in that order.`**
  - notice strong `Safety reminder` → **`The phrase trick`**; body →
    **`Enter your username first: your anti-phishing phrase appears above
    the password field. No phrase, wrong phrase, or a link dragged you
    here? Close the tab and report the address. We will never message you
    a login link.`**
- line 13 phrase-present banner body: append one sentence →
  **`Seeing your phrase means you're at the real OnionShop — fakes can't know it.`**
- line 13 no-phrase variant: → **`No personal phrase yet — set one under
  Settings & Security right after signing in. It takes ten seconds and
  kills an entire scam category.`**
- Buttons `Continue` / `Sign in` unchanged.

## TASK 6 — Product page nudge (`web/templates/page_product.html`)

- line 21 `Confirm product details and seller information before placing an
  order.` → **`Read the listing twice, buy once. Ratings and dispatch times
  live just below.`**
- Add-to-cart button label: `Add to Cart` → **`Add to cart`** (sentence case,
  consistency) — also update `/cart` heading `Your Cart` → `Your cart` and
  checkout summary casing where trivial.

## TASK 7 — Checkout (`web/templates/page_checkout.html`)

**Problem:** Refund-address label buries the stakes; success flash is robotic.

- line 20 label: → **`Refund XMR address — where your money bounces back to
  if an order is refunded. Double-check it character by character; a wrong
  address loses the coins.`**
- line 21 placeholder: → `paste your XMR address and re-read it back`
- line 66–69 lede: → **`Anything the vendor needs to get this to you — e.g. a
  PGP key for digital goods. This text is encrypted to the vendor's key;
  even we can't read it. Don't include personal identifying information.`**
- line 14 success heading `Order Placed Successfully!` → **`Order placed.
  The clock is ticking.`**
- line 15 body: → **`You have 12 hours to pay — send the exact Monero amount
  to your order's private address and escrow takes it from there. Track
  everything on your Orders page.`**

## TASK 8 — Pay page (`web/templates/page_pay.html`)

**Problem:** Line 20 is a 50-word run-on explaining overpay policy. Also the
30-second auto-refresh (line 28) is invisible to the user.

- Split line 20 into a list:

```html
<p class="muted">Send exactly {{fmtXMR .Order.XmrPiconero}} XMR in a single transfer.</p>
<ul class="form-help">
  <li>Sent too much? Small excesses auto-refund to your refund address; larger ones wait for an operator.</li>
  <li>Sent too little? No penalty — the outstanding balance above updates once the chain catches up.</li>
</ul>
<p class="form-help"><span class="eyebrow">Heads up</span> This page quietly reloads every 30 seconds — that's it checking the blockchain, not a glitch.</p>
```

- line 8 lede: → **`Send the exact amount to this order's private address.
  We spot your payment automatically after 3 confirmations and slide it
  into escrow.`**

## TASK 9 — Vendor apply (`web/templates/page_vendor_apply.html`)

**Problem:** "Approval grants you vendor privileges" — bureaucratic snooze.

- eyebrow `Vendor Application` → **`Set up stall`**
- h1 `Become a Vendor` → **`Run a shop, not a mailing list.`**
- lede: → **`Tell us your shop name. An admin reviews it, you pay a one-time
  Monero fee, and your stall opens. No forms about your day job.`**
- pending notice: → **`Your application is in the queue. Decisions land on
  this page — and in your Messages — when an admin gets to you.`**
- Button `Submit Application` → `Submit application`

## TASK 10 — Help center (`web/templates/page_help.html`)

- line 9 lede: → **`Everything about how this place works, end to end. Pick
  the guide for what you're doing — each takes about five minutes.`**
- Buyer card p (line 14): keep arrow flow, prefix **`The short version: `**
- line 32 heading `The short version` → **`Five things to know`**
- Status table rows: shorten "Meaning" cells to plain-English:
  - awaiting_payment → `Created, unpaid — 12-hour fuse lit`
  - in_escrow → `Paid. Money sits in escrow, not the vendor's pocket`
  - shipped → `On its way. Inspect, release, or dispute`
  - disputed → `A moderator has eyes on it`
  - released → `Done and dusted — vendor paid, review unlocked`
  - refunded → `Coins returned to your refund address`
  - cancelled → `Expired unpaid. Nothing left your wallet`

## TASK 11 — Error page (`web/templates/page_error.html`)

**Problem:** "System Status" eyebrow mislabels errors; 405 copy is HTTP-nerd
jargon; layout error banner is stiff.

- line 8 eyebrow `System Status` → **`Somewhere a pipe burst`**
- 405 paragraph (line 20): → **`That action isn't allowed here. If you got
  this from a link, the link is stale — head back to the marketplace.`**
- 500 paragraph: → **`Something broke on our side and the alarm went off.
  Give it a minute and try again.`**
- 403/404: keep meaning, add warmth: 404 → **`Nothing here — the listing may
  have been pulled by its vendor, or the link mistyped. Onion addresses
  don't autocorrect.`**

## TASK 12 — Layout chrome (`web/templates/layout.html`)

- Footer (line 128): →
  **`Help · OnionShop · Tor Browser only · Verify the full onion address
  before signing in — we never send you links.`**
- Error banner strong (line 122): `We couldn't finish that step` →
  **`Hold up — that didn't work`**
  ⚠️ RISK: grep tests for this string first
  (`grep -rn "couldn't finish that step" --include=*_test.go internal/`);
  currently untested, but re-run `go test ./internal/server/` after changing.
- Currency label `Prices in` → keep (clear, functional).

## TASK 13 — Empty states (`partial_products.html`, `page_search.html`, `page_cart.html`)

- `partial_products.html` empty block: →
  `<h3>Nothing in this basket</h3><p class="muted">Try fewer words, a
  different spelling, or wander a category — half the fun is browsing.</p>`
  (keep the Browse marketplace button)
- `page_cart.html` empty: `Your cart is empty.` → **`Your cart is empty —
  tragically understocked.`** (keep button)

## TASK 14 — Server-side strings (`internal/server/auth_handlers.go`)

- line 595 flash: `Account created — you can log in now.` →
  **`Account created. Set your anti-phishing phrase first thing in
  Settings & Security — then log in.`**
- line 628 `const badCreds = "invalid username or password"` →
  **DO NOT CHANGE** (security-neutral enumeration defense; tests may match).
- line 676 `"login failed, please try again"` → leave (transient-error path).

## TASK 15 — Maintenance page (`internal/server/maintenance.go`)

Inside the `maintenancePage` const (already charming — light touch only):

- h1: `Sorry — we are doing site maintenance.` →
  **`We're repotting the onion.`**
- lede: → **`The marketplace is paused for a short while. Escrow is untouched,
  payments keep confirming, and no action is needed from you. Come back
  once the soil settles.`**
- Actions: `Try again` → **`Try again now`**
- footer: `no javascript · escrow funds are untouched · verify the onion
  address` → keep verbatim (it's the best line on the site).

⚠️ Check `grep -rn "under maintenance\|repotting" --include=*_test.go internal/`
— some maintenance tests assert on status codes, not prose, but verify.

---

## 4. Acceptance criteria

1. Every changed file renders: `go vet ./... && go test ./... -count=1` green.
2. Banned/vague phrases gone repo-wide (see §3 grep).
3. All six differentiators appear on ≥2 pages each: no-email signup,
   XMR escrow, zero JS, rate lock, personal phrase, PGP delivery.
4. No numeric limit (10, 3–32, 3–60, 2000, 12 hours, 3 confirmations,
   30 seconds) was altered or removed.
5. Humor absent from: phishing warnings, payment amounts/addresses,
   dispute flows, error banners' actionable parts.
6. Diff touches text nodes + the CSS block in Task 2 only; zero changes to
   routing, handlers logic, or template control flow (except the two
   structural HTML additions in Tasks 1 and 8).

## 5. Suggested commit split

- `feat(ui): punchier hero copy + differentiator strip (home, catalog)`
- `feat(auth): register/login copy sells no-email + phrase features`
- `feat(checkout): clarify refund address, overpay policy, refresh behavior`
- `fix(copy): plain-english error/help/vendor pages`
- `chore(i18n): maintenance + flash message tone pass`
