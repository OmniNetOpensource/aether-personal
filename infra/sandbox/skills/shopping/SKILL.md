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

### 2. JD (`jd`)
- **Search**: `action: "search"`, `params: {"keyword": "...", "limit": 20, "page_token": "..."}`.
- **Product detail**: `action: "product_detail"`, `params: {"item_id": "<JD numeric item ID>"}`.

### 3. Xianyu (`xianyu`)
- **Search**: `action: "search"`, `params: {"keyword": "...", "limit": 20}`.
- **Item detail**: `action: "item_detail"`, `params: {"urls": ["<canonical Xianyu item URL>"]}`.

## Recommended Comparison Workflow
1. Run parallel Python requests across `taobao`, `jd`, and (when second-hand/value is relevant) `xianyu`.
2. Normalize price, shop/official flagship status, sales volume, and direct item URLs in Python.
3. Filter out accessories/parts priced far below the main product when comparing flagship electronics or appliances.
4. Present a concise comparison table with verified prices, key differences, and clickable product links.
