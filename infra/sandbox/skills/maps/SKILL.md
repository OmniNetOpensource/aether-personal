---
name: Maps & Routing (Amap)
description: Search places/POIs, reverse-geocode coordinates, and plan driving, walking, cycling, or public transit routes in China via the backend Amap credential proxy.
---

# Maps & Routing Skill

Use this workflow for POI search, nearby search, coordinate reverse-geocoding, and route planning in China. Real Amap keys never enter the sandbox; call the backend transparent proxy using `$AETHER_API_URL` and the short-lived `$AMAP_TOKEN` (injected automatically only when both the backend callback URL and `AMAP_API_KEY` are configured).

## Allowed Endpoints (`GET $AETHER_API_URL/api/agent/v1/amap<path>`)
Always pass `-H "Authorization: Bearer $AMAP_TOKEN"`. Do **not** pass `key`, `sig`, `callback`, or `output` query parameters, and do **not** send duplicate query parameter keys (the proxy injects `key`, forces JSON, and rejects duplicates).

| Path | Purpose | Key Query Params |
|---|---|---|
| `/v5/place/text` | Keyword POI search | `keywords`, `region`, `city_limit=true`, `page_size`, `show_fields=business,navi` |
| `/v5/place/around` | Nearby POI search | `location=lng,lat`, `keywords`, `radius` (meters), `page_size`, `show_fields=business` |
| `/v3/geocode/regeo` | Reverse geocode (`lng,lat` → address & `citycode`) | `location=lng,lat` |
| `/v5/direction/driving` | Driving route | `origin=lng,lat`, `destination=lng,lat`, `show_fields=cost,polyline` |
| `/v5/direction/walking` | Walking route | `origin=lng,lat`, `destination=lng,lat`, `show_fields=cost` |
| `/v5/direction/bicycling` | Cycling route | `origin=lng,lat`, `destination=lng,lat`, `show_fields=cost` |
| `/v5/direction/transit/integrated` | Public transit / subway / bus route | `origin=lng,lat`, `destination=lng,lat`, `city1=<citycode>`, `city2=<citycode>`, `show_fields=cost` |

## Example Commands
Use `curl -G --data-urlencode` or Python `urllib.parse.urlencode` so Chinese parameters are cleanly URL-encoded:

```bash
# 1. Search POI to get exact lng,lat coordinates
curl -fsSL -G "$AETHER_API_URL/api/agent/v1/amap/v5/place/text" \
  -H "Authorization: Bearer $AMAP_TOKEN" \
  --data-urlencode "keywords=杭州东站" \
  --data-urlencode "region=杭州" \
  --data-urlencode "city_limit=true" \
  --data-urlencode "page_size=5" | jq '.pois | map({name, address, location})'

# 2. Plan driving route (origin & destination are "lng,lat")
curl -fsSL -G "$AETHER_API_URL/api/agent/v1/amap/v5/direction/driving" \
  -H "Authorization: Bearer $AMAP_TOKEN" \
  --data-urlencode "origin=120.212600,30.290851" \
  --data-urlencode "destination=120.148732,30.259244" \
  --data-urlencode "show_fields=cost" | jq '.route.paths[0] | {distance, duration: .cost.duration, tolls: .cost.tolls}'
```

## Public Transit Note
`/v5/direction/transit/integrated` requires `city1` and `city2` as Amap `citycode` (e.g. `0571` for Hangzhou, `010` for Beijing). If unknown, call `/v3/geocode/regeo` on `origin` and `destination` first and read `.regeocode.addressComponent.citycode`.
