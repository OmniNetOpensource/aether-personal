---
name: Agent Browser
description: Start and control the persistent Chrome browser in the sandbox via agent-browser for dynamic websites, interactive workflows, visual screenshots to $DISPLAY_DIR, and secure credential autofill via aether browser fill.
---

# Agent Browser Skill

Use this workflow when a webpage requires real browser rendering, interactive clicks/forms, persistent login cookies, or visual verification. Always read `/opt/aether/agent-browser-skills` (via `agent-browser skills get core`) if you need advanced `agent-browser` flags.

## 1. Start or Reuse Persistent Chrome
Chrome runs on `127.0.0.1:9222` backed by `/mnt/workspace/browser-profile` (cookies and sessions persist across turns). Starting it is idempotent:

```bash
/opt/aether/start.sh browser
```

## 2. Core Browser Loop
`AGENT_BROWSER_CONFIG=/opt/aether/agent-browser.json` is pre-injected into Bash.

```bash
# Navigate and wait for initial load
agent-browser open "https://example.com"
agent-browser wait --load domcontentloaded

# Inspect interactive elements (@e1, @e2, ...)
agent-browser snapshot -i

# Interact using element refs from the latest snapshot
agent-browser click @e5
agent-browser fill @e2 "search term"
agent-browser press Enter
agent-browser wait --load domcontentloaded
```

- Always re-run `agent-browser snapshot -i` after navigation or major DOM changes before clicking new refs.
- Keep snapshots compact (`-i` for interactive elements, or target specific selectors).

## 3. Visual Inspection via `$DISPLAY_DIR`
Take screenshots directly into `$DISPLAY_DIR` so the backend feeds them back to you after Bash exits `0`:

```bash
agent-browser screenshot "$DISPLAY_DIR/page.png"
# Full-page capture when needed:
agent-browser screenshot --full "$DISPLAY_DIR/full.png"
```

- Keep previews to at most 4 images per Bash call.

## 4. Secure Website Login (Never Handle Raw Passwords)
1. Check whether the user already saved a credential for this domain:
   `aether credential list --site "example.com"`
2. If none exists, ask the user via the secure credential drawer and stop waiting for their reply:
   `aether credential request --site "example.com" --site-name "Example" --reason "Sign in to check your order status"`
3. Once a `credential_id` exists and the login form is visible (`agent-browser snapshot -i`):
   `aether browser fill --credential-id "<uuid>" --username-ref @e1 --password-ref @e2 --submit-ref @e3`
   - The backend verifies the active page domain and password field type before filling directly into Chrome—passwords never enter Bash env, stdout, or model context.
4. For SMS codes, QR scans, CAPTCHAs, or 2FA challenges, take a screenshot if helpful or ask the user directly; never attempt to bypass CAPTCHAs or anti-bot gates.
