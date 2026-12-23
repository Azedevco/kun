# kun commands: options, JSON and exit codes

`kun help COMMAND` explains a command with all its options. This page is for scripts, editor
plugins and agents: what `--json` prints and what the exit codes mean.

## Rules

- `--json`, `--verbose`, `--device NAME` and `--module NAME` are accepted by every command
  except `lsp`, also where they have no effect, so a script can always pass the same ones.
  Options may stand before or after the words.
- Results go to stdout, errors and progress to stderr. The progress line appears only on a
  terminal. Colours appear only on a terminal, and never when `NO_COLOR` is set.
- Compile errors, failed tests and `kun check` print `file:line:col: severity: message`, with
  paths relative to the current directory when the file is below it.
- `build`, `run`, `install`, `test` and `clean` run the project's Gradle wrapper. Everything
  after `--` is passed to it: `kun build -- --stacktrace -PmyFlag=1`.
- With `--json` nobody is asked anything. Without it, questions come only on a terminal.

## Exit codes

| code | meaning |
|---|---|
| 0 | ok |
| 1 | failure: the build, a test, a check or the device operation failed; `doctor` found a problem; `fmt --check` found files that are not formatted |
| 2 | wrong usage: unknown command or option, a choice is missing (`--device`, `--module`) |
| 3 | `apply`, `restart`, `reinstall`, `status`, `quit`: no session runs for the project |
| 4 | something is missing: Gradle project, SDK, JDK, adb or a usable device |
| 130 | interrupted (Ctrl+C, SIGTERM) |

`dev` ends with 0, or with 1 after an error of any kind; `logs` ends with 0 on Ctrl+C, because
that is how one leaves it; `kun lsp` has the codes of the
language server.

## JSON

Every command except `dev`, `logs` and `lsp` prints exactly one object on one line:

```json
{"v":1,"command":"build","ok":false,"exit":1,"error":"1 error","diagnostics":[…],"duration_ms":2310}
```

- `v`: version of this format. It changes only when an old client would misread the new one.
  New fields may appear at any time: ignore what you do not know.
- `command`: the command that ran (`""` if there is no such command), `ok`: `exit` is 0,
  `exit`: the exit code, `error`: why it failed; absent when `ok`.
- Paths are absolute. The fields below may be absent when the command failed before it knew them.

| command | fields |
|---|---|
| `build` | `diagnostics`, `duration_ms`, `apks` [{`path`, `bytes`, `variant`, `app_id`}] |
| `install`, `run` | `device` (serial), `diagnostics`, `duration_ms` (Gradle), `app_id` |
| `test` | `not_tested` [modules whose test task is unknown], `diagnostics`, `duration_ms`, `tests` {`total`, `passed`, `failed`, `skipped`, `failures` [{`class`, `name`, `message`, `file`, `line`, `trace`}]} |
| `clean` | `diagnostics`, `duration_ms` |
| `new` | `dir`, `name`, `template`, `package`, `min_sdk`, `files` [relative to `dir`] |
| `check` | `diagnostics`, each also with `code` |
| `fmt` | `checked` (number of files), `changed` [paths; with `--check` those that would change] |
| `devices` | `devices` [{`serial`, `state`, `model`}], `avds` [names of all emulators]. `state` is adb's; `device` means ready |
| `emulator list` | `emulators` [{`name`, `running`, `serial`, `started_by_kun`}]; `name` is `""` while one boots |
| `emulator start` | `name`, `serial`, `already_running` |
| `emulator stop` | `stopped` [serials] |
| `doctor` | `checks` [{`name`, `status`, `detail`, `fix`}], `status`: `ok`, `warn` or `fail` |
| `version` | `version`, `protocol`, `lsp` and `kotlin` (the language server and its Kotlin version) |
| `help` | `commands` [{`name`, `usage`, `summary`, `example`, `options` [{`name`, `value`, `help`}]}] |
| `completion` | `script` |

`diagnostics` is [{`file`, `line`, `col`, `severity`, `message`}]: `line` and `col` start at 1,
`col` 0 = unknown, `file` may be empty, `severity` is `error` or `warning` (`check` also has
`info` and `hint`).

- `dev` prints the event stream of [PROTOCOL.md](PROTOCOL.md) and reads commands from stdin.
- `apply`, `restart`, `reinstall`, `status` and `quit` print the session's `reply` of
  [PROTOCOL.md](PROTOCOL.md); it has `ok` and `error` as well. If no session answers, it is
  the object above.
- `logs` prints one object per message: {`v`, `event`: `"app_log"`, `time` (the device's clock,
  `MM-DD hh:mm:ss.mmm`), `pid`, `level` (`V` `D` `I` `W` `E` `F`), `tag`, `text`, `file`, `line`}.
  `file` and `line` are set for stack frames of the project. If it fails, the last line is the
  object above.
- `lsp` speaks the language server protocol; stdout belongs to it alone.

## Options by command

| command | options |
|---|---|
| `dev [DIR]` | `--no-mirror`, `--scrcpy-args ARGS`, `--no-watch`, `--compiler auto\|fast\|gradle` |
| `new [NAME]` | `--template compose\|views\|none\|kmp`, `--package ID`, `--dir DIR`, `--min-sdk API`, `--no-shared-ui`, `--yes` |
| `build [DIR]` | `--release` |
| `run [DIR]`, `install [DIR]`, `clean [DIR]` | |
| `test [FILTER]` | FILTER is a part of `package.Class.test`; `*` stands for anything |
| `logs [DIR]` | `--lines N`, `--level V\|D\|I\|W\|E`, `--no-follow` |
| `apply`, `restart`, `reinstall`, `status`, `quit` `[DIR]` | |
| `fmt [PATH...]` | `--check` |
| `check [PATH...]` | |
| `lsp [ARGS]` | those of kotlin-lsp |
| `devices`, `doctor` `[DIR]` | |
| `emulator list`, `emulator start [NAME]`, `emulator stop [NAME]` | `--headless` (start) |
| `completion bash\|zsh\|fish`, `version`, `help [COMMAND]` | |
