# Fased QA8

For isolated Linux x86-64 rehearsals with synthetic keys only. Never enter a real seed, connect a real wallet, import an owner data directory or enable access from another user. The UI uses its Devnet label for the private cluster. Neither public Devnet nor Mainnet is accepted.

Install as an unprivileged user on a disposable Linux host with Python 3.10+, Bubblewrap, socat, unprivileged user namespaces and a merged /usr. Obtain the expected genesis from the private validator operator over a trusted channel. Forward only that validator to 127.0.0.1:27891. Use a new private directory.

```sh
sha256sum -c SHA256SUMS
./qa8.py install "$HOME/qa8-private" --genesis "$PRIVATE_GENESIS"
"$HOME/qa8-private/qa8.py" check --round 2
"$HOME/qa8-private/qa8.py" serve --round 2
```

Replace 2 with a pre-opened eight-shard round number. Visit http://127.0.0.1:17338/#mine. Use a clean browser profile. Configure only http://127.0.0.1:27891 in the private client and leave the backup empty. Create only a disposable Mining wallet. Stop both processes with Ctrl+C. The isolated dev signer can use a file-backed development key in its private store. Protect the entire directory. A different genesis requires a fresh installation.

The package uses one read-only binary for both processes. Separate mount, PID and network namespaces isolate the signer and client. Their only upstream RPC route goes to the same private validator. The app cannot see the signer store. Neither process can use the host network. Automatic updates and normal host install commands are unavailable. Always verify the external archive checksum before executing.

This package expects the private v3 program from the December 17 mixed-miner replay. Its program is `1111111QLbz7JHiBTspS962RLKV8GndWFwiEaqKM`, ledger `7VbniLquoBYFS6dqNP2UhjBrnzSjMrdaVW8oQuwsF3dp`, ELF length 633776 and SHA-256 `243b216063e41cfc4cd6313bba0731e204c84a94a83a8c0caae38a7138e41281`. The operator must provide the validator, funded synthetic wallets, existing rounds, recorders and settlement keepers. Fased uses shard zero and five legs. Shared protocol operations stay with the lab keepers. A failed RPC or binding check stops new signing. Restart against the same restored validator. Reconcile any pending signatures before entering again.

The check command validates startup and the signer handshake. It submits no test transaction. It does not demonstrate a whole mining lifecycle, physical host recovery or provider charges.

The private runtime must also match the synthetic WENSAT mint `3mgdmZJd6Fp4AiNgZn7NPS98QV54GjwfP95RPyoHcK73` and BTC mint `AbfBsWCLd9tRwzuJPnmy5o2UDYRBLwbSKygAjpM2JMpJ`. The signer checks the pinned runtime and eight-shard round before a mining commit, reveal, reward claim or nonce close. Wallet policy and normal transaction simulation still apply. The minimal validator fixture supports a commit check only. A complete rehearsal requires initialized vaults, the recorder quorum and settlement transactions.
