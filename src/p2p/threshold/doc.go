// Package threshold is the phase 1 spike of RFC 0050 (co-signed destructive actions): a
// Pedersen DKG with resharing and threshold BLS signing on BLS12-381, all in process, its
// ceremonies and partial signatures carried as records of the real membership log.
//
// It is behind the build tag threshold_spike and off by default. Nothing in this package is
// called by authorize, the log's apply rules, an rpc, the CLI or a gate, and it enables
// nothing; its output only decides whether phase 2 is built as the RFC designs it.
package threshold
