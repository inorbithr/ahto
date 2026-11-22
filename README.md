# ahto

A new project, made with `iohr project init`.

It is written in Go 1.26 or newer (`--lang go`).

## What is here

- `main.go`: the code.
- `main_test.go`: one test.
- `inorbit.toml`: the project record InOrbit Desktop reads (name, template, kind, when).
- `.inorbit/space`: the link to an InOrbit space, so every session in this folder records to the
  same place. Committed. It is empty until you link it.

## Test

```sh
go test ./...
```
