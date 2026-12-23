# kun

One command for Kotlin app development, whatever editor you use: create a project, run it with
instant reload, build, test, and a language server. Edit in Neovim (or anything else), save, and
the change is in the running app a moment later. The screen of the device is shown by your own
[scrcpy](https://github.com/Genymobile/scrcpy).

```
$ kun
kun 0.1.0
  project  Shop (:app)
  device   Pixel 9 (…)
12:01:02 building and installing...
12:01:11 installed and started in 9.4 s (install 6.7 s, launch 2.8 s)
12:01:14 watching for saved files
12:02:30 saved MainActivity.kt
12:02:31 applied 1 class in 0.8 s after the save: MainActivityKt
```

For Android apps with Jetpack Compose or Views, and for the Android side of Kotlin Multiplatform.

## Install

There are no released binaries yet. Build it with Go 1.24 or newer; the language server lives in
its own repository, which for now has to lie next to this one:

```sh
git clone https://github.com/Azedevco/KotlineLSP
git clone https://github.com/Azedevco/kun
cd kun
./install.sh                     # ~/.local/bin/kun and shell completions, no root
./install.sh --prefix ~/tools    # somewhere else
./install.sh --uninstall         # with the same --prefix, if you gave one
kun doctor
```

`make build` leaves the binary in the folder instead, `make dist` builds it for Linux, macOS and
Windows with checksums. On Windows: `go build -o kun.exe ./cmd/kun`.

(`go install …@latest` will work once KotlineLSP has a tagged release and the `replace` line in
`go.mod` is gone.)

`kun doctor` checks what kun needs and says how to fix what is missing:

| | |
|---|---|
| JDK 17 or newer | |
| Android SDK | with `platform-tools`, `build-tools` and the platform your app compiles against |
| a device | an emulator, or a phone with USB debugging |
| scrcpy 2.0 or newer | optional: without it everything works except the device window |

## Quick start

### A new project

```sh
kun new                 # asks for name, template, package, folder and minimum SDK
kun new Shop --yes      # or asks nothing: Compose, com.example.shop, ./Shop
cd Shop
kun
```

Templates: `compose`, `views`, `none` (no activity) and `kmp` (Android and desktop with shared
code; `--no-shared-ui` shares only the logic).

### An existing project

Run `kun` in it and edit with anything: saving is enough.

## With your editor

### Neovim

This repository is also a Neovim plugin (0.10 or newer, no dependencies). With
[lazy.nvim](https://github.com/folke/lazy.nvim), pointing at your clone:

```lua
{ dir = "~/src/kun", name = "kun", opts = {} }
```

or without a plugin manager `vim.opt.rtp:append(vim.fn.expand("~/src/kun"))`. Then, in a Kotlin
project:

| | |
|---|---|
| `:Kun dev` | start the session; from then on `:w` applies the change |
| `:Kun apply`, `restart`, `reinstall` | do it now |
| `:Kun mirror`, `logcat` | the device window, the app's log |
| `:Kun log`, `:Kun stop` | what happened; end |

Compile errors appear as diagnostics and in a quickfix list, and go away when the build succeeds.
`require("kun").statusline()` is for your status line, `:checkhealth kun` tells what is missing,
and no keys are mapped. The plugin also starts `kun lsp` for Kotlin files; it steps aside if
another Kotlin language server is attached, and `opts = { lsp = false }` turns it off. Options,
suggested keys and details: [`:help kun`](doc/kun.txt).

### A plain terminal

Run `kun` in one terminal and your editor in another. In the `kun` terminal the keys under
[Commands](#commands) work; from anywhere else in the project:

```sh
kun apply      # compile and apply now; prints errors as file:line:col: error: message
kun restart    # and recreate the activity
kun logs       # the app's log
kun quit
```

`kun lsp` speaks the language server protocol on stdin and stdout for any editor that can start
one.

### tmux

Editor on the left, kun on the right:

```sh
cd ~/src/Shop
tmux new-session -d -s shop nvim
tmux split-window -h -d -l 40% -t shop
tmux send-keys -t shop:.+ kun Enter
tmux attach -t shop
```

To apply or restart from any pane, in `~/.tmux.conf` (prefix, then `A` or `R`):

```tmux
bind A run-shell -b 'kun apply "#{pane_current_path}" >/dev/null 2>&1 || true'
bind R run-shell -b 'kun restart "#{pane_current_path}" >/dev/null 2>&1 || true'
```

### VS Code

There is no extension yet. These tasks, in `.vscode/tasks.json`, run the session in the terminal
panel and put the errors of an apply into the Problems view (*Terminal > Run Task*):

```json
{
  "version": "2.0.0",
  "tasks": [
    {
      "label": "kun: dev",
      "type": "shell",
      "command": "kun",
      "isBackground": true,
      "problemMatcher": [],
      "presentation": { "panel": "dedicated" }
    },
    {
      "label": "kun: apply",
      "type": "shell",
      "command": "kun apply",
      "group": { "kind": "build", "isDefault": true },
      "presentation": { "reveal": "silent" },
      "problemMatcher": {
        "owner": "kun",
        "fileLocation": ["autoDetect", "${workspaceFolder}"],
        "pattern": {
          "regexp": "^(.+?):(\\d+):(\\d+): (error|warning): (.*)$",
          "file": 1,
          "line": 2,
          "column": 3,
          "severity": 4,
          "message": 5
        }
      }
    }
  ]
}
```

## Commands

| | |
|---|---|
| `kun`, `kun dev` | build, install, start, show the device, apply every save |
| `kun new` | create a project |
| `kun run` | build, install and start once |
| `kun build [--release]` | build the APK |
| `kun install` | build and install without starting |
| `kun test [FILTER]` | run the unit tests that need no device; failures with file and line |
| `kun clean` | delete the build output |
| `kun logs` | the app's log, coloured, with your stack frames as `path:line` |
| `kun apply`, `restart`, `reinstall`, `status`, `quit` | control the running `kun dev` from an editor or another terminal |
| `kun lsp` | the language server ([KotlineLSP](https://github.com/Azedevco/KotlineLSP)) |
| `kun fmt [--check]` | format Kotlin files |
| `kun check` | find errors without Gradle, in seconds; less thorough than a build |
| `kun devices`, `kun emulator list\|start\|stop` | devices and emulators |
| `kun doctor` | check JDK, SDK, adb, scrcpy, device, project |
| `kun completion bash\|zsh\|fish` | shell completion |

`kun help COMMAND` shows the options and an example. `build`, `run`, `install`, `test` and
`clean` use the project's own Gradle wrapper, print only what matters (`--verbose` prints
everything) and pass what follows `--` to Gradle.

While `kun dev` runs: `r` apply, `R` apply and restart the activity, `i` reinstall, `s` device
window on/off, `l` app log on/off, `h` help, `q` quit. Closing the scrcpy window does not end
the session. An emulator that `kun dev --device NAME` had to start runs without a window of its
own and is stopped at the end.

Every command has `--json` and stable exit codes for scripts, plugins and agents: see
[docs/CLI.md](docs/CLI.md), and [docs/PROTOCOL.md](docs/PROTOCOL.md) for the event stream of
`kun dev`.

## How reload works

A saved file takes the fastest way that is certain to be right. If one does not fit, the next
takes over by itself and the reason is printed.

1. **Literal.** Only constants changed, such as a text, a number or a colour: they are patched in
   the running app without compiling. The real compiler checks the result in the background and
   its code replaces the patch if there is any difference. A constant that the compiler may have
   used in another way (a `const val`, a condition, a range, an ambiguous line) is not patched.
2. **Warm compiler.** The body of a function changed. A JVM that stays warm compiles the file with
   the project's own Kotlin compiler, plugins, arguments and D8, all taken from Gradle, and the
   new code replaces the old in the running process (JDWP `RedefineClasses`). Compose then draws
   the screen again.
3. **Gradle.** Everything else. Changes that may affect other files (signatures, `const`,
   `inline`), Java files, new files, and modules with KSP or kapt are compiled by Gradle and still
   swapped if Android allows it. New classes, lambdas and methods, resources, the manifest and
   build scripts need a reinstall, which is done automatically.

A compile error is printed with file and line, and the running app is not touched.

The warm compiler is used for a module only after its output was found byte for byte equal to
Gradle's. Nothing is written into the project's build files or Gradle's own outputs, so you can use
Gradle or an IDE next to it.

### Timings

From saving the file to the new code running, in a small Compose app:

| Way | Time |
|---|---|
| Literal, an edit every few seconds | about 0.15 s (0.10 to 0.30 s) |
| Literal, edits right after one another | about 0.2 to 0.3 s |
| Warm compiler | 1 to 2 s, less after some minutes of use |
| Gradle, swapped | 4 to 5 s |
| Reinstall | 8 to 14 s |

Measured on an Intel i5-6500 (4 cores, 2015) with 15 GB of memory and an Android 14 emulator on
the same machine, with other work running. The first literal edit after a start can take a second.

The warm compiler needs about 1 GB of memory and is ready 15 to 20 seconds after the start; until
then Gradle does the work. `kun dev --compiler gradle` goes without it.

## Limits

- `kun dev`, `kun run` and `kun install` know only the plain `debug` variant: no product flavors.
- Compose state in `remember` survives a literal edit if the constant is only used in the bodies of
  composables. Otherwise it is reset, in the changed part of the screen or everywhere, and the
  result says so. `rememberSaveable` and ViewModels stay.
- Screens made of Views are not redrawn by themselves: the new code runs at the next call. Press
  `R` to see it at once.
- Changes live in the memory of the process. If the app is closed and opened, the last installed
  code runs; the next save applies everything again.
- After `kill -9` on macOS and Windows, scrcpy and a running build are left behind (on Linux they
  end with kun).
- Only one debugger can be attached to a process at a time. That of Android Studio gets in the way.
- Reload uses internal hooks of Compose that may change in a future version.
- `kun check` and `kun lsp` are no Kotlin compiler: they miss errors that a build finds.
- Tested on Linux with an Android 14 emulator. Phones, macOS and Windows are untested; the code
  is only known to compile there.
- An app without an activity (template `none`) can be built and installed, but not run.

## Development

```sh
make test                  # go vet, go test and the Neovim plugin against a fake kun
go test -race ./...
# the whole story on a real device; apps named dev.kun.* are installed and removed:
KUN_E2E_DEVICE=emulator-5554 KUN_E2E_WRAPPER=/a/project/with/gradlew go test ./e2e -v -timeout 40m
# the warm compiler against Gradle, byte for byte (internal/hot/parity_test.go):
KUN_PARITY=edits.txt go test ./internal/hot -run Parity -v
# random literal edits against the real compiler; use a copy of a project (internal/hot/oracle_test.go):
KUN_ORACLE=/copy/of/a/project go test ./internal/hot -run Oracle -v -timeout 60m
```

`internal/helper/helper.jar` is built from `internal/helper/java` by `build.sh`. What is planned is
in [ROADMAP.md](ROADMAP.md).

MIT license.
