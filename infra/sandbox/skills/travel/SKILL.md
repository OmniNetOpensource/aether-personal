---
name: Travel Search (Fliggy / FlyAI)
description: Search domestic and international flights, trains, hotels, and attractions using the preinstalled official flyai CLI in the sandbox.
---

# Travel Search Skill

Use the preinstalled `@fly-ai/flyai-cli` (`flyai`) whenever searching flights, trains, hotels, or tourist attractions. `flyai` ships with built-in default credentials and request signing—no extra API key is needed.

## 1. Discover Exact Commands & Flags
Always run `--help` if unsure of an option name:

```bash
flyai --help
flyai search-flight --help
flyai search-train --help
flyai search-hotel --help
flyai search-attraction --help
```

## 2. Common Queries
```bash
# Flights
flyai search-flight --origin "杭州" --destination "北京" --dep-date "2026-12-18"

# Trains
flyai search-train --origin "杭州" --destination "上海" --dep-date "2026-12-18"

# Hotels
flyai search-hotel --city "杭州" --check-in "2026-12-18" --check-out "2026-12-20" --keyword "西湖"

# Attractions
flyai search-attraction --city "杭州" --keyword "西湖"
```

## 3. Filtering & Presentation
- Pipe JSON output through `jq` or Python to filter by departure time window, direct flights, train type (`G`/`D`), price ceiling, or rating before printing to stdout.
- Clearly note that fares and seat availability are real-time snapshots and may change at booking time.
- Combine with the `maps` skill when the user also needs transit time, distance, or itinerary routing between stations, hotels, and attractions.
