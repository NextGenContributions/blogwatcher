# blogwatcher

HTTP API service for tracking blogs, discovering new articles from RSS/Atom feeds (with HTML scraping fallback), and managing read/unread state.

Forked from [JulienTant/blogwatcher-cli](https://github.com/JulienTant/blogwatcher-cli), itself a fork of [Hyaxia/blogwatcher](https://github.com/Hyaxia/blogwatcher). The original CLI commands and flags are preserved as HTTP endpoints and query parameters, and the SQLite database schema remains compatible with existing `blogwatcher-cli` databases.

## Features

-   **HTTP JSON API** — every CLI command is available as a versioned API endpoint under `/api/v1`
-   **OpenAPI 3.1 schema** — served at `GET /openapi.json` so agents can discover and call the API
-   **Dual source support** — tries RSS/Atom feeds first, falls back to HTML scraping when a selector is configured
-   **Automatic feed discovery** — detects RSS/Atom URLs from blog homepages
-   **Read/unread management** — track which articles you have read
-   **Blog, category, and date filtering** — list articles with the same filters as the CLI
-   **Duplicate prevention** — never tracks the same article twice
-   **Optional feed metadata** — store and display descriptions or keywords only when explicitly enabled
-   **SQLite compatibility** — reads and migrates existing `blogwatcher-cli` tracking databases
-   **Multi-arch container image** — Linux amd64 and arm64 published to GHCR

## Quick start

Run the service with Docker:

```bash
docker run -d --name blogwatcher \
  -p 8080:8080 \
  -v blogwatcher-data:/data \
  ghcr.io/nextgencontributions/blogwatcher:latest
```

Or build and run locally:

```bash
go build -o blogwatcher ./cmd/blogwatcher-server
./blogwatcher --db ./blogwatcher-cli.db --listen :8080
```

Then read the API schema:

```bash
curl -s http://localhost:8080/openapi.json | jq .
```

## Configuration

| Flag | Environment variable | Default | Description |
| --- | --- | --- | --- |
| `--listen` | `BLOGWATCHER_LISTEN` | `:8080` | Address to listen on |
| `--db` | `BLOGWATCHER_DB` | `~/.blogwatcher-cli/blogwatcher-cli.db` (container: `/data/blogwatcher-cli.db`) | Path to the SQLite database file |
| `--unsafe-client` | `BLOGWATCHER_UNSAFE_CLIENT` | `false` | Disable SSRF protection (allow requests to private/loopback IPs) |
| `--workers` | `BLOGWATCHER_WORKERS` | `8` | Default concurrent scan workers |
| — | `BLOGWATCHER_STORE_DESCRIPTIONS` | `false` | Default for the scan `store-descriptions` option |
| — | `BLOGWATCHER_STORE_KEYWORDS` | `false` | Default for the scan `store-keywords` option |
| — | `BLOGWATCHER_DESCRIPTION_MAX_CHARS` | `1000` | Default for the scan `description-max-chars` option (0 = unlimited; requires description storage) |
| — | `BLOGWATCHER_DATASETS` | (any) | Comma-separated dataset allowlist (e.g. `hyperscalers,rivals,vendors`); unknown `dataset` values are rejected with 400 |
| `--default-dataset` | `BLOGWATCHER_DEFAULT_DATASET` | (empty = all) | Dataset applied when a request does not specify one |

## API overview

All endpoints return JSON. The full OpenAPI 3.1 schema is available at `GET /openapi.json`. There is also `GET /healthz` for liveness checks and `GET /api/v1/version` for the running version.

| CLI command | HTTP endpoint | Flags mapped to |
| --- | --- | --- |
| `add <name> <url> --feed-url --scrape-selector` | `POST /api/v1/blogs` | JSON body: `name`, `url`, `feed_url`, `scrape_selector` |
| `blogs` | `GET /api/v1/blogs` | — |
| `remove <name> --yes` | `DELETE /api/v1/blogs/{name}?yes=true` | `yes` query parameter (required) |
| `scan [blog] --silent --workers N --store-descriptions --store-keywords --description-max-chars N` | `POST /api/v1/scan` | `blog`, `silent`, `workers`, `store-descriptions`, `store-keywords`, `description-max-chars` query parameters |
| `articles --all --blog --category --since --before --show-descriptions --show-keywords` | `GET /api/v1/articles` | `all`, `blog`, `category`, `since`, `before`, `show-descriptions`, `show-keywords` query parameters |
| `read <id>` | `PUT /api/v1/articles/{id}/read` | — |
| `unread <id>` | `DELETE /api/v1/articles/{id}/read` | — |
| `read-all --blog --yes` | `POST /api/v1/articles/read-all` | `blog`, `yes` query parameters |
| `import <file>` | `POST /api/v1/import` | `multipart/form-data` field `file` or raw XML body |

### Examples

```bash
# Add a blog (auto-discovers its feed)
curl -sS -X POST http://localhost:8080/api/v1/blogs \
  -H 'Content-Type: application/json' \
  -d '{"name":"My Blog","url":"https://example.com/blog"}'

# Scan all blogs for new articles
curl -sS -X POST http://localhost:8080/api/v1/scan

# List unread articles from one blog published since 2024-01-01
curl -sS 'http://localhost:8080/api/v1/articles?blog=My%20Blog&since=2024-01-01'

# Mark article 42 as read
curl -sS -X PUT http://localhost:8080/api/v1/articles/42/read

# Mark all unread articles as read (confirmation required)
curl -sS -X POST 'http://localhost:8080/api/v1/articles/read-all?yes=true'

# Remove a blog (confirmation required)
curl -sS -X DELETE 'http://localhost:8080/api/v1/blogs/My%20Blog?yes=true'

# Import an OPML file
curl -sS -X POST http://localhost:8080/api/v1/import -F file=@subscriptions.opml

# Scan while opting in to optional metadata (disabled by default)
curl -sS -X POST 'http://localhost:8080/api/v1/scan?store-descriptions=true&description-max-chars=500&store-keywords=true'

# Show stored metadata (independently or together)
curl -sS 'http://localhost:8080/api/v1/articles?show-descriptions=true&show-keywords=true'
```

### Behaviour notes

-   Boolean query parameters accept `true`/`false` (or `1`/`0`).
-   Confirmation flags from the CLI (`--yes`) are required query parameters for destructive operations: omitting `yes=true` returns `400 confirmation_required`. `read-all` succeeds without `yes=true` only when there are no unread articles.
-   Date filters use `YYYY-MM-DD`, compare against `published_date`, treat `since` as inclusive and `before` as exclusive, and exclude articles without a publication date.
-   `silent=true` on `/api/v1/scan` returns `{"status":"done"}`. A silent scan in which every blog fails returns `502 scan_failed`, matching the CLI's error exit; non-silent scans return per-blog results.
-   `POST /api/v1/import` accepts either a multipart upload with a `file` field or a raw XML body, and skips duplicate or invalid feeds.
-   Errors use the shape `{"error":{"code":"...","message":"..."}}` with stable error codes listed in the OpenAPI schema.
-   Scanning order and response fields match the CLI: each article includes `blog_name`, and `categories` is always an array.
-   Optional metadata (`description`, `keywords`) is disabled by default. Scans store it only when `store-descriptions`/`store-keywords` (or their `BLOGWATCHER_*` defaults) are enabled; article responses omit the fields unless `show-descriptions`/`show-keywords` are true. Existing stored rows are never backfilled, and disabling a setting does not remove values already stored.
-   `description-max-chars` defaults to `1000` and counts Unicode characters; `0` removes the limit and negative values are rejected. Supplying a limit while description storage is disabled returns `400 invalid_parameter`.
-   Description storage keeps the first meaningful paragraph from feed description, falling back to feed content, with HTML entities decoded, scripts/styles removed, and whitespace normalized. Keyword storage extracts repeated direct `<keyword>` elements per feed item and buffers at most 10 MiB of feed data; larger feeds skip keyword extraction while articles still parse.

## How it works

### Scanning process

1. For each tracked blog, the scanner first attempts to parse the RSS/Atom feed.
2. If no feed URL is configured, it tries to auto-discover one from the blog homepage.
3. If RSS parsing fails and a `scrape_selector` is configured, it falls back to HTML scraping.
4. New articles are saved to the database as unread.
5. Already-tracked articles are skipped.

### Feed auto-discovery

The service searches for feeds by:

-   Looking for `<link rel="alternate">` tags with RSS/Atom types
-   Checking common feed paths: `/feed`, `/rss`, `/feed.xml`, `/atom.xml`, etc.

### HTML scraping

When RSS is not available, provide a CSS selector that matches article links:

```text
article h2 a      # Links inside article h2 tags
.post-title a     # Links with post-title class
#blog-posts a     # Links inside blog-posts ID
```

## Database

The service stores data in SQLite. The default path is `~/.blogwatcher-cli/blogwatcher-cli.db` (or `/data/blogwatcher-cli.db` in the container), matching existing `blogwatcher-cli` installations. Migrations run automatically on startup and preserve the existing schema.

If upgrading from the original [Hyaxia/blogwatcher](https://github.com/Hyaxia/blogwatcher), migrate your existing database:

```bash
mv ~/.blogwatcher/blogwatcher.db ~/.blogwatcher-cli/blogwatcher-cli.db
```

Tables:

-   **blogs** — tracked blogs (name, URL, feed URL, scrape selector)
-   **articles** — discovered articles (title, URL, dates, read status, categories, and nullable `description`/`keywords` columns)

The nullable metadata columns are added by an additive migration; existing databases are upgraded automatically on startup and older binaries safely ignore the columns. They remain `NULL` for new articles unless metadata collection is enabled.

### Optional feed metadata

Feed metadata handling is modelled on the upstream [Hyaxia/blogwatcher](https://github.com/Hyaxia/blogwatcher) feature. Description and keyword collection are opt-in because metadata extraction adds parsing work: upstream benchmarks measured roughly 37–48% more median parse time and about 44% more memory for description extraction alone, and about 102–140% more parse time, 63% more memory, and 57% more allocations when both are enabled (Apple M1, synthetic feeds, parsing only). Actual results vary by hardware and feed content.

## Development

### Requirements

-   [mise](https://mise.jdx.dev/) (manages Go, golangci-lint, goimports, gotestsum)

```bash
mise install
```

### Running tests

```bash
# Run all tests
gotestsum -- ./...

# Run API end-to-end tests only
gotestsum -- ./e2e/ -count=1
```

### Versioning and releases

The project follows [Semantic Versioning](https://semver.org/):

-   `patch` — routine security updates and dependency refreshes (automated weekly)
-   `minor` — small fixes and compatible additions
-   `major` — rare breaking changes

`VERSION` is the source of truth; the OpenAPI schema's `info.version` and `CHANGELOG.md` are updated alongside it by `scripts/bump-version.py`. The release workflow (`.github/workflows/release.yml`) runs weekly on a schedule to refresh Go dependencies, run tests, bump the patch version, commit and tag `vX.Y.Z`, publish a multi-arch image with [docker-multiarch-template](https://github.com/NextGenContributions/docker-multiarch-template), and scan it with Trivy.

To cut a minor or major release manually, run the `release` workflow with the desired `bump` input. The workflow creates the release commit, tag, image, and security scan in one run.

## License

MIT
