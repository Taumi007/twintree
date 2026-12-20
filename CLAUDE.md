# twintree – notes for contributors and agents

- Go, single static binary (CGO_ENABLED=0) for windows/amd64, darwin/arm64,
  darwin/amd64, linux/amd64, linux/arm64 (the NAS). Keep dependencies minimal
  (only golang.org/x/text). Go directive stays at 1.24.
- Packages: `internal/index` (on-disk format, gzip JSON), `internal/scan`
  (walk + staged hashing), `internal/analyze` (folder tree, duplicate groups,
  similar pairs, diffs), `internal/report` (HTML/CSV), `internal/ui` (local
  web interface: server on 127.0.0.1 with a per-start token, plain ES module
  frontend in `internal/ui/static`, no build step), `main.go` (CLI; no
  arguments starts the UI).
- Never compare by timestamp: mtime is only a cache key. File identity is
  `index.File.ID()`; unhashed files are unique by construction.
- The tool never deletes on its own: clean-up renames folders into
  `_twintree_Papierkorb` on the same share (never copy+delete), after checking
  that both sides still match the scan. A kept folder, a folder containing
  one, or a root is never moved (`ui.plan`). Purge only inside the trash.
- Frontend check: `node --input-type=module --check < internal/ui/static/app.js`.
- Code, comments and commit messages in English; everything the user sees
  (CLI output, report, README) in German.
- Checks: `gofmt -l .` (empty), `go vet ./...`, `go test ./...`.
- Releases: every push to main creates release `v<VERSION>.<n>` with all
  binaries (n counts up per push; edit `VERSION`, e.g. to 0.2, for a new
  series). So keep main releasable: tests must pass before pushing.
