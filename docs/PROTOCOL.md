# kun JSON protocol, version 1

For editor plugins and scripts that follow a `kun dev` session. The answers of the other
commands are in [CLI.md](CLI.md). Every message is one JSON object on one line (UTF-8, `\n`).

There are two ways in, with the same messages:

- `kun dev --json [DIR]`: events on stdout, commands on stdin. **The session ends when
  stdin is closed**, so it never outlives the editor. Exit code 0 after `quit` / closed stdin,
  1 after an `error` event, 2 for a wrong command line (then the only line is the object
  described in CLI.md).
- The control socket of a session that is already running (however it was started). It is a
  unix socket that `kun apply|restart|reinstall|status|quit [DIR]` uses; add `--json`
  to get the raw `reply` (or, when there is no session, the object described in CLI.md with
  `"exit":3`). Those commands are the supported way to reach it, its path is not
  part of the protocol. A connection gets only the replies to its own commands until it sends
  `subscribe`; closing it does not end the session.

There is one session per project directory; a second `kun dev` fails with an `error`.

## Versioning

Each event has `"v": 1`. It changes only when a client written for the old version would
misread the new one. New events, new fields and new values of `outcome`, `state`, `status` or
`compiler` may appear within a version: ignore what you do not know.

## Events

All have `v`, `event` and `time` (RFC 3339 with milliseconds).

| event | fields |
|---|---|
| `hello` | first message (unless starting failed): `tool`, `version`, `pid`, `project` {`root`, `name`, `module`, `app_id`} |
| `state` | `state`, see below |
| `device` | `status`: `ready`, `lost` (the session waits for it), `starting` (an emulator boots), `choose` (several connected) or `none`; `serial`, `model`; with `choose` / `none` also `devices` [{`serial`, `state`, `model`}] and `avds` [name]. In JSON mode nobody can be asked, so `choose` and `none` are followed by an `error` and the exit: start again with `--device SERIAL` or `--device AVD_NAME` |
| `saved` | `files`: absolute paths of the saved files that caused the next apply |
| `diagnostics` | `diagnostics`: [{`file`, `line`, `col`, `severity`, `message`}]. The complete list of the last build; it **replaces** the previous one, an empty list clears it. `line` and `col` start at 1, `col` 0 = unknown, `file` may be empty. `severity`: `error`, `warning`. An incremental build repeats warnings only for the files it compiled |
| `result` | the end of a job, see below |
| `verified` | what the compiler says about literal edits that already run, see below |
| `mirror` | `state`: `off`, `starting`, `on`, `waiting` (for the device), `failed`; `detail` |
| `logcat` | `on`: the app log was switched |
| `log` | `level`: `debug`, `info`, `warn`, `error`; `source`: `hot`, `compiler`, `gradle`, `scrcpy`, `logcat`; `text` (one line). Gradle, compiler and scrcpy output is `debug`; `logcat` lines come only while the app log is on |
| `reply` | the answer to a command, see below |
| `error` | `text`: fatal, the session ends |
| `bye` | last message |

States: `starting`, `installing`, `launching`, `preparing` (the app runs; Gradle warms up for
the first apply), `watching` (idle), `compiling`, `swapping`, `waiting_device`, `stopping`.
A literal edit, and compiling it in the background afterwards, does not change the state.

### result

```json
{"v":1,"event":"result","time":"…","action":"apply","outcome":"swapped","ok":true,"auto":true,
 "classes":["MainActivityKt"],"compiler":"fast",
 "timings":{"total_ms":710,"compile_ms":464,"dex_ms":51,"swap_ms":51,"recompose_ms":105,"save_to_live_ms":770}}
```

- `action`: what was asked for: `apply`, `restart`, `install`. `auto`: because of a save.
- `outcome`:

  | outcome | ok | meaning |
  |---|---|---|
  | `swapped` | true | the new code runs in the same process |
  | `restarted` | true | the same, and the activity was recreated |
  | `installed` | true | installed and started; `reason` says why if a hot swap was wanted |
  | `no_change` | true | the device already runs this code |
  | `compile_error` | false | `errors` = how many; the running app was not touched |
  | `app_not_running` | false | a save does not start the app; `apply` as a command does |
  | `not_installed` | false | there is no successful install in this session yet |
  | `failed` | false | see `reason` |
  | `cancelled` | false | the session is ending |

- `compiler`: how the new code was made. The ways are tried from the fastest to the slowest:
  `literal` (only the values of literals changed, they were patched into the running classes
  without compiling), `fast` (the warm compiler JVM), `gradle`; the last resort is a
  reinstall, with `outcome` `installed`. With `--compiler gradle` it is always `gradle`.
- `skipped`: [{`compiler`, `reason`}]: the faster ways and why they could not do it, in that
  order, e.g. `{"compiler":"literal","reason":"more than literals changed"}`. Absent if there
  was none. `fallback` is the reason why Gradle was used instead of the fast compiler, e.g.
  `J.java is Java` or `a declaration of Labels changed`; absent otherwise.
