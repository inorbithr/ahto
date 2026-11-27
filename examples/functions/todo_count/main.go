// Command todo_count is the example of a WebAssembly function over the lake: for each blob
// of a batch it reads the bytes and counts TODO and FIXME. It shows how a module is built,
// granted read_blob and run; for the answer itself use the built-in todo_comments, which
// does the same job from the parsed source. Build it with
//
//	GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o todo_count.wasm .
//
// Built for the host it does nothing, so the package still vets and lints with the rest.
package main

import (
	"bytes"
	"errors"

	"github.com/inorbithr/ahto/src/function/guest"
)

func init() { guest.Handle(run) }

func run(req *guest.Request, host guest.Host) (*guest.Batch, error) {
	oids := req.Rows.Strings("blob_oid")
	out := struct {
		oids          []string
		todos, fixmes []int64
	}{}
	for _, oid := range oids {
		data, err := host.ReadBlob(oid)
		var e *guest.Error
		if errors.As(err, &e) && (e.Code == "too_large" || e.Code == "not_found") {
			// No row. A too_large blob is cached as done; a not_found one is not, so the
			// next call reads it again.
			host.Log("skip %s: %s", oid, e.Message)
			continue
		}
		if err != nil {
			return nil, err
		}
		out.oids = append(out.oids, oid)
		out.todos = append(out.todos, int64(bytes.Count(data, []byte("TODO"))))
		out.fixmes = append(out.fixmes, int64(bytes.Count(data, []byte("FIXME"))))
	}
	return new(guest.Batch).
		AddStrings("blob_oid", out.oids).
		AddInt32("todos", out.todos).
		AddInt32("fixmes", out.fixmes), nil
}

func main() {}
