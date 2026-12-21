import type { WalletData } from "./useWalletData";
import type { WalletSession } from "./useWalletSession";
import { lockSignerVault } from "../../wallets";
import { useWalletActions } from "../../components/wallets/useWalletActions";
import { useWalletStepUp } from "../../components/wallets/useWalletStepUp";
import {
  isPublicSolanaRpc,
  rpcProviderLabel,
} from "../../components/wallets/wallet-helpers";
export function useWalletControls(
  walletData: WalletData,
  session: WalletSession,
) {
  const stepUp = useWalletStepUp({
    core: session.core,
    ownerPasswordSet: session.ownerPasswordSet,
    setOwnerPasswordSet: session.setOwnerPasswordSet,
    setBusy: session.setBusy,
    setError: session.setError,
    setNotice: session.setNotice,
    loadWallets: walletData.loadWallets,
    onVaultLocked: (retry) =>
      session.setVaultUnlockModal({ open: true, retry }),
    t: session.t,
  });

  async function handleLockVault() {
    session.setBusy(true);
    session.setError("");
    try {
      const st = await lockSignerVault(session.core, "manual");
      session.setVaultLockStatus(st);
      session.setNotice(session.t("Signer vault locked."));
      session.pushNotification({
        source: "wallets",
        eventKey: "signer",
        tone: "warn",
        title: session.t("Signer vault locked."),
        actionRoute: "wallets/security",
        dedupeKey: "wallets:signer:locked",
      });
    } catch (err) {
      const msg =
        err instanceof Error ? err.message : session.t("Failed to lock vault");
      session.setError(msg);
      session.pushNotification({
        source: "wallets",
        eventKey: "signer",
        severity: "critical",
        tone: "error",
        sound: "error",
        title: session.t("Failed to lock vault"),
        detail: msg,
        actionRoute: "wallets/security",
      });
    } finally {
      session.setBusy(false);
    }
  }

  const actions = useWalletActions({
    core: session.core,
    wallets: session.wallets,
    selected: session.selected,
    setBusy: session.setBusy,
    setError: session.setError,
    setNotice: session.setNotice,
    setSelectedId: session.setSelectedId,
    setActiveTab: session.setActiveTab,
    setCreateModal: session.setCreateModal,
    setDefaultRpc: session.setDefaultRpc,
    setGlobalRpcOpen: session.setGlobalRpcOpen,
    setBackupResult: session.setBackupResult,
    setClusters: session.setClusters,
    setCreateClusterOpen: session.setCreateClusterOpen,
    setClusterRecoveryModal: session.setClusterRecoveryModal,
    loadWallets: walletData.loadWallets,
    loadActivity: walletData.loadActivity,
    refreshWalletBalance: walletData.refreshWalletBalance,
    refreshAllBalances: walletData.refreshAllBalances,
    runWithStepUp: stepUp.runWithStepUp,
    t: session.t,
  });

  const selBalance = session.selected
    ? session.balances[session.selected.id]
    : undefined;
  const activeWallets = session.wallets.filter((w) => !w.policy.archived);
  const totalSol = activeWallets.reduce((sum, w) => {
    const val = Number(session.balances[w.id]?.sol || "0");
    return Number.isFinite(val) ? sum + val : sum;
  }, 0);
  const totalUsd =
    activeWallets.reduce((sum, w) => {
      const val = session.balances[w.id]?.totalUsd ?? 0;
      return Number.isFinite(val) ? sum + val : sum;
    }, 0) + (session.polymarketUsd > 0 ? session.polymarketUsd : 0);
  const hasThreeCols = Boolean(
    session.walletSection === "solana" &&
    session.selected &&
    !session.viewingAll &&
    !session.selectedCluster,
  );
  const hlAccounts = session.venueAccounts.filter(
    (a) => a.venue === "hyperliquid" || a.venue === "lighter",
  );
  const vaultLocked = Boolean(session.vaultLockStatus?.locked);

  const activeRpcConfigured =
    session.walletSection === "evm"
      ? Boolean(session.evmDefaultRpc?.configured)
      : Boolean(session.defaultRpc?.configured);
  const activeRpcHostLabel =
    session.walletSection === "evm"
      ? session.evmDefaultRpc?.configured
        ? rpcProviderLabel(session.evmDefaultRpc.host)
        : ""
      : session.defaultRpc?.configured
        ? rpcProviderLabel(session.defaultRpc.host)
        : "";
  const activeRpcPublic =
    session.walletSection === "solana" &&
    Boolean(session.defaultRpc?.configured) &&
    isPublicSolanaRpc(session.defaultRpc?.host);
  const shortRpcChipText = activeRpcConfigured
    ? activeRpcHostLabel.includes("helius")
      ? "Helius"
      : activeRpcPublic
        ? session.t("Public RPC")
        : activeRpcHostLabel.length > 18
          ? `${activeRpcHostLabel.slice(0, 16)}…`
          : activeRpcHostLabel
    : session.t("Set RPC");

  return {
    handleLockVault,
    stepUp,
    actions,
    selBalance,
    totalSol,
    totalUsd,
    hasThreeCols,
    hlAccounts,
    vaultLocked,
    activeRpcConfigured,
    activeRpcHostLabel,
    activeRpcPublic,
    shortRpcChipText,
  };
}
export type WalletControls = ReturnType<typeof useWalletControls>;
