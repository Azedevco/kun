# kun roadmap

One binary for Kotlin app development: create, run with instant reload, language server, build, test.
KotlinStudio and the Neovim plugin are front ends of the same binary.

Priority: **P0** first release, **P1** soon after, **P2** nice to have.

## 1. Instant reload
- [x] P0 1.1 Warm Kotlin compiler and D8, no Gradle for body edits
- [x] P0 1.2 Literal path: patch constants without compiling
- [x] P0 1.3 Accumulate successive literal edits; undo works
- [x] P0 1.4 Real compile in the background after a literal push; correct the app if it differs
- [x] P0 1.5 Keep `remember` state whenever Compose allows it
- [x] P0 1.6 Persistent debugger connection; survive app restart and device loss
- [x] P0 1.7 Automatic fallback order: literal, warm compiler, Gradle, reinstall; always say which and why
- [ ] P1 1.8 Push unsaved buffers from editors (see colours change while typing)
- [ ] P1 1.9 Resource values (strings, colours, dimens) without reinstall
- [ ] P1 1.10 Product flavors and custom build types
- [ ] P1 1.11 Structural edits in place (new functions, lambdas); evaluate Compose HotSwan as an optional engine
- [ ] P1 1.12 Benchmark against Compose HotSwan and Compose Hot Reload on one app and machine
- [ ] P1 1.13 View-based screens: redraw after a swap
- [ ] P2 1.14 KSP / Room / Hilt projects on the warm path
- [ ] P2 1.15 Compose Desktop target
- [ ] P2 1.16 Several devices at once
- [ ] P2 1.17 iOS simulator (needs a Mac)

## 2. The kun command
- [x] P0 2.1 Rename kotlin-hot to kun: binary, module, docs, socket and cache paths
- [x] P0 2.2 `kun dev`: build, install, mirror, reload on save
- [x] P0 2.3 `kun new`: interactive and with flags
- [x] P0 2.4 `kun lsp`: the KotlineLSP server built in; its source is in `lsp/`, which still builds `kotlin-lsp` on its own
- [x] P0 2.5 `kun build`, `kun run`, `kun test`, `kun install`, `kun clean` with readable errors
- [x] P0 2.6 `kun doctor`: checks JDK, SDK, adb, scrcpy, device, project
- [x] P0 2.7 `kun devices`, `kun emulator`
- [x] P0 2.8 All messages, help and docs in English
- [x] P1 2.9 `kun logs`: logcat of the app, filtered and coloured, stack traces with file:line
- [x] P1 2.10 Shell completion: bash, zsh, fish
- [ ] P1 2.11 `kun add <library>`: version catalog aware
- [x] P1 2.12 `kun fmt`, using the LSP formatter
- [x] P1 2.13 `kun check`: diagnostics of the whole project without Gradle
- [ ] P1 2.14 `kun.toml` for optional project settings
- [ ] P1 2.15 `kun doctor --fix`: install missing SDK parts after asking
- [ ] P2 2.16 `kun outdated`, `kun upgrade`
- [ ] P2 2.17 `kun release`: signed APK / AAB
- [ ] P2 2.18 `kun repl` and running a single .kt file
- [ ] P2 2.19 Wireless adb pairing with a QR code
- [ ] P2 2.20 `kun clean --caches` with a size report

## 3. Project templates
- [x] P0 3.1 Port the KotlinStudio wizard templates: Compose, Views, empty, Kotlin Multiplatform
- [x] P0 3.2 Every template builds and hot reloads out of the box (`none` has no activity: it builds and installs)
- [ ] P1 3.3 More templates: Compose with navigation, library, plain Kotlin CLI
- [ ] P1 3.4 Use a git repository as a template
- [ ] P2 3.5 Ktor server template, app + server template

## 4. Editors
- [x] P0 4.1 Neovim plugin: reload, errors as diagnostics, status line, LSP set-up through `kun lsp`
- [x] P0 4.2 KotlinStudio uses kun for reload, LSP and new projects
- [ ] P1 4.3 VS Code extension
- [ ] P2 4.4 Helix, Zed and Emacs set-up guides

## 5. AI agents
- [x] P0 5.1 `--json` on every command, stable exit codes
- [ ] P1 5.2 `kun shot`: screenshot of the app after a reload
- [ ] P1 5.3 `kun ui`: read the screen as text, tap and type
- [ ] P1 5.4 `kun mcp`: MCP server over the same commands
- [ ] P2 5.5 Agent guide generated into the project on request

## 6. Quality
- [x] P0 6.1 Unit, race and emulator end-to-end tests for every reload path
- [x] P0 6.2 Compare literal patches with the real compiler on real projects
- [x] P0 6.3 Independent review of engine, clients and first-use experience
- [x] P0 6.4 No processes, forwards or locks left behind
- [x] P0 6.5 README: install, quick start, limits, measured timings
- [ ] P1 6.6 Physical phone test
- [ ] P1 6.7 CI workflow (written in `.github/workflows/ci.yml`, not run yet)
- [ ] P1 6.8 macOS and Windows tests

## 7. Distribution
- [x] P0 7.1 install.sh and Makefile, static binaries
- [ ] P1 7.2 Check the name kun: packages, domain, trademarks
- [ ] P1 7.3 Signed releases with checksums, `kun self-update`
- [ ] P1 7.4 AUR, Homebrew, Scoop
- [ ] P2 7.5 Website, demo video
