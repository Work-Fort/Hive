# Build image

`ghcr.io/work-fort/hive-build` is the public image that Nexus jobs use to run
Hive's builds and checks (decision 0071). Flow's job profiles reference it;
they don't build it.

## What it contains

Built from `Dockerfile.build` on Debian bookworm:

- mise, with `/etc/mise/config.toml` holding the tools from `mise.toml` plus
  Node, so the tools resolve from any directory
- Go and golangci-lint at the versions in `mise.toml`, on `PATH`
  (`GOTOOLCHAIN=local`, so a mismatch fails instead of downloading)
- Node LTS (22) with npm, for `mise run build:ui`
- git (all directories marked safe) and gcc, which `go test -race` needs
- a Go module cache warmed from `go.mod`/`go.sum` and `client/go.mod`/`client/go.sum`
  (`GOMODCACHE=/go/pkg/mod`)

It holds no secrets, no Hive binary and no `web/node_modules`; jobs run
`npm ci` themselves. Postgres isn't included: the PostgreSQL e2e run stays a
CI-only extra.

## Tags

The `Build Image` workflow (`.github/workflows/build-image.yaml`) pushes:

- `:<short sha>` and `:latest` on master, when `mise.toml`, `go.mod`, `go.sum`,
  `client/go.*`, `web/package-lock.json` or `Dockerfile.build` change, and on
  manual dispatch
- `:<short sha>` and `:<release tag>` on server releases (`v*`)

Before pushing, it runs `mise run lint` and `go test -race ./internal/domain/...`
inside the image, so a broken toolchain fails the workflow rather than the
first worker job. Pull requests that touch these files run the check without
pushing.

## Bumping it

- Go or golangci-lint: change `mise.toml`. The image follows on merge.
- Node: change `NODE_VERSION` in `Dockerfile.build` (keep it in step with
  `ci.yaml` and the `Dockerfile`).
- mise: change `MISE_VERSION` in `Dockerfile.build`.
- To rebuild without a change (base image updates), run the workflow by hand.

Job profiles that pin `:<short sha>` need updating to the new tag; profiles on
`:latest` pick it up on the next job.

## Running jobs on it

Jobs must run without the agent's `HIVE_*` environment, above all `HIVE_DB`:
the e2e harness and `hive admin` read `HIVE_DB`, and the harness resets the
schema of the database it points at, so an inherited value would wipe the
agent's own database. Start jobs with a clean environment and pass only
what the job needs.
