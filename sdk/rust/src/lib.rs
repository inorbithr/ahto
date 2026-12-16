//! Generated Rust types and gRPC clients and servers for the ahto API, from `proto/`.
//! Regenerate with `mise run proto:sdk`; do not edit the files in `gen/`.
#![allow(clippy::all, missing_docs)]

include!("gen/mod.rs");

// Serde impls in the canonical proto JSON mapping, written by build.rs from descriptor.binpb.
// Each module only holds impls on the types above, so none exports a name.
mod json {
    include!(concat!(env!("OUT_DIR"), "/serde_impls.rs"));
}
