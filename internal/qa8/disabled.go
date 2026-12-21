//go:build !fasedqa8

// Package qa8 identifies a separate, isolated benchmark build.
package qa8

const Enabled = false

// Keep the guarded benchmark references type-safe without embedding a private profile.
const (
	Program, Ledger, Mint, BTCMint, Digest, RPC = "", "", "", "", "", ""
	Size                                        = 0
)
