# twintree – notes for contributors and agents

- Go, single static binary (CGO_ENABLED=0) for windows/amd64, darwin/arm64,
  darwin/amd64, linux/amd64, linux/arm64 (the NAS). Keep dependencies minimal
  (only golang.org/x/text). Go directive stays at 1.24.
- Packages: `internal/index` (on-disk format, gzip JSON), `internal/scan`
  (walk + staged hashing), `internal/analyze` (folder tree, duplicate groups,
  similar pairs, diffs), `internal/report` (HTML/CSV), `main.go` (CLI).
- Never compare by timestamp: mtime is only a cache key. File identity is
  `index.File.ID()`; unhashed files are unique by construction.
- The tool must never modify scanned folders unless the user explicitly
  chooses an action (planned: move to a quarantine folder, re-verify hash first).
- Code, comments and commit messages in English; everything the user sees
  (CLI output, report, README) in German.
- Checks: `gofmt -l .` (empty), `go vet ./...`, `go test ./...`.
- Releases: publish a GitHub release `vX.Y.Z` (or push that tag); the
  workflow builds all targets and attaches them to the release.
