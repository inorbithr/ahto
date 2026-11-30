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
