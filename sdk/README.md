# ahto SDKs

Generated from the API definitions in [`proto/`](../proto), one folder per language. Do not edit
the generated files: change the `.proto` file and regenerate.

| Folder | Language | Runtime | Regenerate |
|---|---|---|---|
| [`go`](go) | Go | `google.golang.org/protobuf`, `google.golang.org/grpc` | `mise run proto` |
| [`python`](python) | Python 3.10+ | `protobuf`, `grpcio`, `googleapis-common-protos` | `mise run proto:sdk` |
| [`rust`](rust) | Rust 2024 | `prost`, `tonic` | `mise run proto:sdk` |
| [`ts`](ts) | TypeScript | `@bufbuild/protobuf` | `mise run proto:sdk` |

Every folder has the same packages: `ahto.<area>.v1` for agent, base, debug, function, identity,
security, settings, source and task.

- Go: `import sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"`. It is part of the main
  Go module, and the server is built from it.
- Python: `from ahto.source.v1 import source_pb2, source_pb2_grpc`.
- Rust: `ahto_sdk::ahto::source::v1::source_service_client::SourceServiceClient`.
- TypeScript: `import { ... } from "@ahto/sdk/ahto/source/v1/source_pb.ts"`.

The server speaks gRPC (HTTP/2, plaintext on loopback) and HTTP/JSON on the same port. See
[`docs/gateway.md`](../docs/gateway.md).

## Go client with idempotency keys (hand-written)

[`go/client`](go/client) is written by hand, not generated. `client.Dial` is a gRPC
connection to a gateway that sends an `Idempotency-Key` on every keyed write, the calls
`protocol.KeyedMethod` names (a unary write: not a read, a stream, a sign-in, or a call that
carries a secret), and none on a read. The key is 128 random bits made once per call and sent
unchanged on each retry. A keyed write is tried up to three times in all, about 250 ms then
500 ms apart with a random cut of up to half of each pause. The gateway's own "ask again" is
always tried again. Any other `Unavailable` (a connection reset, a proxy's 502, 503 or 504) is
tried again only when the gateway says it keeps its request record on disk
(`GetInfo.keeps_request_record`, true for `ahto serve`; the client asks once, at the first
keyed write): an older gateway, or one that keeps the record in memory, may apply the write
twice if it restarts between the tries, so the call ends at once. It ends `Unavailable` with
"the gateway did not answer; the change may or may not have been applied", and
`clientidem.OutcomeKey(err)` gives the key.
The `keeps_request_record` answer is cached per connection, so a gateway rolled back to an older
build, or whose data folder is replaced, behind a live client keeps the wider retry until the client
redials. A refusal, a read and a stream are never tried
again. Run a write again with the same key and the gateway gives the first answer, marked
replayed, for 24 hours (`ttl`); it remembers the key for 7 days (`key_ttl`); both are settable
in the gateway's `protocol.limits.idempotency`, and after `ttl` a repeat is refused with
`answer_expired` rather than run again. It is the code the `ahto` CLI uses on its
one dial (`src/protocol/clientidem`), so the two never differ, and it does not link the gateway.

```go
conn, err := client.Dial("127.0.0.1:8080", client.WithWriteToken(token))
tasks := taskv1.NewTaskServiceClient(conn)

call, err := client.NewCall("order-4711") // your own key; checked before any call
_, err = tasks.AddTask(call.Context(ctx), &taskv1.AddTaskRequest{Title: "Ship it"})
fmt.Println(call.Replayed()) // true when the gateway answered again
```

Without `NewCall` each write makes its own key. With a key, a second write in the same call
sends a key derived from it, so no write is refused as a reused key. `client.Replayed(md)`
reads the mark from the headers of a call made with `grpc.Header(&md)`. Python and Rust follow,
one hand-written file each (RFC 0049, step 6).

## TypeScript client with idempotency keys (hand-written)

[`ts/client`](ts/client) is written by hand, not generated (`@ahto/sdk/client`). `idempotent(transport)`
wraps any [Connect](https://connectrpc.com) transport (gRPC, gRPC-web or Connect) with the same rules as
the Go client: one random `Idempotency-Key` per keyed write, sent again unchanged on each retry; up to 3
tries, about 250 ms then 500 ms apart, each pause cut by a random share of up to half; the gateway's own
"ask again" (`Unavailable` with a `RetryInfo` detail) always tried again; any other `Unavailable` (a reset,
a proxy's 502, 503 or 504) only when `GetInfo.keeps_request_record` is true, asked once at the first
keyed write and kept for the transport. Against an older gateway, or one that keeps the record in memory,
the write is not sent again: it ends `Unavailable` with "the gateway did not answer; the change may or may
not have been applied (Idempotency-Key ...)", and `outcomeKey(err)` gives the key. Reads and streams carry no
key and are never tried again. Which calls are keyed is `ts/client/keyed.gen.ts`, written by `mise run proto`
from the gateway's own rule (`src/protocol/keyrule`), so there is no list to keep.

```ts
import { createClient } from "@connectrpc/connect";
import { createGrpcTransport } from "@connectrpc/connect-node";
import { idempotent, newCall } from "@ahto/sdk/client";
import { TaskService } from "@ahto/sdk/ahto/task/v1/task_pb.ts";

const tasks = createClient(TaskService, idempotent(createGrpcTransport({ baseUrl, httpVersion: "2" }),
  { writeToken: token }));
const call = newCall("order-4711"); // your own key, checked before any call; newCall() uses random keys
await tasks.addTask({ title: "Ship it" }, { contextValues: call.values });
console.log(call.replayed()); // true when the gateway answered again
```

Unlike Go, the "may or may not have been applied" error carries its key in the error metadata
(`ahto-error-reason`, `idempotency-key`), not in an `ErrorInfo` detail. `mise run sdk:ts:test` runs the tests.

## Probes for Go services (hand-written)

[`go/probe`](go/probe) is written by hand, not generated. A Go service links it to take the
debugger's probes: it polls the gateway for the probes a person approved for its build, and
a site fires only while one is live, up to the probe's hit limit. A site with no probe costs
one atomic load and no allocation.

```go
agent, err := probe.Start(ctx, probe.Config{Service: "shop", Version: version})
// ...
var totalSite = agent.Site("/build/shop/internal/cart/total.go", 17)

if totalSite.On() {
	totalSite.Hit(ctx, probe.Int("total", total), probe.Any("cart", cart))
}
```

What a hit sends is redacted and cut before it leaves the process: values named like a
secret (password, token, cookie and more) are sent as `[redacted]`; strings stop at 256
bytes, nesting at three levels, and a hit at 16 KiB. Hits go to the gateway's OTLP
receiver (`/v1/logs`) on loopback only.
