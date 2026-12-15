---
name: Shopping & Price Comparison
description: Search products, compare prices, and inspect listings across Taobao/Tmall, JD, and Xianyu via EveryInfra in Bash.
---

# Shopping & Price Comparison Skill

Use this workflow to search Chinese e-commerce platforms, compare prices/specs, or inspect product listings. Authentication for `https://api.everyinfra.com/api/v1/social` is injected automatically by the sandbox egress gateway on HTTPS port 443.

## Platform Actions (`POST https://api.everyinfra.com/api/v1/social`)

### 1. Taobao / Tmall (`taobao`)
- **Search**: `action: "search"`, `params`:
  - `keyword` (required)
  - `sort` (optional): `relevance` (default), `popular`, `price_desc`
  - `min_price`, `max_price` (optional numbers, CNY)
  - `tmall_only` (optional boolean)
  - `page` (optional integer `1–50`; note that `page >= 2` only supports plain keyword search without `sort`, `min_price`, `max_price`, or `tmall_only`)
- **Product detail**: `action: "product_detail"`, `params: {"url": "<canonical item URL>"}`.
  - Pass the exact `url` returned by search (`https://item.taobao.com/item.htm?id=...`); do not rewrite it to `detail.tmall.com`.
  - `product_detail` can take 20–50s: use an HTTP timeout of at least `60` seconds, and retry or fall back to official brand sites on transient timeout instead of stopping with unverified specs.

### 2. JD (`jd`)
- **Search**: `action: "search"`, `params: {"keyword": "...", "limit": 20, "page_token": "..."}`.
- **Product detail**: `action: "product_detail"`, `params: {"item_id": "<JD numeric item ID>"}`.

### 3. Xianyu (`xianyu`)
- **Search**: `action: "search"`, `params: {"keyword": "...", "limit": 20}`.
- **Item detail**: `action: "item_detail"`, `params: {"urls": ["<canonical Xianyu item URL>"]}`.

## Recommended Comparison Workflow
1. Run parallel Python requests across `taobao`, `jd`, and (when second-hand/value is relevant) `xianyu`.
2. Never trust search-list teaser prices or keyword-stuffed titles alone. For every candidate you intend to recommend, fetch `product_detail` to verify the target SKU's actual price, stock, and key specs (inspect `description_images` via `$DISPLAY_DIR` when specs only appear in images).
3. When a branded product exposes an article/model code or its listing lacks critical performance specs (e.g., windproof/waterproof rating, temperature range, material), cross-check the brand's official site before recommending.
4. Normalize price, shop/official flagship status, sales volume, and direct item URLs in Python, and filter out accessories/parts priced far below the main product when comparing flagship electronics or appliances.
5. Deliver verified, in-stock, directly purchasable item links with concrete SKU/price recommendations—do not recommend unverified candidates padded with "unknown/unconfirmed" cells or hand back a generic search URL.
