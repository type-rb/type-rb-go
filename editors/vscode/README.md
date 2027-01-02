# TypeRB for Visual Studio Code

Language support for [TypeRB](https://github.com/type-rb/type-rb).

> TypeRB and this extension are in preview. Language and tooling behavior may
> change before the first stable release.

## Features

- Syntax highlighting, indentation, entry point and collection snippets
- A project or standalone REPL in an integrated terminal
- Project-wide diagnostics and quick fixes
- Checked completion for declarations, instantiated generic and transparent
  alias members, and call arguments
- Auto-imports for unambiguous declaration roots and exact named declarations
- Hover information and signature help
- Inlay hints for inferred types on variables, block parameters and pattern bindings
- Go to Definition from declarations, uses and complete project-import paths
- Go to Type Definition from checked variables, parameters, fields and call results
- Implementation navigation, references, symbol rename and project-wide symbol search
- Independent language servers for nested projects in monorepo workspaces
- Checked symbol occurrence highlighting within the current document
- Syntax-aware expanding and shrinking selections
- Document outline for types, fields, functions, and methods
- Structural code folding for declarations and expression blocks
- Compiler-aware semantic highlighting
- Deterministic, comment-preserving document formatting
- Run, stop, and restart a project or standalone file's top-level `main()`
  through Visual Studio Code's Run and Debug interface
- Source breakpoints, stepping, stack frames, and variable inspection for
  Go-mode projects and standalone file-root programs
- Test Explorer groups suites by `*_test.trb` file. Project and file runs also work with compilers that support only path selection.
- Test debugging with TypeRB breakpoints and variables for `mode: go`

The extension associates `trbconfig.jsonc` and `trbpackage.jsonc` with JSON
with Comments and `trb.lock` with JSON. The compiler rejects trailing commas
in all three files.

The extension discovers every `trbconfig.jsonc` in the opened workspace and
keeps each project in an independent language-server session. A repository may
therefore contain Go, Ruby, and TypeScript applications with overlapping type
names. Project diagnostics and symbols update when TypeRB files are created,
changed, or deleted outside the active editor.

An open `.trb` file that is not owned by a discovered project receives its own
file-root language-server session. No `trbconfig.jsonc` is created. Explicitly
imported local files participate in diagnostics and editor overlays, unrelated
sibling files are not compiled, and Go is the default target mode.

## Requirements

Use Visual Studio Code 1.130 or newer.

The extension uses an installed compiler. To use the Go implementation,
install the companion executable and set `"typerb.server.path": "trbg"`
in VS Code settings. If VS Code cannot find the command, use the absolute
path printed by `command -v trbg`.

```sh
brew install type-rb/tap/trbg
trbg --version
```

## Getting started

Use **Snippets: Insert Snippet** to try `case`, `when`, `while`, `fn` and
`interface`. For example, inside `main`, enter `status := "ok"`, then insert
**Case with fallback**. The selector is linked to its use in the fallback.
After `transform := `, insert **Function literal**. Tab moves through the
parameter and types before selecting the returned expression.

New TypeRB buffers default to tabs, matching the file formatter. VS Code
can still detect indentation in an existing file. To align the current line
as you type, use a compiler with on-type formatting and enable this setting
for TypeRB in your VS Code settings.

```json
{
  "[trb]": {
    "editor.formatOnType": true
  }
}
```

Press Enter after `def greet(` or type a closing `)`, `]` or `}` at the
start of a line. Only leading whitespace on that line changes. The edit
uses the active document’s tab or space settings. **Format Document**
applies the canonical whole-file format.

Open or create a `.trb` file. The extension starts a standalone TypeRB language
server automatically. Opening a folder containing `trbconfig.jsonc` enables
project-wide analysis instead.

Select **▶ Run** above a top-level `main()` to run without debugging. Startup,
program output, and exit status appear in the Debug Console. Use Visual Studio
Code's standard Restart and Stop controls, or press `Shift+F5` to stop the
process. **TypeRB: Stop Project** remains available from the Command Palette.

For a Go-mode project or standalone file, install
[Delve](https://github.com/go-delve/delve) and set breakpoints in `.trb` files.
Configured projects start source debugging with `F5` or **Debug TypeRB** in Run
and Debug. A standalone entry additionally provides **Debug** above its
`main()` and **TypeRB: Debug File** in the Command Palette. TypeRB emits Go
debug information that refers directly to the original TypeRB source, so
Visual Studio Code's standard stepping, call stack, variables, watches, and
debug console are available. Try adding a local such as `saved_title` to
**Watch**. Go debug builds keep source spellings for local names that can
be used safely in Go. For a reserved or conflicting name, use the name
shown in **Variables**.

Each application or test debug session gets its own temporary executable.
You can leave an application paused at a breakpoint while debugging a test.
**Restart** above `main()` targets the application and reuses its executable.
Stop a session to remove its executable. Ruby and TypeScript programs support Run
Without Debugging while their source-debugger adapters are developed.

Use the Testing view to run a project or a file. In the Command Palette,
**TypeRB: Run Test File** runs the current file. Failures link to the
original assertion in the `.trb` source. Moving a test folder or a configured
project updates the Testing view, including when you move it outside the editor.

- With `trbg`, place the cursor inside a `test` block and choose
  **TypeRB: Run Test**, or use **▶ Run Test** above the case. Select a
  nested `describe` suite in the Testing view to run its cases.
- Go projects also support **TypeRB: Debug Test** at the cursor, through
  CodeLens or in the Testing view. Inspect variables and stop at `.trb`
  breakpoints. With the Native compiler, a case or suite runs in a
  temporary Go test executable filtered by file and exact case names.
- The Native compiler offers **▶ Run Test File** in `trb`, Ruby and
  server-side TypeScript projects. Browser projects have no test host.

Create a small Go-targeted project from a terminal with:

```sh
trbg init --mode go --module example.com/hello hello
code hello
```

See [A Tour of TypeRB](https://type-rb.github.io/tour/) for an introduction to
the language.

## Interactive terminal

Run **TypeRB: Start REPL** from the Command Palette. An active project file
selects its project configuration. For a standalone file the command starts
in its directory. Without an active TypeRB editor, choose a context when
more than one is available. Each invocation creates a new session. The
command leaves unsaved edits alone and does not submit the file contents.

Enter `name := "Ada"` and press Enter, then type `name.upc` and press Tab.
Press Enter to evaluate `name.upcase()`. Use `:quit` to exit.

## Configuration

VS Code reads these settings for each workspace folder. In a multi-root
workspace, use the **Folder** tab in Settings or edit that folder’s
`.vscode/settings.json`. Folder values take precedence over workspace and
user settings.

VS Code reloads affected language servers when you change the compiler,
standalone mode or TypeScript runtime, add or remove a workspace folder,
or save, create or remove a project configuration. Your editor buffers
stay open, including unsaved edits. After updating a compiler at the same
path, run **TypeRB: Restart Language Servers** from the Command Palette
to reconnect all projects. Running terminals and debug sessions continue.

For example, to edit a Ruby project with `trb` and start a Ruby-mode REPL
with the Go companion, put the following in that folder’s settings file.
`typerb.standalone.mode` also applies to files outside the project.

```json
{
	"typerb.server.path": "trb",
	"typerb.repl.path": "trbg",
	"typerb.standalone.mode": "ruby"
}
```

- `typerb.server.path` selects the `trb` executable. The default is `trb` from
  `PATH`; relative paths are resolved from the workspace folder.
- `typerb.repl.path` optionally selects a separate executable for the REPL.
  The command uses this first, followed by an explicitly set `typerb.server.path`.
  With neither path set, install `trb` on `PATH` for native mode or `trbg` for
  Go, Ruby and TypeScript modes. A standalone REPL starts with `trb` unless
  you select a different mode in `typerb.standalone.mode` or set a path.
- `typerb.server.config` adds an explicit `trbconfig.jsonc` when automatic
  workspace discovery is not sufficient. Relative paths are resolved from the
  workspace folder.
- `typerb.standalone.mode` selects `go`, `ruby`, or `typescript` for files
  outside discovered projects. The default is `go`.
- `typerb.standalone.typescript.runtime` selects `node` or `bun` for a
  standalone TypeScript-mode file. The default is `node`.
- `typerb.debug.go.path` selects the Delve executable for Go source debugging.
  The default is `dlv` from `PATH`.

TypeRB enables quick suggestions while identifiers are typed. If an inline
completion provider is configured to hide the suggestion widget whenever
ghost text is available, keep that behavior for other languages while showing
TypeRB completion with a language-specific override:

```json
"[trb]": {
	"editor.inlineSuggest.suppressSuggestions": false
}
```

Run and Debug selects the active TypeRB project automatically. A `launch.json`
configuration may set `config`, `args`, and `env` when explicit control is
needed:

```json
{
	"type": "typerb",
	"request": "launch",
	"name": "Debug API",
	"config": "${workspaceFolder}/apps/api/trbconfig.jsonc",
	"args": ["serve"],
	"env": {
		"PORT": "4000"
	}
}
```

If Visual Studio Code cannot find a Homebrew installation, set
`typerb.server.path` to the result of `command -v trb`.

## Local development

The integration suite builds the extension and compiler from the current
checkout, then starts an isolated Extension Development Host. It does not
install or update the Marketplace extension.

For hands-on QA against an application workspace, use the managed local QA
launcher from the repository root:

```sh
./scripts/vscode-local-qa.sh open ~/dev/whc-core-demo
```

The launcher builds `trb` and the VSIX from the current checkout, installs the
VSIX into a dedicated extensions directory, writes an isolated VS Code profile
that points `typerb.server.path` at the local binary, and opens the requested
workspace. The window title starts with `[TypeRB Local QA]`. Format on save is
enabled for TypeRB in this profile.

The regular VS Code profile, Marketplace extension, and `trb` on `PATH` are
never modified. Close the local QA window and either start VS Code normally or
run the following command to return to the regular profile:

```sh
./scripts/vscode-local-qa.sh regular ~/dev/whc-core-demo
```

Use `reset` to remove only the managed isolated profile, its installed local
extension, and its local compiler. The script refuses to remove a directory
without its own marker file.

```sh
./scripts/vscode-local-qa.sh reset
```

Set `TYPERB_CODE=code-insiders` to use another VS Code CLI. The default QA
state lives under the ignored `editors/vscode/.vscode-test/local-qa` directory.
Run the same checks used for local extension QA with one command:

```sh
./scripts/vscode-local-qa.sh test
```

```sh
npm ci --prefix editors/vscode
npm test --prefix editors/vscode
npm run test:integration --prefix editors/vscode
npm run test:integration:insiders --prefix editors/vscode
# Requires dlv on PATH. CI uses Delve v1.27.1.
npm run test:integration:debug --prefix editors/vscode
npm run package --prefix editors/vscode
```

The Stable and Insiders suites cover standalone import graphs, unsaved-file
diagnostics, and execution through the real language-client and debug-adapter
lifecycle. The separate Stable debug suite exercises concurrent sessions,
restart, executable cleanup, watches, and selection of same-name tests in
different files with Delve. Pull requests run the Stable suites when the
extension or its compiler and language-service boundaries change.
Insiders remains a local forward-compatibility check.

## Documentation

Read the [TypeRB documentation](https://github.com/type-rb/type-rb/tree/main/docs)
for the language, CLI, packages, and target guides.
