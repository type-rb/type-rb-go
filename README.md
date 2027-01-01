# TypeRB Go

The Go implementation of [TypeRB](https://github.com/type-rb/type-rb) compiles
TypeRB projects to Go, Ruby, and TypeScript. Its command is `trbg`.

Install the companion with Homebrew on Apple Silicon or Linux (Arm64 or x86-64).
The [v0.5.0-alpha.7 archives](https://github.com/type-rb/type-rb-go/releases/tag/v0.5.0-alpha.7)
include the last Intel Mac build.

```sh
brew install type-rb/tap/trbg
trbg --version
```

Prebuilt binaries and checksums are also available from
[GitHub Releases](https://github.com/type-rb/type-rb-go/releases). To install
the exact v0.5.0-alpha.7 version from Go source:

```sh
git clone --branch v0.5.0-alpha.7 --single-branch https://github.com/type-rb/type-rb-go.git
cd type-rb-go
go install ./cmd/trbg
```

Building from the checkout applies the exact Readline dependency override in
`go.mod`.

See the [TypeRB documentation](https://type-rb.github.io/docs/) for the
language, configuration, official packages, and editor setup. Use `trbg` to
run examples that require the Go implementation.

For development, run `go test ./...` with the Go version in `go.mod`.
The [v0.5 transition contract](https://github.com/type-rb/type-rb/blob/main/docs/native-transition.md)
describes the shared feature and release requirements.
