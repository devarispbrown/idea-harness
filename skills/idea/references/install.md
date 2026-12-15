# Install and check

## Install the binary

macOS, release binary with the web UI built in:

```sh
brew install devarispbrown/tap/idea-harness
```

macOS or Linux with Go 1.25.5 or newer:

```sh
go install github.com/devarispbrown/idea-harness/cmd/idea@latest
```

Windows is not supported. After installing a new build, `idea daemon stop` makes the next command
start a daemon of the new version.

## Check it

```sh
idea version
idea doctor
```

`idea doctor` checks the daemon, the configuration, the model providers and their keys (one free,
non-billed call each). It exits non-zero on a failing check and names the fix.

## Common fixes

- **The daemon cannot start or is unreachable** (exit code 6): `idea daemon status`, then
  `idea logs` for why it stopped, then `idea doctor`.
- **A key exists in the shell but the daemon does not have it**: the daemon reads its environment
  once, when it starts. Export the key, run `idea daemon stop`, and the next command restarts it
  with the key. `idea setup key set <provider>` writes a key where the daemon reads it.
- **A model is set but its key is missing**: the first call fails with a 401 and the initiative
  goes to `failed`. Set the key (above) or `idea setup model set <provider/model>` to one you have a key
  for, then `idea run --retry`.
- **Invalid harness.yaml** (exit code 8): `idea config validate` lists the problems in
  `.idea-harness/harness.yaml`.

## Start a project

```sh
idea init
```

Run it in the project directory. It creates `.idea-harness/` there and starts the daemon. State
lives under `~/.local/share/idea-harness/`, never in the source tree. Autopilot is on only inside a
git repository with at least one commit.
