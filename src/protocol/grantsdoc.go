package protocol

import (
	"fmt"
	"strings"
)

// GrantsDoc is docs/grants.md: one row per rpc of ahto's own protos with the need it
// declares (atlas/rfc/0047, P3), generated so the table cannot go stale. It is part of the
// security review of every change that touches an rpc's (ahto.options.v1.needs).
func GrantsDoc() []byte {
	var b strings.Builder
	b.WriteString("# Grants per rpc\n\n")
	b.WriteString("Generated from the `(ahto.options.v1.needs)` option of every rpc by `mise run proto`; do not edit.\n")
	b.WriteString("Design: [RFC 0047](../atlas/rfc/0047-grants-between-member-and-admin.md). With identity on, a call\n")
	b.WriteString("passes when the caller holds the grant the rpc needs, or `network.admin`, which holds every grant.\n")
	b.WriteString("`public` needs no session, `session` any signed-in person (the rpc checks it is their own), and `read`\n")
	b.WriteString("is the `read` grant. An rpc whose grant is not served yet is open to `network.admin` only.\n\n")
	b.WriteString("| Rpc | Needs | Kind |\n|---|---|---|\n")
	for _, rpc := range CatalogRpcs() {
		kind := "write"
		if ReadOnly(rpc) {
			kind = "read"
		}
		if rpc.Streaming() {
			kind += ", stream"
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", rpc.Method.FullName(), NeedName(Needs(rpc)), kind)
	}
	return []byte(b.String())
}
