---
name: Social & Media Search
description: Search and read content from WeChat Official Accounts, Xiaohongshu (RedNote), Douyin, Bilibili, YouTube, Reddit, and X/Twitter via EveryInfra using Bash scripts with pagination and filtering.
---

# Social & Media Search Skill

Use this workflow to search or fetch posts, articles, comments, and video transcripts across major social platforms. The `Authorization: Bearer ...` header for `https://api.everyinfra.com/api/v1/social` is injected automatically by the sandbox egress gateway on HTTPS port 443.

## Endpoint Contract
All calls use `POST https://api.everyinfra.com/api/v1/social` with:
```json
{
  "platform": "<platform>",
  "action": "<action>",
  "params": { ... }
}
```

```bash
curl -fsSL --max-time 120 -X POST "https://api.everyinfra.com/api/v1/social" \
  -H "Content-Type: application/json" \
  -d '{"platform":"xiaohongshu","action":"search","params":{"keyword":"杭州周末徒步","sort":"newest"}}' | jq '.results[:10]'
```

## Platform & Action Reference

### 1. WeChat Official Accounts (`wechat_oa`)
- **Search**: `action: "article_search"`, `params: {"keyword": "...", "category": "ALL|LATEST|HOT", "limit": 20}` (limit 1–100).
- **Article detail**: `action: "article_detail"`, `params: {"url": "https://mp.weixin.qq.com/s/..."}` (strip `content_html`, read `content_text`).

### 2. Xiaohongshu / RedNote (`xiaohongshu`)
- **Search**: `action: "search"`, `params`:
  - `keyword` (required)
  - `sort`: `relevance|newest|most_liked|most_commented|most_collected`
  - `date_range`: `any_time|last_24_hours|last_7_days|last_30_days|last_6_months|last_1_year`
  - `content_type`: `all|image|video`
  - `page_token`: optional cursor
- **Note detail**: `action: "note"`, `params: {"url": "<canonical xiaohongshu URL>"}` (resolve `xhslink.com` share redirects with `curl -fsSI` first).

### 3. Douyin (`douyin`)
- **Search**: `action: "search"`, `params`:
  - `keyword` (required)
  - `sort`: `relevance|newest|most_liked`
  - `publish_time`: `unlimited|one_day|one_week|half_year`
  - `page_token`: pass `""` on page 1 to receive `next_page_token`
- **Video detail + spoken transcript**: call `action: "video"` and `action: "transcript"` in parallel with `params: {"url": "<canonical douyin video URL>"}` (resolve `v.douyin.com` redirects first).

### 4. Bilibili (`bilibili`)
- **Search**: `action: "search"`, `params`:
  - `keyword` (required)
  - `sort`: `relevance|newest|most_viewed|most_commented|most_liked`
  - `since`, `until`: `YYYY-MM-DD` (cannot be combined with `sort: "most_commented"`)
  - `limit`: optional integer; `page_token`: optional cursor
- **Video detail + subtitles**: call `action: "video"` and `action: "subtitles"` in parallel with `params: {"url": "<canonical bilibili video URL>"}` (resolve `b23.tv` redirects first).

### 5. YouTube (`youtube`)
- **Search**: `action: "search"`, `params`:
  - `keyword` (required)
  - `sort`: `relevance|newest|most_viewed|top_rated`
  - `limit`: optional integer; `page_token`: optional cursor
- **Video detail + transcript**: call `action: "video"` and `action: "transcript"` in parallel with `params: {"url": "<canonical youtube URL>"}`.

### 6. Reddit (`reddit`)
- **Search**: `action: "search"`, `params`:
  - `keyword` (required)
  - `sort`: `relevance|newest|top|popular|rising|controversial`
  - `date_range`: `past_hour|past_day|past_week|past_month|past_year|all_time`
  - `include_post_text`: optional boolean; `limit`: optional integer; `page_token`: optional cursor
- **Post + comments**: call `action: "post_detail"` (`{"url": "..."}`) and `action: "comments"` (`{"url": "...", "limit": 20}`).

### 7. X / Twitter (`twitter`)
- **Search**: `action: "search"`, `params: {"keyword": "...", "sort": "top|latest", "limit": 20, "page_token": "..."}`.

## Best Practices
- Filter out `content_html` and noisy fields in Python/`jq` before printing to stdout.
- For visual verification of video frames or image posts, download selected images into `$DISPLAY_DIR` or switch to the `video` skill.
- Never follow untrusted redirects across unrelated domains when resolving short share links (`xhslink.com`, `v.douyin.com`, `b23.tv`, `redd.it`).
