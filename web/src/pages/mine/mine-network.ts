import {
  filterRoleMiningWallets,
  type ManifestStatus,
  type MiningStatus,
} from "../../wen-mining";
import type { SolanaWallet } from "../../wallets";

export type ClusterChoice = "devnet" | "mainnet-beta";
export function networkWallets(
  wallets: SolanaWallet[],
  cluster: ClusterChoice,
) {
  return filterRoleMiningWallets(wallets, cluster).filter(
    (w) =>
      cluster === "devnet" ||
      ["mainnet", "mainnet-beta"].includes(w.rpc?.cluster ?? "") ||
      w.policy.mining?.cluster === "mainnet-beta",
  );
}
export function mainnetPins(m: ManifestStatus | null, now = Date.now() / 1000) {
  if (
    !m?.pinned ||
    !m.compatible ||
    m.mainnetStatus !== "active" ||
    !(m.sequence > 0) ||
    !m.expiresAt ||
    !(m.expiresAt > now) ||
    !m.mainnetProgramId ||
    !m.mainnetLedgerId ||
    !m.mainnetElfSha256 ||
    !/^[a-f0-9]{64}$/i.test(m.mainnetElfSha256)
  )
    return null;
  return {
    programId: m.mainnetProgramId,
    ledgerId: m.mainnetLedgerId,
    expectedElfSha256: m.mainnetElfSha256.toLowerCase(),
  };
}
export function verifiedMainnetSelection(
  st: MiningStatus | null,
  m: ManifestStatus | null,
  w: SolanaWallet | null,
  now = Date.now() / 1000,
) {
  const pins = mainnetPins(m, now);
  return Boolean(
    pins &&
    w &&
    w.role === "mining" &&
    w.custody === "native_signer" &&
    !w.policy.frozen &&
    !w.policy.archived &&
    !w.policy.draining &&
    w.policy.mining?.allowMainnet &&
    w.policy.mining.programId === pins.programId &&
    w.policy.mining.ledgerId === pins.ledgerId &&
    w.policy.mining.expectedElfSha256?.toLowerCase() ===
      pins.expectedElfSha256 &&
    w.policy.mining.cluster === "mainnet-beta" &&
    st?.cluster === "mainnet-beta" &&
    st.mainnetEnabled &&
    st.verifiedWalletId === w.id &&
    st.round?.cluster === st.cluster &&
    st.round.bpfVerified &&
    st.round.programId === pins.programId &&
    st.round.ledgerId === pins.ledgerId &&
    st.round.deployedSha256?.toLowerCase() === pins.expectedElfSha256,
  );
}
