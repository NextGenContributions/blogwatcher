---
name: blogwatcher
description: Track blogs and RSS/Atom feeds via the BlogWatcher HTTP API.
homepage: https://github.com/NextGenContributions/blogwatcher
---

# blogwatcher

Use the BlogWatcher HTTP API to track blogs, scan RSS/Atom feeds (and HTML fallback), and manage unread/read articles. The service stores data in a SQLite database compatible with the original `blogwatcher-cli` databases.

## Endpoint and schema discovery

- Base URL: `$BLOGWATCHER_API_URL` (for example `http://blogwatcher:8080`).
- Always read the live OpenAPI 3.1 schema first: `GET $BLOGWATCHER_API_URL/openapi.json`.
- Health: `GET /healthz` → `{"status":"ok"}`.
- Version: `GET /api/v1/version` → `{"version":"1.0.0"}`.

## Datasets

One instance can hold several named **datasets** (blog groupings such as `hyperscalers`, `rivals`, `vendors` — not feed `category` tags). Switch with the `dataset` query parameter on blogs/scan/articles/read-all/import/delete-blog calls, e.g. `POST /api/v1/scan?dataset=rivals`. On `POST /api/v1/blogs` a `dataset` body field works too (a conflicting `?dataset=` is a 400). Omitting `dataset` means all datasets, or the server default (`BLOGWATCHER_DEFAULT_DATASET`) when configured. Discover datasets and their tallies via `GET /api/v1/datasets`. Blog, article, and scan-result objects carry a `dataset` field. Article read/unread by id needs no dataset (ids are unique across the merged database).

## Endpoints

All responses are JSON. Errors are `{"error":{"code":"...","message":"..."}}`.

- Add a blog: `POST /api/v1/blogs`
  Body: `{"name":"My Blog","url":"https://example.com","feed_url":"https://example.com/feed.xml","scrape_selector":"article h2 a"}` (only `name` and `url` required).
- List blogs: `GET /api/v1/blogs` (optional `?dataset=<name>`)
- List datasets: `GET /api/v1/datasets`
- Remove a blog: `DELETE /api/v1/blogs/{name}?yes=true` (`yes=true` required; omit it and the API returns `400 confirmation_required`).
- Scan all blogs: `POST /api/v1/scan` (optional `?dataset=<name>` scans only that dataset)
  Single blog: `POST /api/v1/scan?blog=My%20Blog`
  Options: `silent=true` returns `{"status":"done"}`, `workers=N` (default 8),
  `store-descriptions=true`, `store-keywords=true`, `description-max-chars=N`
  (default 1000, 0 unlimited; requires description storage).
- List unread articles: `GET /api/v1/articles` (optional `?dataset=<name>`)
  Options: `all=true`, `blog=My%20Blog`, `category=Engineering`, `since=YYYY-MM-DD` (inclusive), `before=YYYY-MM-DD` (exclusive),
  `show-descriptions=true`, `show-keywords=true` (stored metadata is omitted unless the matching show flag is set).
- Mark an article read: `PUT /api/v1/articles/{id}/read`
- Mark an article unread: `DELETE /api/v1/articles/{id}/read`
- Mark all unread articles read: `POST /api/v1/articles/read-all?yes=true` (optionally `blog=My%20Blog` and/or `dataset=<name>`; `yes=true` is required when unread articles exist).
- Import OPML: `POST /api/v1/import`
  Either multipart form with a `file` field (`-F file=@subscriptions.opml`) or raw XML body.

## Examples

```bash
# Add a blog with auto-discovered feed
curl -sS -X POST "$BLOGWATCHER_API_URL/api/v1/blogs" \
  -H 'Content-Type: application/json' \
  -d '{"name":"xkcd","url":"https://xkcd.com"}'

# Scan all blogs
curl -sS -X POST "$BLOGWATCHER_API_URL/api/v1/scan"

# List unread articles from one blog
curl -sS "$BLOGWATCHER_API_URL/api/v1/articles?blog=xkcd"

# Scan with optional metadata collection (disabled by default)
curl -sS -X POST "$BLOGWATCHER_API_URL/api/v1/scan?store-descriptions=true&description-max-chars=500&store-keywords=true"

# Show stored metadata
curl -sS "$BLOGWATCHER_API_URL/api/v1/articles?show-descriptions=true&show-keywords=true"

# Mark article 42 as read
curl -sS -X PUT "$BLOGWATCHER_API_URL/api/v1/articles/42/read"

# Mark all unread articles from a blog as read
curl -sS -X POST "$BLOGWATCHER_API_URL/api/v1/articles/read-all?blog=xkcd&yes=true"

# Import an OPML file
curl -sS -X POST "$BLOGWATCHER_API_URL/api/v1/import" -F file=@subscriptions.opml
```

## Notes

- Boolean query parameters accept `true`/`false` (or `1`/`0`).
- `DELETE /api/v1/blogs/{name}` and `POST /api/v1/articles/read-all` require `yes=true`, mirroring the CLI's `--yes` flag.
- `silent=true` on `/api/v1/scan` returns only `{"status":"done"}`; a silent scan where every blog fails returns `502 scan_failed`.
- Non-silent scans return `{"results":[{"blog_name":"...","new_articles":0,"total_found":3,"source":"rss","error":"..."}],"total_new":0,"succeeded":1,"failed":0}`. `source` is `rss`, `scraper`, or `none`.
- Article objects include `blog_name`; `categories` is always an array (possibly empty).
- Date filters require `YYYY-MM-DD` and exclude articles without `published_date`.
- Optional metadata (`description`, `keywords`) is opt-in: scans store it only when `store-descriptions`/`store-keywords` or their `BLOGWATCHER_*` environment defaults are enabled; existing rows are not backfilled, and disabling does not delete stored values. Description limit default is 1000 characters (0 = unlimited); a limit without description storage returns 400. Article responses omit metadata unless `show-descriptions`/`show-keywords` are true.
- Articles are saved unread; existing article URLs are never duplicated.
- RSS/Atom is tried first, then auto-discovery from the blog homepage; if RSS fails and `scrape_selector` is set, HTML scraping is used as a fallback.
- Run the service with Docker: `docker run -d -p 8080:8080 -v blogwatcher-data:/data ghcr.io/nextgencontributions/blogwatcher:latest`.
- Environment: `BLOGWATCHER_LISTEN` (default `:8080`), `BLOGWATCHER_DB` (default `/data/blogwatcher-cli.db` in the container), `BLOGWATCHER_UNSAFE_CLIENT`, `BLOGWATCHER_WORKERS`.
- The database is compatible with existing `blogwatcher-cli` databases (`~/.blogwatcher-cli/blogwatcher-cli.db`), so a mounted volume can be reused as-is.
