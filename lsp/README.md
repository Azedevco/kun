# kotlin-lsp (Go)

English | [Azərbaycanca](README.az.md)

A fast, minimal Kotlin language server written in Go. It is a single static binary with zero
dependencies (only the Go standard library). It needs no JVM, no Gradle and no Kotlin compiler,
and it starts in milliseconds.

Target language level: **Kotlin 2.3** syntax (2.0-2.2 included).

It is not a compiler. Its diagnostics are designed so that a reported error is a real error
("zero false positives"); when the analysis is unsure it stays silent. See
[How the unresolved-reference check decides, and its limits](#how-the-unresolved-reference-check-decides-and-its-limits).

## Supported Kotlin features

| Feature | Version |
|---|---|
| Context parameters: `context(logger: Logger) fun f()` | 2.2 |
| Old context receivers `context(Logger)` produce a deprecation warning | 2.2 |
| `when` guard conditions: `is Circle if r > 0 ->` | 2.2 |
| Multi-dollar interpolation: `$$"""{"x": "$${value}", "price": "$10"}"""` | 2.2 |
| Non-local `break`/`continue` inside lambdas | 2.2 |
| Explicit backing fields: `val city: StateFlow<String>` + `field = MutableStateFlow("")` (in the declaring file the property has the field's type: `city.value = x`, `city.update { }`) | 2.3 |
| Nested type aliases | 2.3 |
| `data object`, `..<` (rangeUntil), `enum.entries` | 1.9 |
| Definitely non-nullable types `T & Any`, `value class`, `fun interface`, `sealed interface` | 1.7+ |
| Nested block comments, raw strings, `` `backtick` `` identifiers, unsigned literals | - |

## Features

### Diagnostics

Every diagnostic has a `source` of `kotlin` and a stable `code`.

| Code | Severity | Example message |
|---|---|---|
| `SYNTAX` | error (warning for e.g. deprecated context receivers) | parse errors, unbalanced brackets |
| `UNUSED_IMPORT` | warning (tagged "unnecessary") | `Unused import directive 'a.b.C'` |
| `DUPLICATE_IMPORT` | warning (tagged "unnecessary") | `Duplicate import 'a.b.C'` |
| `REDECLARATION` | error | `Redeclaration: class Foo` (also `Conflicting declarations: ...` for properties) |
| `REDECLARATION` (functions) | error | `Conflicting overloads: fun f(x: Int)` |
| `VAL_REASSIGNMENT` | error | `'val' cannot be reassigned.` |
| `UNUSED_VARIABLE` | warning (tagged "unnecessary") | `Variable 'x' is never used` (not reported under `@Suppress("UNUSED_VARIABLE")` or `@Suppress("unused")` on the variable, an enclosing declaration or the file) |
| `UNRESOLVED_REFERENCE` | error | `Unresolved reference 'foo'.` |
| `NAMED_PARAMETER_NOT_FOUND` | error | `Cannot find a parameter with this name: foo` |
| `TOO_MANY_ARGUMENTS` | error | `Too many arguments for 'fun f(a: Int)'` |
| `NO_VALUE_FOR_PARAMETER` | error | `No value passed for parameter 'b'` |
| `ARGUMENT_TYPE_MISMATCH` | error | `Argument type mismatch: actual type is 'String', but 'Int' was expected.` |
| `NULL_FOR_NONNULL_TYPE` | error | `Null can not be a value of a non-null type 'String'.` |
| `INITIALIZER_TYPE_MISMATCH` | error | `Initializer type mismatch: expected 'Int', actual 'String'.` (e.g. `val x: Int = "abc"`) |
| `UNSAFE_CALL` | error | `Only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type 'String?'.` |

`UNRESOLVED_REFERENCE`, the call checks and `UNSAFE_CALL` need the project's libraries; see
[Dependencies](#dependencies-and-libraries). Without them the server only reports the checks that do
not depend on libraries (syntax, imports, redeclarations, `val` reassignment, unused variables, and
call checks restricted to capitalized callees such as constructors).
Diagnostics are not computed for `.kts` scripts (the semantic checks are skipped there) or for
library stubs.

### Editing features

- **Hover**: signature, inferred type (`val v = Vm()` shows `val v: Vm`), and KDoc (`@param`,
  `@return`, ...). For library symbols the KDoc is read from the library's `-sources.jar`
  (downloaded and indexed in the background; a hover waits at most 2 seconds for a library's
  documentation index, otherwise it shows the declaration without docs).
- **Completion**: local scope, members after `.` (inheritance, extensions, smart casts), standard
  library, keywords, snippets, **auto-import** from other packages, `import`/`package` paths,
  annotations. Trigger characters: `.` `:` `@` `$`.
- **Go to definition / declaration / type definition / implementation**
- **Find references**, **document highlight**, **rename** (including `$x` -> `${newName}` in string
  templates). Rename refuses (with an error naming the first such place) when some use of the name
  could not be resolved, for example a member access on a receiver whose type is not inferred:
  renaming only the resolved uses would silently break the others. Find references lists only the
  uses it could resolve.
- **Signature help** (overloads, active parameter; triggered by `(` and `,`)
- **Call hierarchy** (`textDocument/prepareCallHierarchy`, incoming / outgoing calls) for functions
  and classes. Incoming calls are the resolved references grouped by the function, constructor,
  `init` block, property or class they occur in; a class's incoming calls are its instantiations
  (`Foo(...)`, `::Foo`), not type uses. Outgoing calls are the calls (and `::f` references) in the
  body, except those inside nested local functions and classes, which are listed under those. Like
  find references, a call whose receiver type is not inferred is not listed.
- **Type hierarchy** (`textDocument/prepareTypeHierarchy`, supertypes / subtypes). Supertype entries
  are resolved from the declaring file (a qualified `a.b.Base` must match by qualified name); a
  project class counts as a subtype only when its supertype entry resolves to the item, so a
  same-named class in another package is not mixed in. Bundled builtins (`Any`, `Comparable`, ...)
  have no source location and are not listed.
- **Selection range** (expand / shrink selection): the word, the postfix call chain up to it and then
  the whole chain (`a.b.c(x).d`), string contents and the literal, the statement, each bracket's
  contents and the bracket pair, the declaration's signature and body, the declaration (with its
  KDoc), up to the file. Purely syntactic, so it works on broken code.
- **Document / workspace symbols**, **folding ranges**
- **Semantic tokens**: `full`, `full/delta` (one edit replacing the changed middle of the previous
  result) and `range` (only the visible lines are resolved, which keeps big files fast)
- **Inlay hints** (inferred types)
- **Formatting** (document and range; raw string contents are left alone). The indentation follows
  the Kotlin coding conventions: one level per bracket, continuation lines one level below where
  their expression started, property accessors (`get()`, `private set`) below their property,
  comment lines with the code that follows them.
- **Code actions**: remove unused import, `val` -> `var`, `Import 'pkg.Name'`, organize imports,
  remove an unused variable (`val x = f()` becomes `f()`, keeping the initializer's side effects;
  `val _ = …` is not offered because a local `_` needs a recent Kotlin)
- Incremental document sync (UTF-16 positions); `.kt` and `.kts` files
- **Watched files**: clients that support dynamic registration are asked to watch `**/*.kt` and
  `**/*.kts` (and deletions of folders), so external changes (`git checkout`, generated sources,
  another editor) update the index. Created and changed files are (re)loaded unless they lie in a
  directory the initial scan skips (`build/` except `build/generated`, hidden directories, ...);
  a deleted folder drops every file under it. Open documents always keep the editor's text.

## Install and build

```sh
git clone https://github.com/Azedevco/kun && cd kun
go build -o kotlin-lsp ./lsp/cmd/kotlin-lsp
# or
go install github.com/Azedevco/kun/lsp/cmd/kotlin-lsp@latest
```

Put the resulting `kotlin-lsp` binary on your `PATH`. Run the tests with `go test ./...`.

## Command line

```sh
kotlin-lsp                  # speak LSP over stdio (what editors run)
kotlin-lsp check src/ F.kt  # print diagnostics for files/directories (for CI)
kotlin-lsp fmt File.kt      # format files in place (--indent N / --tabs; honours .editorconfig)
kotlin-lsp deps [DIR]       # resolve and download the Gradle project's libraries
kotlin-lsp --version        # print version and Kotlin language level
kotlin-lsp --log /tmp/kls.log   # server mode: write logs to a file (default: stderr)
kotlin-lsp --stdio          # accepted for editor compatibility (stdio is the only transport)
```

### `check` (CI usage)

`kotlin-lsp check PATH...` accepts files and directories (directories are scanned recursively;
`build/`, `.git/`, `.gradle/`, `.idea/`, `out/`, `node_modules/`, `.kotlin/`, `target/` and other
dot-directories are skipped, except `build/generated`, which holds KSP/kapt output). Each
diagnostic is printed to stdout as:

```
path/File.kt:12:5: error: Unresolved reference 'foo'. [UNRESOLVED_REFERENCE]
```

(path relative to the working directory, 1-based line and column, severity `error`, `warning`, `info`
or `hint`).

- **Exit code**: `0` if no *error* was found (warnings do not fail the run), `1` if at least one error
  was found, `2` if a path cannot be read.
- If the first path lies inside a Gradle project, `check` resolves the libraries first (downloading
  them into the cache if needed, with progress on stderr), so the library-dependent diagnostics
  (`UNRESOLVED_REFERENCE`, call checks, `UNSAFE_CALL`) are active. In CI, run `kotlin-lsp deps`
  once (and cache the cache directory, see below) so that `check` does not download anything.
- Inside a Gradle project the whole project is indexed (other modules and source sets,
  `build/generated/**`) whatever paths are named, and only the named files and directories are
  reported: `check app/src/main` gives the same diagnostics for those files as `check .`.
- If the first path is not inside a Gradle project, `check` says so on stderr (the
  library-dependent checks are then off) and lists the Gradle projects found up to three levels
  below it, e.g. `apps/android`.

```sh
kotlin-lsp deps . && kotlin-lsp check .
```

### `fmt`

`kotlin-lsp fmt [--indent N | --tabs] File.kt...` rewrites files in place. The indentation unit is
`--indent N` (N spaces) or `--tabs` when given, otherwise what the files' `.editorconfig` says
(`indent_style`, `indent_size`, `tab_width`, in the sections matching the file, up to a
`root = true` file), otherwise 4 spaces. The editor's `textDocument/formatting` request uses the
`FormattingOptions` the editor sends. Exit code `2` on I/O errors or a bad option.

### `deps`

`kotlin-lsp deps [DIR] [--offline] [--force|-f]` finds the Gradle project containing `DIR` (default:
the current directory), resolves its libraries without Gradle or a JVM, downloads them, and prints
the log followed by the local path of every jar on the classpath (one per line). Exit code `0` on
success, `1` if resolution failed, `2` if `DIR` is not inside a Gradle project.

What it reads and resolves:

- the outermost `settings.gradle(.kts)` (module `include(...)` list, repositories); if there is no
  settings file, the nearest `build.gradle(.kts)`
- every module's `build.gradle(.kts)`: `implementation`/`api`/`compileOnly`/`runtimeOnly` (and
  variant-prefixed names such as `debugImplementation`) dependencies in
  string notation (`"g:a:v"`, `"g:a:$version"`), map notation (`group = ..., name = ..., version = ...`),
  `kotlin("...")` shortcuts, `files(...)` / `fileTree(...)` local jars and aars; `project(...)`
  dependencies are skipped (module sources are indexed directly)
- dependencies added by convention plugins (`build-logic`, `buildSrc`): `"implementation"(libs.findLibrary("x").get())`,
  `add("api", ...)`, `platform(bom)`
- version catalogs: `gradle/libs.versions.toml` (`libs.xxx` accessors and `libs.bundles.xxx`)
- `gradle.properties` for `$property` / `${property}` versions
- BOMs: `platform(...)` / `enforcedPlatform(...)`
- repositories: Google Maven and Maven Central are always used, plus any `maven { url ... }` found in
  the build files
- transitive dependencies: Gradle module metadata (`.module` files, picking the Android/JVM compile
  variant) with a fallback to POMs (parent and import-scope BOM merging, property expansion); the
  highest version wins; failures of single artifacts are logged, not fatal
- `.aar` archives (their `classes.jar` is extracted)
- Android projects: `android.jar` for the `compileSdk` (read from the build files or from a
  `build-logic`/`buildSrc`/convention-plugin source; if it is not found anywhere the newest
  platform is used). It is taken from a local SDK (`ANDROID_HOME`, `ANDROID_SDK_ROOT`,
  `~/Android/Sdk`, `~/Library/Android/sdk`) or downloaded from Google's SDK repository.
- the Kotlin standard library, when the Kotlin Gradle plugin version is known

The result (the classpath) is cached per project, keyed by a hash of the build files. `--offline`
only uses files already in the cache; `--force` ignores the cached classpath.

**When to run it**: normally never by hand; the language server does the same thing in the
background when it starts. Run `deps` before the first `check` in CI, to pre-warm the cache on a
machine, or to see why libraries are not resolved (the log shows each failure). Re-running it
after you change dependencies is also safe: unchanged build files reuse the cache.

## Dependencies and libraries

When the server starts (and when the first Kotlin file is opened) it looks for a Gradle project and,
in the background, resolves, downloads and indexes its libraries. A cached classpath is used
immediately and refreshed when the build files change. Clients that support
`window/workDoneProgress` see a `$/progress` report titled "Kotlin libraries" (reading Gradle build,
download/indexing messages, then "N libraries indexed in X s"). If resolution fails and nothing was
cached, a `window/showMessage` warning is sent.

Library classes are turned into Kotlin declaration stubs (cached) so that completion, navigation,
hover and the checks see them. For hover documentation the matching `-sources.jar` of each library
is downloaded (when it exists; "not published" is remembered so the repository is not asked again)
and its KDoc/Javadoc is indexed.

Until the libraries are loaded, the library-dependent checks are off; the editing features work on
workspace sources and the bundled standard library stubs.

A repository that cannot be reached at all (the host name does not resolve, the connection is
refused, or the connection keeps failing through every retry; e.g. the retired
`maven.pkg.jetbrains.space`) is skipped for the rest of the resolution after its first failure, and
the other repositories are still asked. A file is only recorded as "not published" when some
repository answered; when none did (offline) nothing is recorded, so the next online run downloads it.

## Kotlin Multiplatform (KMP)

A module is treated as multiplatform when its build script applies the multiplatform plugin
(`kotlin("multiplatform")`, `org.jetbrains.kotlin.multiplatform`, `alias(libs.plugins.kotlinMultiplatform)`,
...) or has `src/commonMain`. Its code lives in `src/<set>/kotlin` (`commonMain`, `androidMain`,
`iosMain`, `jvmMain`, `desktopMain`, `jsMain`, `wasmJsMain`, `nativeMain`, `appleMain`, the
per-target sets such as `iosArm64Main`, and the matching `*Test` sets).

- **Source set visibility.** The source set graph comes from Kotlin's default hierarchy template, the
  targets declared in the build script (`androidTarget()`, `jvm("desktop")`, `iosArm64()`, `js { }`,
  ...), custom sets with `dependsOn` (`val mobileMain by creating { dependsOn(commonMain.get()) }`,
  `iosMain.get().dependsOn(x)`, `getByName("x") { dependsOn(...) }`,
  `configure(listOf(iosMain, jvmMain)) { get().dependsOn(x) }`) and `applyHierarchyTemplate { group("x") { withJvm() } }`.
  Code in a set sees its own declarations and those of the sets it depends on (transitively); a test
  set also sees its main set and the test sets of those dependencies. So `commonMain` never resolves
  to `androidMain` code: go to definition, hover, completion and auto-import only offer what the set
  can see, and a name declared only in another platform's set is reported as unresolved. Across
  modules, sets match by name (`commonMain` sees a dependency's `commonMain`; Android code may also
  use a dependency's JVM variant). A non-KMP module (an Android app's `src/main`) sees the sets that
  are compiled for Android or the JVM.
- **expect / actual.** A use in `commonMain` resolves to the `expect` declaration; in a platform set,
  where both are visible, to that set's `actual`. Go to definition on the name of an `expect`
  declaration lists its `actual`s, and on an `actual` goes back to the `expect`;
  `textDocument/implementation` on an `expect` (or a use of it) lists the actuals. Hover shows the
  source set and the role (`expect` · actual: androidMain, iosMain). Missing actuals are not reported.
- **Platform APIs.** In a set that is compiled for a non-JVM target too (`commonMain` of a module
  with iOS or JS targets, `iosMain`, ...), `java.*`, `javax.*` and `android.*` are not visible: an
  import of them is reported as unresolved, and they are not offered for completion or auto-import.
  In `androidMain`/`jvmMain` (and sets shared only by JVM targets) they resolve as usual.
- **Libraries.** The server indexes the JVM/Android variants of the dependencies. They describe the
  API of the JVM-based sets, and `commonMain`'s API is a subset of them. For a set compiled only for
  other platforms (`iosMain`, `jsMain`, `wasmJsMain`, `nativeMain`, ...) they are not that set's API
  (`platform.UIKit`, `kotlinx.cinterop`, iOS-only members of common classes), so the
  library-dependent checks (unresolved references, calls, unsafe calls, opt-in, delegates) are not
  run there; syntax, imports, redeclarations, `val` reassignment and unused variables still are.
- **When unsure, permissive.** A set whose dependencies the server cannot work out (an unusual
  build script, a convention plugin) sees everything and is visible from everywhere, and its
  libraries are not trusted; a module whose targets are unknown keeps the java.* API visible.

## Cache

| What | Where |
|---|---|
| Cache root | `$KOTLIN_LSP_CACHE` if set, otherwise `<os.UserCacheDir()>/kotlin-lsp` (Linux: `$XDG_CACHE_HOME/kotlin-lsp` or `~/.cache/kotlin-lsp`; macOS: `~/Library/Caches/kotlin-lsp`; Windows: `%LocalAppData%\kotlin-lsp`); if no user cache directory exists, the system temp directory is used |
| Downloaded artifacts | `<cache>/maven/` (jars, aars, POMs, module metadata, sources jars) |
| Resolved classpaths | `<cache>/projects/*.json` |
| Generated library stubs | `<cache>/stubs/` |
| `android.jar` downloads | `<cache>/android/` |

Override with the `KOTLIN_LSP_CACHE` environment variable (e.g. to put it on a CI cache volume).
To clear it, delete the directory (`rm -rf ~/.cache/kotlin-lsp`); everything is re-created on demand.
To force only a re-resolve of one project, run `kotlin-lsp deps --force DIR`.

## Editor configuration

### initializationOptions

| Key | Type | Default | Meaning |
|---|---|---|---|
| `dependencies` | boolean | `true` | Resolve, download and index the Gradle project's libraries. `false` disables it (no library-based diagnostics, no library hover/completion). |
| `offline` | boolean | `false` | Never touch the network; use only what is already in the cache (including for sources jars and `android.jar`). |

Unknown keys are ignored.

### Neovim (0.11+)

```lua
vim.lsp.config('kotlin_go', {
  cmd = { 'kotlin-lsp' },
  filetypes = { 'kotlin' },
  root_markers = { 'settings.gradle.kts', 'settings.gradle', 'build.gradle.kts', '.git' },
  init_options = { dependencies = true },
})
vim.lsp.enable('kotlin_go')
```

### Helix (`languages.toml`)

```toml
[language-server.kotlin-go]
command = "kotlin-lsp"
config = { dependencies = true }

[[language]]
name = "kotlin"
language-servers = ["kotlin-go"]
```

In Helix the language-server `config` table is sent as the LSP `initializationOptions`, and the server
reads the key `dependencies` from there, so this config is correct. Since `dependencies` already
defaults to `true`, the line is optional; use `config = { dependencies = false }` to turn library
loading off.

### Zed (`settings.json`)

```json
{
  "lsp": {
    "kotlin-go": {
      "binary": { "path": "kotlin-lsp" },
      "initialization_options": { "dependencies": true }
    }
  },
  "languages": { "Kotlin": { "language_servers": ["kotlin-go"] } }
}
```

### VS Code

Use any generic LSP-client extension and point it at the binary: `command: kotlin-lsp`,
`languageId: kotlin` (file patterns `**/*.kt`, `**/*.kts`), and pass
`initializationOptions: { "dependencies": true }` if the extension supports it.

## How the unresolved-reference check decides, and its limits

**Philosophy.** The check must never report a false positive. It is not a Kotlin compiler: it has no
full type inference or overload resolution. So it only reports a name when it can *prove* from the
indexed code that nothing could have that name, and it stays silent in every other case. A missing
diagnostic is acceptable; a wrong one is a bug.

### Preconditions (the whole check is off otherwise)

1. The project's libraries are indexed, and the Kotlin standard library is among them (it is when
   the Kotlin Gradle plugin version is known). Until the background load has finished, nothing is
   reported.
