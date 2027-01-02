# Editor Support

Run `trbg lsp` to use the Go implementation's language server. The official
editor integrations default to `trb`. In VS Code, select the Go implementation
with `"typerb.server.path": "trbg"` in workspace settings, or use the absolute
path printed by `command -v trbg`. The extension also uses that executable for
project commands. Use **TypeRB: Start REPL** in the extension built from
this checkout. In Neovim, set `vim.g.typerb_server_path = "trbg"` before
loading the plugin. Use `./trb lsp` for a local build of this repository.

| Editor | Integration | Setup and scope |
| --- | --- | --- |
| Visual Studio Code | Official extension with language services, run and debug support, and test integration | [Visual Studio Code guide](../editors/vscode/README.md) |
| Neovim | Official plugin using Neovim's native LSP client, with format on save by default | [Neovim guide](../editors/neovim/README.md) |
| JetBrains IDEs | Canonical TextMate grammar combined with LSP4IJ | [JetBrains guide](../editors/jetbrains/README.md) |
| GitHub | Chrome extension for files, pull request diffs, and Markdown code blocks | [Install from the Chrome Web Store](https://chromewebstore.google.com/detail/typerb-syntax-highlightin/icogpeecnhfgfdbdjihfhmngpengkcni) |

The editor-specific guides are the authoritative source for installation,
configuration, supported features, limitations, and updates.

For a new TypeRB buffer, VS Code and Neovim use tabs to match the file
formatter. In VS Code, set `"editor.formatOnType": true` inside `"[trb]"`
to request indentation from the language server. Try pressing Enter after
`def greet(`, then type a parameter on its own line. Enter and the leading
closing delimiters `)`, `]` and `}` adjust only the current line's leading
whitespace, using the document's active tab or space settings. Whole-file
formatting still uses tabs. Use **Snippets: Insert Snippet** for `case`,
`when`, `while`, `fn` and `interface` templates.

## Exploring collections

Editor completion and the interactive REPL use the same language service.
After entering `names := ["Ada", "Grace"]`, try typing
`names.map { |name| name.upc` and requesting completion. Choosing `upcase`
inserts `upcase()`. Finish with ` }` to evaluate the expression. The REPL
uses Tab, and the editor uses its normal completion command.
Press Tab immediately after `name.` to explore methods before typing a
prefix. For a single match, `true.` followed by Tab inserts `true.to_s()`.

Both brace and `do` blocks use the receiver's element type, including
`each_slice` groups, `with_index` positions, `reduce` accumulators and the
two bindings in `Hash#each`. An inner binding shadows the outer name until
its block closes. While a buffer is incomplete, the language service can
use nearby annotations and literals without executing the expression.

For example, start with `name := "Ada"` and type
`name: Array<Array<String>> := [[name.upc]]` inside an `if` block.
On `name.upc`, completion offers `upcase` and **Go to Definition** opens
the outer string declaration. On the next line inside the block, `name`
refers to the array. **Find All References** keeps the two groups separate.

In a `case` over `value: Integer | String`, type `when String(text)` and
then `text.upc` on the next line. You can complete `text.upcase()` before
writing the other branches. Each arm has its own bindings. For a generic
enum, the selector supplies the type arguments. For example,
`when Result::Ok(value)` binds `value` as `Integer` for a
`Result<Integer, String>`. With the same result, `catch |problem|` binds
`problem` as `String`. Hover over a binding or function parameter to see
its type. A discard (`_`) stays out of the list.

For a local such as `name := ready ? "Ada" : "Grace"`, the editor
uses the type of the entire expression. Hover over `name` to see
`String` or type `name.upc` on the next line to complete the call.

To see inferred types while reading, enable **Editor: Inlay Hints** in
VS Code. For example, `names := ["Ada", "Grace"]` shows `: Array<String>`
after `names`, and `names.map { |item| item.upcase() }` shows `: String`
after `item`. The hints also cover pattern bindings and `catch` parameters.
They leave the file unchanged and skip explicit annotations, discards and
unresolved types. An imported record's local name appears in the hint,
including inside a collection. If an edit to an imported file changes a
hint in an open caller, the server asks clients that support inlay hint
refresh to update it. If another edit interrupts a pending hint request,
the server requests a refresh once the new analysis is ready, as long as
the caller is still open and unchanged.

Completion also works inside a double-quoted string interpolation. For
example, request it after the `upc` in `"hello #{names[0].upc}"`.
Member edits preserve an existing argument list. When an unfinished file
opens before its first successful check, the editor can still use visible
type declarations in that file, including the type arguments in
`Box<String>.new(...)`. The next successful check supplies project-wide types.

A Symbol such as `:name` has type `String`. Try completing `puts(:name.upc`
even when a variable called `name` holds a number. A quoted Symbol such as
`:"#{name}"` stores the braces and their contents as text, so the language
server skips expression completions inside it.

With `name := "Ada"` in scope, type `tag := :` and press Tab. The REPL
leaves the Symbol name for you to type. Complete `tag := :name.upc` to
get `"NAME"`. In `{name: name}`, completion treats the key as literal text
and offers the variable in the value. In `{name => 1}` the key is an
expression, so the variable is available there too.

If an earlier call is missing `)`, you can still complete `tag := :name.upc`
on a new line. Tab offers `upcase()` for the Symbol and leaves the open
call for you to finish.

VS Code can suggest words from the document even inside literal text.
To turn those suggestions off for TypeRB in one workspace, add
`"editor.wordBasedSuggestions": "off"` to its `"[trb]"` settings.

Inside an instance method, type `@` to list the declared fields. For
example, if the class declares `@name: String`, Tab after `@na` completes
the field and `@name.upc` completes to `@name.upcase()`. This also works
while entering a class in the REPL. Private methods are available inside
their class, with or without `self.`. In a class method such as
`def self.example()`, `self.` lists class members and the constructor.

At the start of an argument, completion offers the remaining keyword
parameters and record fields. For example, with a `name: String` field,
`User.new(na` completes to `User.new(name: `. If the colon is already present,
the edit replaces just the name. In a declaration such as
`def greet(ok: Boolean = 1 < 2, *, name: String)`, the comparison in the
default leaves `name` available for completion and signature help.

Line comments can separate arguments. Try typing `User.new( # details`,
press Enter and complete `na` on the next line. Signature help stays
visible as you type the quoted value in `name: "Ada"`. It disappears
inside a comment or when you start a new assignment before closing the
call. A Symbol such as `:greet` never supplies argument labels.

When a parameter needs a qualified type such as `Process::Output`, request
completion after `Proc` or after `Process::`. The type list uses the local
name of an imported module and omits its methods. In an expression,
`Process.` still offers calls such as `argv()`.

After `import { Process as Runner } from trb/std/process`, try
`Runner::Output.new(stdo` to complete the `stdout: ` field. Signature help
tracks the remaining fields even when you pass them out of order. The
constructor also accepts `Runner.Output.new(...)` in expressions. Use
`Runner::Output` in a type annotation.

When you already have an import in progress, try `import trb/std/pa` or
`import { Da } from trb/std/time` with the cursor just after `Da`.
Completion replaces the path or declaration name without inserting a call
or a second import. In a named list the path narrows the suggestions.
When entering the path after `from`, the candidates must export every
declaration already in the braces. A name that comes from several modules
can be selected by writing its path. Aliases remain editable as ordinary
text. Clients that support automatic triggers can show paths after a slash
in an import. Division never triggers the path list.

For a class, enter `import { Date as Day } from trb/std/time` and try
`Day.new(2025, 1, 2).add_days(1).ye`. Completion inserts `year()` and
keeps the existing import. When an unambiguous declaration is still
missing, accepting a method or field completion can add its import.
For example, in `def display(day: Date)`, completing `day.ye` inserts
`year()` and imports `Date`. This also works inside a block such as
`days.map { |day| day.ye }` with a `days: Array<Date>` parameter.
Completing an unrelated `String` in the same scope leaves imports alone.

In a configured project, you can start editing the first file in an empty
source directory before saving it. Project imports include public declarations
in unsaved files, even if the project has errors when first opened.
When a name is already in the file, use **Quick Fix** on the missing name.
For example, either part of `Process::Output` in a parameter annotation can
offer **Add import for Process**. The edit changes only the import list.
The same action works for a missing `Date` in `Date.new(2025, 1, 2)` or
inside a string interpolation. A reference such as `f := now` can also
import the function. The server checks the edit on a temporary copy of
the open documents. An unknown nested type, an invalid call or an
ambiguous name has no automatic fix.

Use **Go to Definition** anywhere inside an import path to open the file.
Clients with definition link support can highlight the whole path. Other
clients receive the destination directly.

If an imported function has an error in its body, you can still use
**Go to Definition** on a direct call such as `greet()`. The server follows
the current declaration, including unsaved edits. If you remove the function
or add a second definition, the server leaves the cursor in place.

Try changing the return type of `greet` from `String` to `Integer` without
saving the file. Hover and signature help in the caller show the new
declaration. For `label := greet()`, completion on `label.` also uses the
new result type.

While you type `person.name.upc`, you can still go to the declaration
of `name` or the type of `person` if the checker resolved those parts
of the expression. A repeated field name has no unique destination.

You can navigate, rename a symbol or request a quick fix as soon as you
open a file. The server finishes checking the project before answering
those requests. You can continue typing and using completion while you
wait. If you edit the source during the check, repeat the command at the
new position.

## Finding the type of a value

Use **Go to Type Definition** on a variable, parameter, field or call
to open its type in the project. For example, in `entry := post(author)`
the command on `entry` or `post` opens the declared result type of `post`.
On `entry.author`, place the cursor on `author` to open the field's type.
**Go to Definition** on the same field still opens the field declaration.

You can also follow the checked parts of an unfinished call. For example,
while typing `puts(item.author.na`, go to the type of `item` or `author`.
The same navigation works when only the outer parenthesis is missing,
as in `puts((item.author.na)`, or while editing an interpolation such
as `puts("By #{item.author.}"`. The editor keeps the syntax error and
leaves the unknown member `na` unresolved. Finish the call before using
Rename Symbol.

While editing `writer := item.`, you can still follow `item` to its type.
The editor waits until it can resolve the member before inferring the type
of `writer`. Complete the expression as `writer := item.author` to go from
`writer` to the type of `author`. If you annotate `writer`, the editor can
use that type while the expression is incomplete.

The server follows checked identities across files and import aliases.
It returns no location for built-in types such as `String`, for a union
without a single declaration, or while project errors prevent a fresh
type check.

## Finding implementations

Use **Go to Implementation** on an interface to list the classes that
implement it. On an interface method or a call through an interface,
the same command opens the corresponding methods. For example, if
`Plain` implements `Labeler` imported as `Source`, the method in
`value.label()` on a `Source` parameter leads to `Plain.label`. An
unrelated interface named `Labeler` in a second module has its own results.
Implementation results and project-wide references resume after a successful
project check. You can still find references to local variables while editing.

Try this inside a method where `people` is an `Array<User>` and `User` has a
`name: String` field.

```trb
people.each do |person|
  puts("📚 #{person.name} / #{person.name}")
end
```

Delete the first `name`, leaving the dot. **Find All References** on either
`person` still finds both uses and the block parameter. **Go to Type Definition**
opens `User` when the editor can check the receiver. Complete the expression
before renaming the parameter.

## Finding references and renaming

Use **Find All References** or **Rename Symbol** on a declaration or a use.
For example, renaming the field in `entry.title` can also update
`Entry.new(title: "sample")`, `entries[0].title` and the expression in
`"title: #{entry.title}"`. The literal text before the interpolation remains
unchanged. Named arguments follow their parameter, and instance methods have
a separate identity from top-level functions. In a pattern such as
`when Entry::Named(id, text: label)`, rename `text` to update the enum
declaration, constructions and matching patterns. Rename `label` to update
only the binding in this branch and its uses. The two operations stay
separate even when the source reads `text: text`.

Renaming the variable `name` to `label` changes `{name: name}` to
`{name: label}` and `{name => name}` to `{label => label}`. The first Hash
uses a literal key. The second reads the variable twice. A Symbol such as
`:name` keeps its spelling.

Renaming an instance field keeps the `@` in its declaration and updates
checked reads such as `profile.name`. For an inherited member, navigation
follows the parent class in its declaring module, even through an import
alias.

The language server checks proposed edits against an isolated copy of the
current project, including unsaved documents. It withholds edits when the
current analysis is incomplete, the edited project fails checking or the
new name would resolve to a different set of references. Resolve outstanding
diagnostics and choose an unambiguous name before retrying.

When a client supports versioned document edits, **Rename Symbol** and
**Quick Fix** include the version of each open buffer. If you type while
a change is being prepared, the editor can reject the outdated edit.
Run the command again on the updated text. Files that are only on disk
have no buffer version.

## Portable syntax highlighting

TypeRB also publishes a canonical TextMate grammar for compatible editors and
documentation tools. It provides immediate lexical highlighting while
compiler-backed integrations provide semantic behavior. See the
[TextMate grammar documentation](../syntaxes/README.md) for metadata,
accuracy, and maintenance details.
