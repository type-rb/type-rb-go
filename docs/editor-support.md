# Editor Support

TypeRB keeps editor integrations thin by sharing the compiler's language
services through `trb lsp`. Install TypeRB and make `trb` available on `PATH`
before configuring an editor.

| Editor | Integration | Setup and scope |
| --- | --- | --- |
| Visual Studio Code | Official extension with language services, run and debug support, and test integration | [Visual Studio Code guide](../editors/vscode/README.md) |
| Neovim | Official plugin using Neovim's native LSP client, with format on save by default | [Neovim guide](../editors/neovim/README.md) |
| JetBrains IDEs | Canonical TextMate grammar combined with LSP4IJ | [JetBrains guide](../editors/jetbrains/README.md) |
| GitHub | Chrome extension for files, pull request diffs, and Markdown code blocks | [Install from the Chrome Web Store](https://chromewebstore.google.com/detail/typerb-syntax-highlightin/icogpeecnhfgfdbdjihfhmngpengkcni) |

The editor-specific guides are the authoritative source for installation,
configuration, supported features, limitations, and updates.

## Finding references and renaming

Use **Find All References** or **Rename Symbol** on a declaration or a use.
For example, renaming the field in `entry.title` can also update
`Entry.new(title: "sample")`, `entries[0].title` and the expression in
`"title: #{entry.title}"`. The literal text before the interpolation remains
unchanged. Named arguments follow their parameter, and instance methods have
a separate identity from top-level functions.

The language server checks proposed edits against an isolated copy of the
current project, including unsaved documents. It withholds edits when the
current analysis is incomplete, the edited project fails checking or the
new name would resolve to a different set of references. Resolve outstanding
diagnostics and choose an unambiguous name before retrying.

## Portable syntax highlighting

TypeRB also publishes a canonical TextMate grammar for compatible editors and
documentation tools. It provides immediate lexical highlighting while
compiler-backed integrations provide semantic behavior. See the
[TextMate grammar documentation](../syntaxes/README.md) for metadata,
accuracy, and maintenance details.
