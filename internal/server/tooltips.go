package server

// tooltipCopy is the single registry of explanatory micro-copy (U-32).
// Tooltips are CSS-only (CSP forbids scripts): hover, keyboard focus and tap
// all reveal the same bubble, and screen readers get it via aria-describedby.
var tooltipCopy = map[string]map[string]string{
	"phrase":         {"pos": "below", "label": "About your anti-phishing phrase", "text": "Your personal anti-phishing phrase. Only the real site knows it — if it is missing or wrong after signing in, you are on a fake site. Leave immediately."},
	"tier":           {"pos": "below", "label": "About buyer tiers", "text": "Your tier grows with completed orders and reviews. Higher tiers unlock larger escrow limits and faster dispute handling."},
	"fx":             {"pos": "below", "label": "About prices and the rate feed", "text": "Prices display in your chosen currency but settle in Monero at the rate locked when the order is created. This note shows how fresh that rate is."},
	"escrow":         {"label": "About Monero escrow", "text": "Your Monero is held by the market, not the vendor. It reaches the vendor only when you confirm delivery, or returns to you if a dispute rules in your favour."},
	"ratelock":       {"label": "About the locked rate", "text": "The XMR amount is fixed at checkout for the payment window. Later market moves never change what you owe."},
	"release":        {"label": "About confirming delivery", "text": "Confirming delivery releases the escrowed Monero to the vendor. Only confirm once you have received and checked your order."},
	"dispute":        {"label": "About disputes", "text": "Open a dispute inside the protection window if an order never arrives or is not as described. Escrow stays frozen until staff resolve it."},
	"unlocked":       {"label": "About unlocked vs locked balance", "text": "Unlocked balance can be withdrawn or spent now. Locked balance is escrow or awaiting confirmations and becomes available automatically."},
	"confirmations":  {"label": "About confirmations", "text": "Monero payments need blockchain confirmations before they count. More confirmations means stronger protection against reversals."},
	"vendorfee":      {"label": "About the registration fee", "text": "A one-time fee activates your vendor account and listing tools. It is held in escrow like any order and returned if your application is rejected."},
	"maintenance":    {"label": "About maintenance mode", "text": "Pauses the marketplace for everyone except admins. Visitors see a status page; escrow and existing orders are untouched."},
	"breaker_trip":   {"label": "About the trip threshold", "text": "If the XMR/USD price moves by at least this percentage inside the window, trading pauses automatically with a customer-friendly notice."},
	"breaker_resume": {"label": "About the resume threshold", "text": "Trading resumes only after the move stays below this lower percentage for the required calm ticks — it prevents flip-flopping."},
	"breaker_window": {"label": "About the window", "text": "How far back price quotes are compared. Shorter windows react faster; longer windows ignore brief spikes."},
	"breaker_calm":   {"label": "About calm ticks", "text": "Consecutive calm evaluations required before auto-resume. Higher values mean a longer, steadier cooldown."},
	"alerts_sev":     {"label": "About alert severity", "text": "critical = money integrity at risk, reconcile now. high = operational failure needing attention. info = noteworthy but safe."},
	"claim":          {"label": "About claiming tickets", "text": "Claiming assigns the ticket to you so two operators never answer the same customer. Replies auto-claim unassigned tickets."},
	"pgp2fa":         {"label": "About PGP two-factor", "text": "A second factor encrypted to your PGP key. Only someone holding your private key can decrypt the challenge and finish signing in."},
	"backupcodes":    {"label": "About backup codes", "text": "Single-use recovery codes for when your second factor is unavailable. Each code works once; store them offline."},
}

func tipArgs(key string) map[string]string {
	m, ok := tooltipCopy[key]
	if !ok {
		return map[string]string{}
	}
	out := map[string]string{"Key": key, "Label": m["label"], "Text": m["text"], "Pos": m["pos"]}
	return out
}
