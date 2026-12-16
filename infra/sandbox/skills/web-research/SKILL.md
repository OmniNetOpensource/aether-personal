---
name: Web Research
description: Search Google via Serper, extract focused or full text from web pages via Parallel, or fetch public web/API endpoints directly from Bash when gathering up-to-date facts, documentation, or news.
---

# Web Research Skill

Use this workflow for general web search and reading public webpages. Credentials for Serper (`X-API-KEY`) and Parallel (`x-api-key`) are injected automatically by the sandbox egress gateway on HTTPS port 443—**do not pass fake keys or look for API key env vars**.

## 1. Search Google (Serper)
Run `POST https://google.serper.dev/search` with JSON body `{"q": "<query>"}` (optional `num`, `gl`, `hl`):

```bash
curl -fsSL -X POST "https://google.serper.dev/search" \
  -H "Content-Type: application/json" \
  -d '{"q":"PostgreSQL 18 release notes","num":10}' | jq '.organic[:8] | map({title, link, snippet})'
```

- Batch multiple sub-queries concurrently in Python (`concurrent.futures.ThreadPoolExecutor`) when researching multi-faceted topics.
- Always open and read the actual target page before citing details—never rely solely on search snippets.

## 2. Extract Webpage Content (Parallel)
Run `POST https://api.parallel.ai/v1/extract` for articles, docs, reports, or JS-heavy public pages:

- **Focused extraction** (recommended for long pages):
```bash
curl -fsSL -X POST "https://api.parallel.ai/v1/extract" \
  -H "Content-Type: application/json" \
  -d '{
    "urls": ["https://example.com/report"],
    "objective": "Extract pricing tiers and rate limits",
    "advanced_settings": {
      "full_content": false,
      "excerpt_settings": {"max_chars_per_result": 12000},
      "fetch_policy": {"max_age_seconds": 600, "timeout_seconds": 60, "disable_cache_fallback": true}
    }
  }'
```
- **Full page extraction**: omit `objective` and set `"full_content": true`.
- For plain static endpoints (GitHub raw files, RSS/JSON feeds, plain text docs), direct `curl -fsSL` or Python `urllib` is faster and cheaper.
- For Chinese social/video/e-commerce platforms (WeChat, Xiaohongshu, Douyin, Bilibili, YouTube, Reddit, X, Taobao, JD, Xianyu), use the `social-search` or `shopping` skill instead.
- For interactive pages requiring clicks, scrolling, or login, use the `agent-browser` skill.

## 3. Inspecting Web Images
- Download an image directly into `$DISPLAY_DIR` (e.g. `curl -fsSL "<url>" -o "$DISPLAY_DIR/chart.png"`) so the backend inspects and feeds it back to you (up to 4 images per Bash call, <= 20 MiB each).

## 4. Verification & Citation Hygiene
- When a deciding fact is missing, blocked, or times out on the first source, switch extraction method (Parallel extract, official/primary site, or refined queries) until the key fact is verified—do not ship half-investigated "unconfirmed" placeholders or filler disclaimers that do not change the conclusion.
- Cite concrete source URLs inline where claims come from.
- Never paste raw multi-thousand-line HTML into stdout; filter and summarize with `jq` or Python first.
