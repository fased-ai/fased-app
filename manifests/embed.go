package manifests

import _ "embed"

// WENLeanV1JSON holds the compiled-in, offline-signed WEN Lean V1 deployment
// manifest bootstrap copy. Callers still pass it through full Ed25519 +
// anti-rollback verification, so it can only seed an unpinned install and
// can never downgrade a newer pinned sequence.
//
//go:embed wen-lean-v1.json
var WENLeanV1JSON []byte
