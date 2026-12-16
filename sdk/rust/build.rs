//! Writes serde impls for the generated types in the canonical proto JSON mapping (pbjson), from
//! `descriptor.binpb` (made by `mise run proto:sdk` with `buf build`). Only the descriptor is
//! checked in. The impls land in OUT_DIR; `serde_impls.rs` there puts each package's file in a
//! module that sees that package's types, and `src/lib.rs` includes it.
use std::{env, fmt::Write, fs, path::PathBuf};

fn main() {
    let descriptor_path = "descriptor.binpb";
    println!("cargo:rerun-if-changed={descriptor_path}");
    let out = PathBuf::from(env::var("OUT_DIR").unwrap());
    let descriptors = fs::read(descriptor_path).unwrap();
    pbjson_build::Builder::new()
        .out_dir(&out)
        .extern_path(".google.protobuf", "::pbjson_types")
        .register_descriptors(&descriptors)
        .unwrap()
        .build(&[".ahto"])
        .unwrap();

    // One module per package (ahto.base.v1.serde.rs -> mod ahto { mod base { mod v1 { .. } } }).
    let mut files: Vec<String> = fs::read_dir(&out)
        .unwrap()
        .map(|e| e.unwrap().file_name().into_string().unwrap())
        .filter(|n| n.ends_with(".serde.rs"))
        .collect();
    files.sort();
    let mut wrapper = String::new();
    for f in files {
        let pkg: Vec<&str> = f.trim_end_matches(".serde.rs").split('.').collect();
        let path = pkg.join("::");
        writeln!(
            wrapper,
            "#[allow(unused_imports)] mod {} {{ use crate::{path}::*; include!(concat!(env!(\"OUT_DIR\"), \"/{f}\")); }}",
            pkg.join("_")
        )
        .unwrap();
    }
    fs::write(out.join("serde_impls.rs"), wrapper).unwrap();
}
