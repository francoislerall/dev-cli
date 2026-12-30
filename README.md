# dev

- Manages repository-specific Dev Containers
- `up`, `exec`: wraps the `devcontainer` CLI
- List, inspect, stop, remove: Docker Engine API

## Build

```sh
go build -o dev ./cmd/dev
go run ./cmd/dev
go install github.com/francoislerall/dev-cli/cmd/dev@latest
```

- Build: Go
- Runtime: reachable Docker Engine, `devcontainer` CLI in `PATH`

## Usage

```
dev                       open a shell in the current workspace container
dev <command...>          run a command in it
dev -i <command...>       run a command interactively (editor, coding agent)
dev -w <path> ...         use another workspace
dev ps [--all]            list Dev Containers
dev stop [<name> | --all]
dev rm [-y] [<name> | --all]
dev rmv [-y] [<name> | --all]
dev logs                  print the workspace startup log
```

## Test

```sh
go test ./...
```

## Configuration

- Optional user config: `${XDG_CONFIG_HOME:-~/.config}/dev/config.json`
- Never created automatically
- Supported keys:

| Key | Value | Effect |
| --- | --- | --- |
| `additional-features` | object | Dev Container features added on `up`. |
| `remote-env` | object of `"NAME": "VALUE"` | Environment variables set in the container; `${localEnv:NAME}` (optionally `${localEnv:NAME:default}`) is expanded from the host. |
| `mounts` | array of strings | Extra bind/volume mounts, each a Docker `--mount` spec, forwarded to `devcontainer up --mount`. A leading `~` (a path prefix) and `${localEnv:...}` are expanded. |

Example:

```json
{
  "remote-env": { "DEEPSEEK_API_KEY": "${localEnv:DEV_HOST_KEY}" },
  "mounts": [
    "type=bind,source=~/.config/opencode/AGENTS.md,target=~/.config/opencode/AGENTS.md"
  ]
}
```
