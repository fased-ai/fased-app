import { useCallback, useEffect, useRef, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { useWorkspace } from "../../workspace";
import {
  fetchMainnetLiveStatus,
  type AddressBookEntry,
  type AuditEntry,
  type LedgerEntry,
  type MainnetLiveStatus,
  type OnchainTxRecord,
  type SolanaWallet,
  type VaultLockStatus,
  type VenueAccountPublic,
  type WalletBalanceResult,
  type WalletCluster,
  type WalletReview,
  type WalletRole,
  type WalletRPCStatus,
  type WalletSecurityPosture,
  type WatchedWallet,
} from "../../wallets";
import { type EVMRPCStatus, type EVMWallet } from "../../evm-wallets";
import { fetchPolymarketPositions } from "../../predictions";
import type { CreateModalTab } from "../../components/wallets/CreateWalletModal";
import type { SendSwapMode } from "../../components/wallets/SendSwapModal";
import { type WalletDetailTab } from "../../components/wallets/useWalletActions";
import { type BatchModalTab } from "../../components/wallets/WalletClusterDetailPanel";
import { ALL_WALLETS_ID } from "../../components/wallets/WalletSidebar";
import { type RpcClusterChoice } from "../../components/wallets/wallet-helpers";

type WalletSection = "solana" | "evm" | "api" | "watch" | "usage";

function sectionFromRoute(route: string): WalletSection {
  if (route === "wallets/evm") return "evm";
  if (route === "wallets/api") return "api";
  if (route === "wallets/watch") return "watch";
  if (route === "wallets/usage") return "usage";
  return "solana";
}

export function useWalletSession() {
  const { t } = useUI();
  const core = useCore();
  const { agents, navigate, openSettingsModal, pushNotification, route } =
    useWorkspace();
  const [walletSection, setWalletSection] = useState<WalletSection>(() =>
    sectionFromRoute(route),
  );
  const [toolsMenuOpen, setToolsMenuOpen] = useState(false);
  const toolsMenuRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (route.startsWith("wallets/")) {
      const next = sectionFromRoute(route);
      setWalletSection((prev) => (prev === next ? prev : next));
    }
  }, [route]);

  useEffect(() => {
    let cancelled = false;
    fetchPolymarketPositions(core)
      .then((res) => {
        if (!cancelled) setPolymarketUsd(res.summary?.totalValueUsd ?? 0);
      })
      .catch(() => {
        if (!cancelled) setPolymarketUsd(0);
      });
    return () => {
      cancelled = true;
    };
  }, [core]);

  useEffect(() => {
    if (!toolsMenuOpen) return;
    function onDocPointerDown(e: PointerEvent) {
      if (
        toolsMenuRef.current &&
        e.target instanceof Node &&
        !toolsMenuRef.current.contains(e.target)
      ) {
        setToolsMenuOpen(false);
      }
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") setToolsMenuOpen(false);
    }
    document.addEventListener("pointerdown", onDocPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onDocPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [toolsMenuOpen]);

  function selectWalletSection(next: WalletSection) {
    setWalletSection(next);
    setError("");
    setNotice("");
    navigate(`wallets/${next}`);
  }

  const [wallets, setWallets] = useState<SolanaWallet[]>([]);
  const [selectedId, setSelectedId] = useState("");
  const [activeTab, setActiveTab] = useState<WalletDetailTab>("tokens");
  const [balances, setBalances] = useState<Record<string, WalletBalanceResult>>(
    {},
  );
  const [reviews, setReviews] = useState<WalletReview[]>([]);
  const [ledger, setLedger] = useState<LedgerEntry[]>([]);
  const [audit, setAudit] = useState<AuditEntry[]>([]);
  const [history, setHistory] = useState<OnchainTxRecord[]>([]);

  const [securityPosture, setSecurityPosture] =
    useState<WalletSecurityPosture | null>(null);
  const [defaultRpc, setDefaultRpc] = useState<WalletRPCStatus | null>(null);
  const [globalRpcOpen, setGlobalRpcOpen] = useState(false);
  const [ownerPasswordSet, setOwnerPasswordSet] = useState(true);
  const [vaultLockStatus, setVaultLockStatus] =
    useState<VaultLockStatus | null>(null);
  const [vaultUnlockModal, setVaultUnlockModal] = useState<{
    open: boolean;
    retry: (() => Promise<void>) | null;
  }>({ open: false, retry: null });
  const [evmWallets, setEvmWallets] = useState<EVMWallet[]>([]);
  const [evmDefaultRpc, setEvmDefaultRpc] = useState<EVMRPCStatus | null>(null);
  const [evmDefaultRpcOpen, setEvmDefaultRpcOpen] = useState(false);
  const [mainnetLive, setMainnetLive] = useState<MainnetLiveStatus | null>(
    null,
  );

  useEffect(() => {
    if (core.mode !== "ready") return;
    let cancelled = false;
    const loadMainnet = () => {
      void fetchMainnetLiveStatus(core)
        .then((res) => {
          if (!cancelled) setMainnetLive(res);
        })
        .catch(() => {});
    };
    loadMainnet();
    window.addEventListener("fased:mainnet-live-changed", loadMainnet);
    return () => {
      cancelled = true;
      window.removeEventListener("fased:mainnet-live-changed", loadMainnet);
    };
  }, [core.mode, core.request]);

  const [busy, setBusy] = useState(false);

  const setError = useCallback(
    (msg: string) => {
      const clean = msg.trim();
      if (!clean) return;
      pushNotification({
        source: "wallets",
        tone: "error",
        styleOverride: "toast",
        sound: "error",
        title: clean,
        dedupeKey: `wallets-err:${clean}`,
        durationMs: 5500,
      });
    },
    [pushNotification],
  );

  const setNotice = useCallback(
    (msg: string) => {
      const clean = msg.trim();
      if (!clean) return;
      pushNotification({
        source: "wallets",
        tone: "success",
        styleOverride: "toast",
        sound: /sent|transfer|swapped|reclaimed|created|restored/i.test(clean)
          ? "fill"
          : undefined,
        title: clean,
        dedupeKey: `wallets-notice:${clean}`,
        durationMs: 3800,
      });
    },
    [pushNotification],
  );

  const [createModal, setCreateModal] = useState<{
    open: boolean;
    tab: CreateModalTab;
    role: WalletRole;
    cluster?: RpcClusterChoice;
    createdWallet: SolanaWallet | null;
  }>(() => {
    try {
      const preset = sessionStorage.getItem("fased:wallets:presetRole");
      const presetCluster = sessionStorage.getItem(
        "fased:wallets:presetCluster",
      );
      if (preset) sessionStorage.removeItem("fased:wallets:presetRole");
      if (presetCluster)
        sessionStorage.removeItem("fased:wallets:presetCluster");
      const parsedCluster: RpcClusterChoice | undefined =
        presetCluster === "devnet" || presetCluster === "mainnet-beta"
          ? presetCluster
          : undefined;
      if (
        preset === "mining" ||
        preset === "trading" ||
        preset === "vault" ||
        preset === "agent"
      ) {
        return {
          open: true,
          tab: "create",
          role: preset,
          cluster: parsedCluster,
          createdWallet: null,
        };
      }
    } catch {
      // ignore storage errors
    }
    return { open: false, tab: "create", role: "mining", createdWallet: null };
  });

  const [receiveOpen, setReceiveOpen] = useState(false);
  const [sendModal, setSendModal] = useState<{
    open: boolean;
    mode: SendSwapMode;
    mint: string;
    decimals: string;
  }>({ open: false, mode: "send", mint: "", decimals: "6" });
  const [polymarketUsd, setPolymarketUsd] = useState(0);

  const [backupOpen, setBackupOpen] = useState(false);
  const [backupResult, setBackupResult] = useState<{
    fingerprint: string;
    filename: string;
  } | null>(null);

  const [addressBook, setAddressBook] = useState<AddressBookEntry[]>([]);
  const [venueAccounts, setVenueAccounts] = useState<VenueAccountPublic[]>([]);
  const [addressBookOpen, setAddressBookOpen] = useState(false);
  const [bridgeModal, setBridgeModal] = useState<{
    open: boolean;
    account?: VenueAccountPublic | null;
  }>({ open: false, account: null });

  const [clusters, setClusters] = useState<WalletCluster[]>([]);
  const [watchedWallets, setWatchedWallets] = useState<WatchedWallet[]>([]);
  const [swapOutputMint, setSwapOutputMint] = useState("");
  const [createClusterOpen, setCreateClusterOpen] = useState(false);
  const [clusterRecoveryModal, setClusterRecoveryModal] = useState<{
    open: boolean;
    mode: "export" | "import";
    cluster: WalletCluster | null;
    result?: { archive: unknown; fingerprint: string } | null;
  }>({ open: false, mode: "export", cluster: null, result: null });
  const [batchOpsState, setBatchOpsState] = useState<{
    open: boolean;
    tab?: BatchModalTab;
    clusterId?: string;
  }>({ open: false });

  const viewingAll = selectedId === ALL_WALLETS_ID && wallets.length > 0;
  const selectedCluster = selectedId.startsWith("cluster:")
    ? (clusters.find((c) => `cluster:${c.id}` === selectedId) ?? null)
    : null;
  const selected =
    viewingAll || selectedCluster
      ? null
      : (wallets.find((w) => w.id === selectedId) ?? wallets[0] ?? null);

  return {
    selectWalletSection,
    t,
    core,
    agents,
    navigate,
    openSettingsModal,
    pushNotification,
    walletSection,
    toolsMenuOpen,
    setToolsMenuOpen,
    toolsMenuRef,
    wallets,
    setWallets,
    setSelectedId,
    activeTab,
    setActiveTab,
    balances,
    setBalances,
    reviews,
    setReviews,
    ledger,
    setLedger,
    audit,
    setAudit,
    history,
    setHistory,
    securityPosture,
    setSecurityPosture,
    defaultRpc,
    setDefaultRpc,
    globalRpcOpen,
    setGlobalRpcOpen,
    ownerPasswordSet,
    setOwnerPasswordSet,
    vaultLockStatus,
    setVaultLockStatus,
    vaultUnlockModal,
    setVaultUnlockModal,
    evmWallets,
    setEvmWallets,
    evmDefaultRpc,
    setEvmDefaultRpc,
    evmDefaultRpcOpen,
    setEvmDefaultRpcOpen,
    mainnetLive,
    busy,
    setBusy,
    setError,
    setNotice,
    createModal,
    setCreateModal,
    receiveOpen,
    setReceiveOpen,
    sendModal,
    setSendModal,
    polymarketUsd,
    backupOpen,
    setBackupOpen,
    backupResult,
    setBackupResult,
    addressBook,
    setAddressBook,
    venueAccounts,
    setVenueAccounts,
    addressBookOpen,
    setAddressBookOpen,
    bridgeModal,
    setBridgeModal,
    clusters,
    setClusters,
    watchedWallets,
    setWatchedWallets,
    swapOutputMint,
    setSwapOutputMint,
    createClusterOpen,
    setCreateClusterOpen,
    clusterRecoveryModal,
    setClusterRecoveryModal,
    batchOpsState,
    setBatchOpsState,
    viewingAll,
    selectedCluster,
    selected,
  };
}
export type WalletSession = ReturnType<typeof useWalletSession>;
