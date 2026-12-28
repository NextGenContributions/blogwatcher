# Changelog

## [1.2.1] - 2026-12-28

### Patch

- chore(deps): update Go dependencies
- ci: build and publish the OpenShell variant image

## [1.2.0] - 2026-12-22

### Minor

- feat: dataset column and ?dataset= API switching

## [1.1.2] - 2026-12-21

### Patch

- chore(deps): update Go dependencies
- build: add an OpenShell-compatible wrapper image

## [1.1.1] - 2026-12-16

### Patch

- chore(deps): update Go toolchain to 1.26.12

## [1.1.0] - 2026-12-16

### Minor

- feat: add opt-in article description and keyword metadata

## [1.0.1] - 2026-12-16

### Patch

- chore(deps): update Go dependencies

## [1.0.0] - 2026-12-15

### Major

- Rework blogwatcher-cli into a versioned HTTP API service while preserving every CLI command and flag as an API endpoint.
- Serve the OpenAPI 3.1 JSON schema at `/openapi.json` and document all endpoints for agent integration.
- Keep SQLite tracking database compatibility with existing blogwatcher-cli databases and migrate automatically.
- Publish multi-arch (linux/amd64, linux/arm64) images with the shared docker-multiarch-template workflow.
- Add automated SemVer release tooling and a weekly dependency-update release workflow.