- `verify`: `"pending"`: the edit is applied and running, and is now compiled for real in the
  background; see `verified`. Only with `compiler` `literal`.
- `remember`: what happened to the state in `remember { … }`: `kept`, `partly` (it was reset in
  the parts of the screen that changed) or `reset` (everywhere). Absent if nothing was
  composed again, and after a restart or an install, where it is always lost.
  `rememberSaveable` and ViewModels are not affected.
- `note`: worth showing, e.g. that the screen could not be re-rendered.
- `timings`: milliseconds; steps that did not run are absent. `save_to_live_ms` runs from the
  first save the watcher saw to the new code running (Compose re-rendered, activity restarted
  or app started and drawn).
- The diagnostics of the job are in the `diagnostics` event right before it. A literal edit
  has none; an empty list comes before it if the last one had errors.
- A `result` belongs to a job, not to a save: when several files are saved at once, literals
  in the first one may be applied before the last one is written, with a `result` for each
  step. The `saved` event of a file always comes before its result.

### verified

```json
{"v":1,"event":"verified","time":"…","outcome":"confirmed","compiler":"fast",
 "timings":{"total_ms":310,"compile_ms":240,"dex_ms":30}}
```

After literal edits (`"verify":"pending"`) the sources are compiled as soon as no other edit
follows for about a third of a second. There is one `verified` for all edits since the last
one, not one for each. A client that shows an edit as applied does not have to wait for it.

- `outcome`:

  | outcome | meaning |
  |---|---|
  | `confirmed` | the compiler makes the same code |
  | `corrected` | it does not; its code was pushed and runs now. `classes`, `reason`, `remember` as in a result |
  | `compile_error` | the sources do not compile; the edit still runs. `errors` = how many, in the `diagnostics` event right before |
  | `failed` | it could not be compared, see `reason`. If the compiler's code needs a reinstall, an `apply` job follows by itself |

- `compiler`, `timings`: as in a result.
- There is no `verified` if something else came first: a later `result` with another
  `compiler` that is `ok` has compiled everything, and after the end of the app's process
  nothing is left to verify.

### The debugger connection

Classes are replaced over the app's debugger port, and a process accepts one debugger. kun
connects with the first edit, keeps the connection for the next ones, and gives it free after
10 minutes without an edit. To debug the app in an IDE before that, end the session. While
another debugger is attached, results are `failed` with a `reason` that says so.

## Commands

`{"cmd": "…", "id": …}`. `id` is optional, any JSON value, and comes back in the reply.

| cmd | |
|---|---|
| `apply` | compile and hot swap; reinstall if that is impossible or the app is not running. With `"auto": true` as after a save of a watched file: an app that is not running is not started (`app_not_running`), and one that cannot be reached because of another debugger is left alone (`failed`) |
| `restart` | the same, then recreate the activity |
| `reinstall` | full install and start |
| `mirror` | `"on": true/false`; without `on`: toggle |
| `logcat` | the app log, same |
| `status` | the reply has `status` {`state`, `pid`, `version`, `project`, `device`, `mirror`, `logcat`, `last` (result)} |
| `subscribe` | control socket only: from now on also send all events |
| `cancel` | stop the job that runs and drop the one that waits; their results have the outcome `cancelled`. Fails when nothing runs, also in the state `preparing`. A cancelled install makes the next job an install |
| `quit` | end the session |

While a device is chosen or boots, the control socket answers `status`, `subscribe` and `quit`; other
commands fail with `the session is still starting`.

Each command gets exactly one `reply` {`id`, `cmd`, `ok`, `error`?, `result`?, `status`?}. For
`apply`, `restart` and `reinstall` it comes when the job is done, and its `result` includes
`diagnostics`. Jobs never overlap: whatever is saved or requested while one runs is merged
into exactly one more, and all who asked get its result. Only saved literals do not wait: their
`result` can come while a job runs, also in the state `preparing`. When the session ends first, open
requests get no reply.

## Example

```
> kun dev --json --device emulator-5554 ~/src/MyApp
< {"v":1,"event":"hello",…}
< {"v":1,"event":"state",…,"state":"installing"}
< {"v":1,"event":"result",…,"action":"install","outcome":"installed","ok":true,…}
< {"v":1,"event":"state",…,"state":"watching"}
  (a file is saved)
< {"v":1,"event":"saved",…,"files":["/home/me/src/MyApp/app/src/main/java/A.kt"]}
< {"v":1,"event":"diagnostics",…,"diagnostics":[{"file":"/home/me/…/A.kt","line":12,"col":5,"severity":"error","message":"Unresolved reference 'x'."}]}
< {"v":1,"event":"result",…,"outcome":"compile_error","ok":false,"errors":1,…}
> {"cmd":"restart","id":1}
< {"v":1,"event":"reply",…,"id":1,"cmd":"restart","ok":true,"result":{…}}
```
