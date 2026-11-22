# ahto

## What this is

(One or two sentences: what this project is for and who uses it.)

## Build and test

- Test: `go test ./...`

## Working with iohr

This project was made with `iohr-preview`. `iohr-preview memory recall "<topic>"` reads what the project remembers; `iohr-preview context` shows the IO.md files Io reads when you ask it a question with `?` or `??`.

Files named IO.md (or io.md) in a folder apply to that folder and below; the nearest one wins. Keep them short: each is cut at 4 KiB.
