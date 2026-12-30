# dev-cli

- Go CLI `dev`: wraps `devcontainer` CLI (`up`, `exec`) + Docker Engine API (list, stats, stop, rm)
- `cmd/dev/main.go` = thin entrypoint; all logic in `internal/app` (single package, `App.Run`)

## Commands

- Verify: `test -z "$(gofmt -l .)" && go vet ./... && go test ./...`
- Single test: `go test ./internal/app -run 'TestStartMounts$'`
- Build: `go build -o dev ./cmd/dev` (`/dev` gitignored; existing binary may be stale)
- No CI, no lint config; bare `golangci-lint run` already reports ~30 `errcheck` issues, not a gate

## Tests

- No Docker or `devcontainer` CLI needed; neither in this repo's devcontainer, so can't run `dev` end-to-end here
- Fakes: `fakeDocker` + `newTestApp` (`ps_test.go`), `fakeDevcontainer` + `execApp` (`exec_test.go`), `newStartFixture` (`up_test.go`)
- `fakeDevcontainer` = bash script on `PATH`; expects `exec --workspace-folder <ws> [--remote-env K=V]... <cmd>` in that order; new `exec` flags need script update
- Exec tests run real processes via `bash` + `setsid`; silently skip if missing

## Constraints

- Env, stdio, cwd, clock, Docker via `App` fields, not `os.*` directly; keeps tests hermetic
- `devcontainer` subprocesses: always set `cmd.Env = a.ep.subprocessEnv(a.Environ)`, else may hit different daemon
- Exit codes: return `*exitError`; empty `msg` = silent. Remote exit code passed through
- `dev:` status/errors → stderr; stdout reserved for command output
- `configHash` mismatch → container removed + rebuilt:
  - changing hash inputs/order forces rebuild for all users
  - hashes unexpanded `remote-env`/`mounts`; host env value change must not trigger rebuild
  - CLI-generated files under `.devcontainer` must be in `generatedConfigFiles`
- `killFunc`/`runScript` (`exec.go`) run inside container: PID file + start time + token guard against killing wrong process; keep all three checks

## Multi-place changes

- New subcommand: `reservedWords`, `kind*`, `usage*`, `helpText`, `parseArgs` (`args.go`), `App.run` switch (`app.go`), README
- New config key: `userConfig`, `parseUserConfig` allowlist + error text, `configHash` (`config.go`), `runUp` (`up.go`), README table
