# Satcoin Mining in Fased (Devnet Active; Mainnet Strictly Gated)

> **Mainnet Safety Gate:** WEN `WENSAT` mining is **active on Solana Devnet** through `internal/wenmining/` and isolated Go Custody V2 (`custody.RoleMining`). **Mainnet WEN mining remains strictly gated off** until official Mainnet program/mint addresses are published in a verified signed manifest, BPF Loader ELF SHA-256 hashes are verified live on-chain (`4 MiB` RPC cap), and the owner explicitly enables `AllowMainnet`.

**WEN** is an independent Bitcoin/Solana asset-mining protocol whose public specification lives at [WEN documentation](https://docs.wen.network). Legacy pre-Lean-V1 fixture packages were permanently removed in PR `#434` (`miningActivationEnabled: false` retained only for legacy compatibility checks).

## Round results and safety boundaries

1. Present real-time BTC context, published ranges, and commitment/reveal/settlement phases with clear units (SOL principal vs conditional BTC vs unlocked WENSAT).
2. Enforce explicit owner budgets, per-round limits, expiry, pause controls, and crash-safe uncertainty reconciliation without repeating unconfirmed transactions.
3. Require verified on-chain program bindings and BPF Loader ELF hashes inside the isolated Go signer before any Mainnet mining permission can be enabled.
4. Keep manual, CLI, and autonomous task triggers subject to separate per-action permissions — connecting a wallet or provider never grants mining authority.

Use [WEN documentation](https://docs.wen.network) and [Availability](https://docs.fased.ai/reference/status) for current boundaries.