2. The file is a normal `.kt` file: not a `.kts` script, not a library stub.
3. **The imports-must-resolve gate**: every `import` in the file must name something the index
   knows (a package, class, top-level function/property, or a member of a class/object). Star imports
   need a known package. If a single import does not resolve (a library that is missing from the
   classpath, generated code that is not on disk), the whole file is skipped, because the missing
   code could provide anything. Imports of generated-looking names (`R`, `BuildConfig`, `...Binding`,
   `Dagger...`, ...) count as resolved.

### Unqualified names (`foo`)

Reported once the preconditions hold (the Kotlin stdlib is indexed). The platform is indexed too:
`android.jar` for Android projects, and for plain JVM projects `java.base` of the installed JDK
(from `$JAVA_HOME/jmods` or the JDK behind `java` on `PATH`). Without either, a built-in list of
`java.lang` names is used and files importing unindexed `java.*`/`javax.*` are skipped. And:

- the name is not declared **anywhere** the index knows: workspace sources, libraries, bundled
  builtins, names of `.java` files in the project, and names that `.proto` files generate
- it is not a soft keyword/modifier or implicitly declared name (`it`, `field`, `value`, `args`,
  `Companion`, `_`, `by`, `get`, `set`, ...)
- it is not a generated-code name: `R`, `BuildConfig`, `Res`, `Manifest`, and names ending in
  `Binding`, `_Impl`, `_Factory`, `_MembersInjector`, `Directions`, `Args`, or starting with `Dagger`
  or `Hilt_` (a `Dagger...` name is reported when no such class can exist: every `@Component` is in
  the workspace and none is declared in Java or through Anvil; see [Generated code](#generated-code))
- it is not introduced by an import, including an alias import (`import a.B as C`)
- it does not resolve through ordinary scope lookup (locals, parameters, members of enclosing
  classes, implicit `this`, known lambda receivers)
- it is not inside a lambda whose implicit receiver is not fully known (builder DSLs, `with`/`apply`
  blocks over unknown types): the name might be a member of that receiver
- it is not an annotation use-site target or label, a callable reference (`::name`), a named
  argument or function-type parameter name (`name:` / `name =`), or an unmodelled lambda parameter
  (`name ->`)

### Members (`receiver.foo` / `receiver?.foo`)

Reported only when:

- the receiver expression is **certain**: a literal, `this` (with a known implicit receiver),
  `x!!`, `(x as T)`, or a chain of names/calls where every step resolves to a single known type
  (overloads must agree on the result type, inferred variable types must themselves be certain,
  generic returns must be bound from the receiver/arguments). Anything else (`super`, `this@label`,
  expressions with top-level operators such as `?:`, callable references, delegated properties,
  `vararg`s) makes it uncertain
- the receiver chain does not start at an import alias
- the receiver's class (every class that shares its simple name, with type aliases followed) has a
  **fully known hierarchy**: every supertype resolves, none is a partial builtin stub, an `expect`
  or annotation class, or an enum entry body
- no member (including `equals`/`hashCode`/`toString`, enum `name`/`ordinal`/`entries`/`values`,
  data class `copy`/`componentN`, companion/static members, nested declarations) has that name
- no extension of that name could apply: any extension whose receiver is the type, a supertype, a
  type parameter or `Any` (or one that is not understood) silences the report, and so does any
  member extension of that name (it may depend on implicit receivers)
- if the value was checked with `is`/`!is`/`as`/`as?`/`assertIs<T>` earlier in the same declaration
  (`if (x !is T) return` smart-casts what follows), the member must be absent from those smart-cast
  types too (and those types must be known)
- a type is looked up the way the file that wrote it sees it: a member's declared type (`List<Payout>`
  in another file, type arguments included) by that file's package and imports, a qualified type
  (`Step.Waiting`, `okhttp3.Request.Builder`) segment by segment, and a nested class is not taken
  for a top-level class of the same name outside its outer class unless imported
- static members of Java classes include those inherited from superclasses and implemented
  interfaces (`FrameLayout.LayoutParams.WRAP_CONTENT`, `DatePickerDialog.BUTTON_POSITIVE`)
- neither the name nor the receiver type looks generated (see above)

### Calls (`NAMED_PARAMETER_NOT_FOUND`, `TOO_MANY_ARGUMENTS`, `NO_VALUE_FOR_PARAMETER`)

A call is judged only if every declaration that might be its callee is known and *no* candidate
accepts the arguments. The candidate set is the union of every function and constructor of that
simple name in the workspace, libraries and builtins that is visible from the file (same package,
default imports, explicit/star imports), plus extensions and member extensions. The call is skipped
(not judged) when:

- the file has syntax errors, is a script, or has an unresolved star import; calls of names that
  come from an unresolved import are skipped
- a property, parameter, local, object or type alias of that name could be invoked through
  `invoke` (a function-typed value)
- the call is an infix call, a callable reference, an annotation, a declaration name, preceded by a
  `<`, or the callee is an import alias
- a labeled trailing lambda or a trailing lambda on the next line is involved, or an argument list
  cannot be split reliably
- a candidate is a Java library method: parameter names are unreliable, so named arguments are not
  judged and literal types are not compared
- a candidate is `expect`, has an unknown signature, or the receiver of a qualified call is not
  certain (same rules as for members), or has a smart cast
- the callee is a generated-looking name, a standard well-known name (`let`, `run`, `apply`, `to`,
  `lazy`, ...), a modifier or soft keyword
- when no platform jar is indexed: `java.lang` names, `*Exception` and `*Error` constructors
- when the standard library is not indexed at all: every non-capitalized callee, and every qualified
  call
- inside a lambda with an unknown implicit receiver (unqualified calls)

Literal mismatches (`ARGUMENT_TYPE_MISMATCH`, `NULL_FOR_NONNULL_TYPE`, `INITIALIZER_TYPE_MISMATCH`) are
reported only for plain literals (numbers, strings, chars, booleans, `null`) passed to a parameter /
assigned to a property whose declared type is a known scalar type or a user-defined class, when
*every* candidate that accepts the call rejects the literal.

### Unsafe calls (`UNSAFE_CALL`)

`x.foo` is reported only when `x` is a **stable** value whose declared nullable type is certain:
a `val`, parameter, lambda parameter or call result; never a `var`, a delegated property, a `vararg`
or a `for` variable. The initializer of a `val` must itself be certainly nullable (so
`val s: String? = "x"`, which smart-casts, is skipped). Further:

- the access must use a plain `.` on a chain without `?.`, `!!`, `::` or `?:`
- the name must exist as a member or extension of the receiver (otherwise it is an unresolved
  reference, not an unsafe call), and no extension of that name may accept a nullable receiver
  (`let`, `isNullOrEmpty`, `orEmpty`, ...)
- **null-evidence heuristic (smart casts)**: any *textual* sign in the same function before the use
  silences it: `x == null`, `x != null` (also `===`, `!==`) in any position, `x is`/`!is`/`as`/`as?`,
  `x!!`, `x ?: `, `x?.`, `requireNotNull(x)`/`checkNotNull(x)`/`require`/`check`/`assert`,
  `x.isNullOrEmpty()`/`isNullOrBlank()`, or `when (x)`. It does not track control flow, so
  `if (x == null) return` followed by uses is (correctly) silent, but so is an unrelated earlier
  comparison of the same name.
- a control-flow pass refines this: `when (x?.p) { "k" -> x.q }` (a non-null constant branch, or any
  branch after `null ->`) and `if (x?.p == "k")` smart-cast `x`; a branch compared with a
  non-literal constant (`Intent.ACTION_VIEW ->`) is treated as unknown (silent); after
  `val v = x?.…`, uses of `x` are silent (Kotlin 2 carries `v != null` back to `x`)
- the file's imports must resolve (same gate as above), and the libraries must be indexed because
  nullability of library functions comes from them

### Generated code

Code that annotation processors, compiler plugins and the Android build generate is reconstructed
from its inputs, without running any generator, and injected into the index as synthetic
declarations (never diagnosed, never shown as definitions):

| Generator | Input | Modelled output |
|---|---|---|
| kotlinx.serialization | `@Serializable class X` | `X.serializer()`, `X.Companion` (also into an explicit companion; objects declare it directly) |
| Parcelize | `@Parcelize class P` | `writeToParcel`, `describeContents`, static `P.CREATOR` |
| Moshi | `@JsonClass(generateAdapter = true) class X` | `XJsonAdapter` (`Outer_InnerJsonAdapter` for nested classes) |
| Room | `@Database` / `@Dao` | `AppDb_Impl : AppDb`, `FooDao_Impl : FooDao` |
| Dagger | `@Component` | `DaggerX` with `builder()`, `create()`, `factory()` and an opaque `Builder` |
| Hilt | `@HiltAndroidApp` / `@AndroidEntryPoint` | `Hilt_X`, inheriting `X`'s supertypes |
| `R` | `res/**` of every source set (values XML, file names, `@+id/`), `R.txt` of the classpath's AARs | one `R` per module namespace |
| `BuildConfig` | `namespace`, `buildConfigField(...)` calls in build scripts / build logic | one per module namespace |
| View / data binding | `res/layout*/x.xml` with `viewBinding`/`dataBinding` enabled | `<ns>.databinding.XBinding` with `inflate`/`bind`/`root`, one property per view id (several spellings of the camel-cased id), data-binding `<variable>`s and `BR` |
| Navigation Safe Args | `res/navigation/*.xml` with the safeargs plugin | `XDirections.actionY(...)`, `XArgs.fromBundle(...)` with one property per `<argument>` |
| Compose Multiplatform resources | `composeResources/` | `Res.string.x`, `Res.drawable.x`, `Res.font.x`, ... in the `<pkg>.generated.resources` packages that the project imports |
| protobuf (`java_multiple_files`) | `.proto` | the top-level message/enum classes (existence only) |

A synthetic class is *exact* (unknown members of it are reported) only when the model is certain. It
is *opaque* otherwise: it exists, so imports and references resolve, but nothing is reported about its
members. A model is downgraded to opaque when the build scripts contain something the scan cannot
see through: an external Gradle plugin that is not known to leave resources and build config alone
(`google-services`, `oss-licenses`, `crashlytics`, ...; convention plugins in `build-logic`/`buildSrc` are
followed and judged by what they apply), `apply from:`, custom `res.srcDirs`, `resValue`/`buildConfigField`
with computed names, product flavors (for `BuildConfig`), two modules sharing a namespace, or a
transitive `R` without the `R.txt` of every library. Module awareness: with a non-transitive `R`
(`android.nonTransitiveRClass=true`, or AGP 8+ by default) a module's `R` holds only its own resources;
with a transitive one it holds those of its `project(...)` dependencies and libraries. A name written
in a scope the model does not cover (`import androidx.appcompat.R`, an alias import, a package other
than the module's namespace) is never judged. Hand-written or on-disk generated classes of the same
qualified name win over the model. Files under `build/generated/` are indexed (all variants) but not
diagnosed.

Set `KLS_DEBUG_GATE=1` to log, on stderr, every file the imports gate skips and the imports that did not
resolve.

### Known limitations

- **Generated code that is neither on disk nor modelled above**: KSP/kapt processors other than the
  ones listed (Glide, AutoValue, ...), `*_Factory`/`*_MembersInjector`/Hilt module classes and other
  generated names that depend on processor internals. The checker treats well-known generated name
  patterns as "might exist" (`R`, `BuildConfig`, `*Binding`, `*_Impl`, `*_Factory`, `*Directions`,
  `*Args`, `Hilt_*`, `Dagger*` unless every component is visible), loads `build/generated/**` if
  present, and indexes names and packages declared in `.java` files. If a file imports something
  that is generated but not modelled, the file may still be skipped by the imports gate; if it only
  *uses* such a name unimported, it may be reported.
- **Missing libraries**: dependencies the `deps` resolver cannot find (private repositories with
  credentials, Gradle plugins or convention plugins that add dependencies, dependencies declared in
  ways it does not parse such as computed coordinates, `project(...)` dependencies' external
  libraries declared only via custom DSL) are absent from the index. The imports gate then skips files
  that import from them, but a file that uses them only through a wildcard/transitive type can still be
  affected.
- **Dependency resolution is approximate**: it takes the highest version for conflicts and does not
  model Gradle's full conflict resolution, constraints, exclusions or variant selection beyond the
  Android/JVM compile heuristic.
- **Type inference is heuristic**: no flow typing beyond the textual smart-cast evidence above,
  no overload resolution by argument types, no inference of generic lambdas beyond known function
  types. Uncertain means silent, so this reduces coverage rather than causing false positives.
- `.kts` scripts get no semantic diagnostics; the Gradle DSL is not modelled.
- Only the first 20,000 Kotlin files of the workspace are indexed.

## Performance

### Language server latency and memory

We tested KotlineLSP (`cde2659`) and [JetBrains Kotlin LSP](https://github.com/Kotlin/kotlin-lsp)
(`271.3588.0`) on the same Linux machine using a single Kotlin file outside a Gradle project.
Both servers received the same LSP requests over stdio to complete `gre` to the local variable
`greeting`.

| Metric | KotlineLSP | JetBrains Kotlin LSP |
|---|---:|---:|
| Process launch to LSP initialization response | 132 ms | 9.46 s |
| Process launch to first completion containing `greeting` | 145 ms | 15.2 s |
| Median latency for 20 subsequent completion requests | 4.3 ms | 151 ms |
| Resident memory (RSS) after 10 seconds idle | 15.6 MiB | 687.8 MiB |

In this test, repeated completion requests took about **35× less time** and idle RSS was
**97.7% lower** with KotlineLSP.

Latency figures are medians across four KotlineLSP runs and results from one JetBrains run.
We measured RSS separately for each server and its child processes after 21 successful
completions followed by 10 seconds of inactivity. These results describe a small standalone
file. Performance on larger Gradle or Android projects may differ.

### Command-line checks

`kotlin-lsp check .` (warm cache, libraries already downloaded, 4 cores), wall-clock time:

| Project | Kotlin files | Time |
|---|---|---|
| Android app (`oxu`) | 23 | ~0.8 s |
| Now in Android | 310 | ~5.3-5.6 s |

These include reading the cached classpath and loading the library stubs, which dominates on small
projects. Syntax-only parsing of large code bases is much faster: kotlinx.coroutines +
kotlinx.serialization (1727 files) parse with zero false syntax errors in about 1.4 seconds.

## Architecture

```
cmd/kotlin-lsp      entry point, CLI
server              public Go package: the command line, formatting and checking for other programs
internal/jsonrpc    Content-Length framing, JSON-RPC 2.0
internal/text       documents, UTF-16 <-> byte offsets, incremental changes
internal/kotlin     lexer (string template modes), error-tolerant recursive-descent parser, AST
internal/analysis   workspace index, scope-based name resolution, type inference, stdlib stubs (builtins.kt),
                    unresolved/call/null-safety checks
internal/deps       Gradle build reading, Maven/Google repository fetching, dependency resolution, cache
internal/classfile  class file reader
internal/library    Kotlin stub generation for library jars
internal/kdoc       KDoc/Javadoc extraction from sources jars
internal/lsp        server, diagnostics, completion, semantic tokens, formatter, code actions
```

The parser is error-tolerant: half-typed code always parses while editing. The test suite parses
**every prefix** of real files (no panics, no infinite loops).

### Embedding in another Go program

The packages under `internal/` cannot be imported from other modules; `server` can:

```go
import "github.com/Azedevco/kun/lsp/server"

// everything the kotlin-lsp binary does: LSP over stdio, check, fmt, deps, --version ...
os.Exit(server.Main("kotlin-lsp", os.Args[1:], os.Stdin, os.Stdout, os.Stderr))

formatted := server.Format(path, src)               // honours .editorconfig
diagnostics, err := server.Check([]string{dir}, nil) // same result as `kotlin-lsp check dir`
```

## Limitations (summary)

This is not a full type checker (kotlinc/K2). Type inference is heuristic and diagnostics are
conservative on purpose (see above).

## Tests

```sh
go test ./...
```
