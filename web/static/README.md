# OnionShop design system

- All presentation assets are local and shared uniformly; do not add scripts, third-party fonts, or CDN links.
- Use semantic landmarks, clear heading hierarchy, explicit form labels, visible keyboard focus, responsive layouts, and reduced-motion support.
- Keep product copy and user content as plain text; URLs remain inert. `html/template` escaping is mandatory.
- Forms remain standard POST/GET forms and include CSRF/CAPTCHA/honeypot requirements from `AGENTS.md`.
- The stylesheet currently relies on inline styles in some legacy templates; retain `style-src 'unsafe-inline'` until all inline style attributes are removed and checked. Do not tighten CSP prematurely.

## Tooltips (U-32)
`partials_tooltip.html` + `.tip/.tip-bubble` in shop.css: CSS-only (hover/focus/tap), `role=tooltip` + `aria-describedby`, reduced-motion aware. Copy lives in `internal/server/tooltips.go`. Header triggers use `.tip-below` (open downward); <=620px bubbles become a fixed top toast.
