import { useCallback, useEffect, useRef, useState } from "react";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { StatusDotRail } from "../components/StatusDotRail";
import {
  AlertTriangle,
  BookOpen,
  ChevronDown,
  Download,
  Globe2,
  Layers,
  LockKeyhole,
  Plus,
  Wallet,
  Zap,
} from "../icons";
import { setTradeSolanaHandoff } from "../trade-engine";
import {
  fetchMainnetLiveStatus,
  fetchVaultLockStatus,
  fetchWalletBalance,
  fetchWalletBalancesSummary,
  fetchWalletHistory,
  listAddressBook,
  listVenueAccounts,
  listWalletActivity,
  listWalletClusters,
  listWallets,
  listWatchedWallets,
  lockSignerVault,
  quoteWalletJupiterSwap,
  renameWallet,
  renameWalletCluster,
  scanReclaimRent,
  updateMainnetLiveStatus,
  type AddressBookEntry,
  type AuditEntry,
  type LedgerEntry,
  type MainnetLiveStatus,
  type OnchainTxRecord,
  type RawKeyExport,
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
} from "../wallets";
import {
  listEVMWallets,
  type EVMRPCStatus,
  type EVMWallet,
} from "../evm-wallets";
import { fetchPolymarketPositions } from "../predictions";
import type { SolanaBridgeChain } from "../wallets";
import { AllWalletsOverview } from "../components/wallets/AllWalletsOverview";
import { WalletUsageApisPanel } from "../components/wallets/WalletUsageApisPanel";
import type { CreateModalTab } from "../components/wallets/CreateWalletModal";
import {
  EvmDefaultRpcModal,
  EvmWalletsPanel,
} from "../components/wallets/EvmWalletsPanel";
import type { SendSwapMode } from "../components/wallets/SendSwapModal";
import { VaultUnlockModal } from "../components/wallets/VaultUnlockModal";
import {
  useWalletActions,
  type WalletDetailTab,
} from "../components/wallets/useWalletActions";
import { useWalletStepUp } from "../components/wallets/useWalletStepUp";
import { VenueAccountsPanel } from "../components/wallets/VenueAccountsPanel";
import {
  WalletClusterDetailPanel,
  type BatchModalTab,
} from "../components/wallets/WalletClusterDetailPanel";
import { WalletDetailPanel } from "../components/wallets/WalletDetailPanel";
import { WalletModals } from "../components/wallets/WalletModals";
import {
  ALL_WALLETS_ID,
  WalletSidebar,
} from "../components/wallets/WalletSidebar";
import type { OsintInspectSeed } from "../components/wallets/WalletOsintPanel";
import { WalletWatchPanel } from "../components/wallets/WalletWatchPanel";
import {
  formatUsdValue,
  isPublicSolanaRpc,
  rpcProviderLabel,
  type RpcClusterChoice,
} from "../components/wallets/wallet-helpers";
import "../wallets.css";

type WalletSection = "solana" | "evm" | "api" | "watch" | "usage";

function sectionFromRoute(route: string): WalletSection {
  if (route === "wallets/evm") return "evm";
  if (route === "wallets/api") return "api";
  if (route === "wallets/watch") return "watch";
  if (route === "wallets/usage") return "usage";
  return "solana";
}

export function WalletsWorkspace() {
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
  const [rawKeyExportAllowed, setRawKeyExportAllowed] = useState(false);
  const [exportKeyOpen, setExportKeyOpen] = useState(false);
  const [revealedKey, setRevealedKey] = useState<RawKeyExport | null>(null);
  const [evmWallets, setEvmWallets] = useState<EVMWallet[]>([]);
  const [evmDefaultRpc, setEvmDefaultRpc] = useState<EVMRPCStatus | null>(null);
  const [evmDefaultRpcOpen, setEvmDefaultRpcOpen] = useState(false);
  const [evmRawKeyExportAllowed, setEvmRawKeyExportAllowed] = useState(false);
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
        sound:
          /sent|transfer|swapped|evacuated|reclaimed|created|restored/i.test(
            clean,
          )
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
    bridgeChain?: SolanaBridgeChain;
    bridgeDest?: string;
  }>({ open: false, mode: "send", mint: "", decimals: "6" });
  const [polymarketUsd, setPolymarketUsd] = useState(0);

  useEffect(() => {
    const rawHash = window.location.hash || "";
    const qIdx = rawHash.indexOf("?");
    if (qIdx < 0) return;
    const params = new URLSearchParams(rawHash.slice(qIdx + 1));
    const bridge = params.get("bridge");
    if (!bridge) return;
    const dest = params.get("dest") || "";
    const validChains: SolanaBridgeChain[] = [
      "arbitrum",
      "base",
      "ethereum",
      "optimism",
      "polygon",
      "hypercore",
      "hyperevm",
    ];
    const chain = validChains.includes(bridge as SolanaBridgeChain)
      ? (bridge as SolanaBridgeChain)
      : "polygon";
    const firstSol = wallets.find((w) => !w.policy.archived);
    if (firstSol) {
      setWalletSection("solana");
      setSelectedId(firstSol.id);
      setSendModal({
        open: true,
        mode: "bridge",
        mint: "",
        decimals: "6",
        bridgeChain: chain,
        bridgeDest: dest,
      });
      window.history.replaceState(null, "", rawHash.slice(0, qIdx));
    } else if (evmWallets.length > 0) {
      setWalletSection("evm");
      window.history.replaceState(null, "", "#wallets/evm");
    }
  }, [route, wallets, evmWallets.length]);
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
  const [panicOpen, setPanicOpen] = useState(false);

  const [clusters, setClusters] = useState<WalletCluster[]>([]);
  const [watchedWallets, setWatchedWallets] = useState<WatchedWallet[]>([]);
  const [watchInspectSeed, setWatchInspectSeed] =
    useState<OsintInspectSeed | null>(null);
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

  const balanceFetchedRef = useRef<Set<string>>(new Set());
  const balanceInFlightRef = useRef<Set<string>>(new Set());
  const summaryFetchedKeyRef = useRef<string>("");
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);
  const detailEpochRef = useRef(0);
  const historyCacheRef = useRef<
    Map<string, { fetchedAt: number; txs: OnchainTxRecord[] }>
  >(new Map());

  const loadEvmWallets = useCallback(async () => {
    if (core.mode !== "ready") return;
    try {
      const res = await listEVMWallets(core);
      setEvmWallets(res.wallets ?? []);
      if (res.defaultRpc) setEvmDefaultRpc(res.defaultRpc);
      if (typeof res.rawKeyExportAllowed === "boolean") {
        setEvmRawKeyExportAllowed(res.rawKeyExportAllowed);
      }
    } catch {
      // Non-fatal while signer unlocks
    }
  }, [core.mode, core.request]);

  const loadWallets = useCallback(async () => {
    if (core.mode !== "ready") return [];
    try {
      const [res, lockRes] = await Promise.all([
        listWallets(core),
        fetchVaultLockStatus(core).catch(() => null),
      ]);
      const list = res.wallets ?? [];
      setWallets(list);
      if (lockRes) setVaultLockStatus(lockRes);
      if (res.security) setSecurityPosture(res.security);
      if (res.defaultRpc) setDefaultRpc(res.defaultRpc);
      if (typeof res.ownerPasswordSet === "boolean") {
        setOwnerPasswordSet(res.ownerPasswordSet);
      }
      if (typeof res.rawKeyExportAllowed === "boolean") {
        setRawKeyExportAllowed(res.rawKeyExportAllowed);
      }
      if (list.length > 0) {
        const firstActive = list.find((w) => !w.policy.archived) ?? list[0];
        setSelectedId((prev) =>
          prev === ALL_WALLETS_ID ||
          prev.startsWith("cluster:") ||
          list.some((w) => w.id === prev)
            ? prev
            : firstActive.id,
        );
      } else {
        setSelectedId("");
      }
      void Promise.allSettled([
        listAddressBook(core),
        listVenueAccounts(core),
        listWalletClusters(core),
        listEVMWallets(core),
        listWatchedWallets(core),
      ]).then(([abRes, venRes, cluRes, evmRes, watchRes]) => {
        if (abRes.status === "fulfilled") {
          setAddressBook(abRes.value.entries ?? []);
        }
        if (venRes.status === "fulfilled") {
          setVenueAccounts(venRes.value.accounts ?? []);
        }
        if (cluRes.status === "fulfilled") {
          setClusters(cluRes.value.clusters ?? []);
        }
        if (evmRes.status === "fulfilled") {
          setEvmWallets(evmRes.value.wallets ?? []);
          if (evmRes.value.defaultRpc) {
            setEvmDefaultRpc(evmRes.value.defaultRpc);
          }
          if (typeof evmRes.value.rawKeyExportAllowed === "boolean") {
            setEvmRawKeyExportAllowed(evmRes.value.rawKeyExportAllowed);
          }
        }
        if (watchRes.status === "fulfilled") {
          setWatchedWallets(watchRes.value.items ?? []);
        }
      });
      return list;
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load wallets");
      return [];
    }
  }, [core.mode, core.request]);

  const loadHistory = useCallback(
    async (walletId: string, force = false, epoch?: number) => {
      if (!walletId || core.mode !== "ready") return;
      const cached = historyCacheRef.current.get(walletId);
      if (!force && cached && Date.now() - cached.fetchedAt < 60_000) {
        if (epoch === undefined || epoch === detailEpochRef.current) {
          setHistory(cached.txs);
        }
        return;
      }
      try {
        const res = await fetchWalletHistory(core, walletId, 15);
        const txs = res.transactions ?? [];
        historyCacheRef.current.set(walletId, { fetchedAt: Date.now(), txs });
        if (epoch === undefined || epoch === detailEpochRef.current) {
          setHistory(txs);
        }
      } catch {
        if (epoch === undefined || epoch === detailEpochRef.current) {
          setHistory(cached?.txs ?? []);
        }
      }
    },
    [core.mode, core.request],
  );

  const loadActivity = useCallback(
    async (walletId: string, epoch?: number) => {
      if (!walletId || core.mode !== "ready") return;
      try {
        const res = await listWalletActivity(core, walletId);
        if (epoch !== undefined && epoch !== detailEpochRef.current) return;
        setReviews(res.reviews ?? []);
        setLedger(res.ledger ?? []);
        setAudit(res.audit ?? []);
      } catch {
        if (epoch !== undefined && epoch !== detailEpochRef.current) return;
        setReviews([]);
        setLedger([]);
        setAudit([]);
      }
    },
    [core.mode, core.request],
  );

  const refreshWalletBalance = useCallback(
    async (w: SolanaWallet, silent = false, force = false) => {
      if (!silent) {
        setBusy(true);
        setError("");
      }
      try {
        const bal = await fetchWalletBalance(core, w.id, force);
        setBalances((prev) => ({ ...prev, [w.id]: bal }));
      } catch (e) {
        if (!silent) {
          setError(e instanceof Error ? e.message : "Balance check failed");
        }
      } finally {
        if (!silent) setBusy(false);
      }
    },
    [core],
  );

  useEffect(() => {
    void loadWallets();
  }, [loadWallets]);

  useEffect(() => {
    if (core.mode !== "ready" || wallets.length === 0) return;
    const configuredIds = wallets
      .filter((w) => w.rpc.configured)
      .map((w) => w.id)
      .sort()
      .join(",");
    if (!configuredIds || summaryFetchedKeyRef.current === configuredIds)
      return;
    summaryFetchedKeyRef.current = configuredIds;
    let active = true;
    void fetchWalletBalancesSummary(core)
      .then((summary) => {
        if (!active && !mountedRef.current) return;
        setBalances((prev) => {
          const next = { ...prev };
          for (const [id, bal] of Object.entries(summary)) {
            const existing = prev[id];
            if (
              existing &&
              (existing.dasUsed || (existing.tokens?.length ?? 0) > 0)
            ) {
              next[id] = {
                ...existing,
                lamports: bal.lamports,
                sol: bal.sol,
                solPriceUsd: bal.solPriceUsd ?? existing.solPriceUsd,
                solValueUsd: bal.solValueUsd ?? existing.solValueUsd,
                solChange24hPct:
                  bal.solChange24hPct ?? existing.solChange24hPct,
              };
            } else {
              next[id] = bal;
            }
          }
          return next;
        });
      })
      .catch(() => {
        // Selected-wallet full balance fetch below still runs reliably.
      });
    return () => {
      active = false;
    };
  }, [core.mode, core.request, wallets]);

  useEffect(() => {
    if (core.mode !== "ready" || !selected || !selected.rpc.configured) return;
    const wid = selected.id;
    if (
      balanceFetchedRef.current.has(wid) ||
      balanceInFlightRef.current.has(wid)
    ) {
      return;
    }
    let active = true;
    balanceInFlightRef.current.add(wid);
    void fetchWalletBalance(core, wid)
      .then((bal) => {
        if (!active && !mountedRef.current) return;
        balanceFetchedRef.current.add(wid);
        setBalances((prev) => ({ ...prev, [wid]: bal }));
      })
      .catch(() => {
        // Ignore silent fetch error; explicit refresh surfaces toast/error.
      })
      .finally(() => {
        balanceInFlightRef.current.delete(wid);
      });
    return () => {
      active = false;
    };
  }, [core.mode, core.request, selected?.id, selected?.rpc.configured]);

  useEffect(() => {
    const epoch = ++detailEpochRef.current;
    if (!selected) {
      setReviews([]);
      setLedger([]);
      setAudit([]);
      setHistory([]);
      return;
    }
    const cachedHist = historyCacheRef.current.get(selected.id);
    setHistory(cachedHist ? cachedHist.txs : []);
    void loadActivity(selected.id, epoch);
    if (activeTab === "activity") {
      void loadHistory(selected.id, false, epoch);
    }
  }, [selected?.id, selected?.updatedAt, activeTab, loadActivity, loadHistory]);

  async function refreshAllBalances() {
    setBusy(true);
    setError("");
    try {
      const list = await loadWallets();
      const configured = list.filter((w) => w.rpc.configured);
      if (configured.length > 0) {
        const summary = await fetchWalletBalancesSummary(core, true);
        setBalances((prev) => ({ ...prev, ...summary }));
      }
      if (selected && selected.rpc.configured) {
        const selBal = await fetchWalletBalance(core, selected.id, true);
        balanceFetchedRef.current.add(selected.id);
        setBalances((prev) => ({ ...prev, [selected.id]: selBal }));
      }
      if (selected) {
        await loadActivity(selected.id);
        if (activeTab === "activity") {
          await loadHistory(selected.id, true);
        }
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Balance refresh failed");
    } finally {
      setBusy(false);
    }
  }

  const stepUp = useWalletStepUp({
    core,
    ownerPasswordSet,
    setOwnerPasswordSet,
    setBusy,
    setError,
    setNotice,
    loadWallets,
    onVaultLocked: (retry) => setVaultUnlockModal({ open: true, retry }),
    t,
  });

  async function handleLockVault() {
    setBusy(true);
    setError("");
    try {
      const st = await lockSignerVault(core, "manual");
      setVaultLockStatus(st);
      setNotice(t("Signer vault locked."));
      pushNotification({
        source: "wallets",
        eventKey: "signer",
        tone: "warn",
        title: t("Signer vault locked."),
        actionRoute: "wallets/security",
        dedupeKey: "wallets:signer:locked",
      });
    } catch (err) {
      const msg =
        err instanceof Error ? err.message : t("Failed to lock vault");
      setError(msg);
      pushNotification({
        source: "wallets",
        eventKey: "signer",
        severity: "critical",
        tone: "error",
        sound: "error",
        title: t("Failed to lock vault"),
        detail: msg,
        actionRoute: "wallets/security",
      });
    } finally {
      setBusy(false);
    }
  }

  const actions = useWalletActions({
    core,
    wallets,
    selected,
    setBusy,
    setError,
    setNotice,
    setSelectedId,
    setActiveTab,
    setCreateModal,
    setDefaultRpc,
    setGlobalRpcOpen,
    setBackupResult,
    setRevealedKey,
    setClusters,
    setCreateClusterOpen,
    setClusterRecoveryModal,
    loadWallets,
    loadActivity,
    refreshWalletBalance,
    refreshAllBalances,
    runWithStepUp: stepUp.runWithStepUp,
    t,
  });

  const selBalance = selected ? balances[selected.id] : undefined;
  const activeWallets = wallets.filter((w) => !w.policy.archived);
  const totalSol = activeWallets.reduce((sum, w) => {
    const val = Number(balances[w.id]?.sol || "0");
    return Number.isFinite(val) ? sum + val : sum;
  }, 0);
  const totalUsd =
    activeWallets.reduce((sum, w) => {
      const val = balances[w.id]?.totalUsd ?? 0;
      return Number.isFinite(val) ? sum + val : sum;
    }, 0) + (polymarketUsd > 0 ? polymarketUsd : 0);
  const hasThreeCols = Boolean(
    walletSection === "solana" && selected && !viewingAll && !selectedCluster,
  );
  const hlAccounts = venueAccounts.filter(
    (a) => a.venue === "hyperliquid" || a.venue === "lighter",
  );
  const vaultLocked = Boolean(vaultLockStatus?.locked);

  async function handleEnableGlobalMainnetLive() {
    setBusy(true);
    setError("");
    try {
      await stepUp.runWithStepUp(
        "custody-mainnet-toggle",
        "*",
        async (tok) => {
          const next = await updateMainnetLiveStatus(core, true, tok);
          setMainnetLive(next);
          window.dispatchEvent(new Event("fased:mainnet-live-changed"));
          setNotice(t("Mainnet signing enabled"));
        },
        undefined,
        undefined,
        [{ label: t("Scope"), value: t("Mainnet Signing (Global)") }],
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Update failed"));
    } finally {
      setBusy(false);
    }
  }

  const activeRpcConfigured =
    walletSection === "evm"
      ? Boolean(evmDefaultRpc?.configured)
      : Boolean(defaultRpc?.configured);
  const activeRpcHostLabel =
    walletSection === "evm"
      ? evmDefaultRpc?.configured
        ? rpcProviderLabel(evmDefaultRpc.host)
        : ""
      : defaultRpc?.configured
        ? rpcProviderLabel(defaultRpc.host)
        : "";
  const activeRpcPublic =
    walletSection === "solana" &&
    Boolean(defaultRpc?.configured) &&
    isPublicSolanaRpc(defaultRpc?.host);
  const shortRpcChipText = activeRpcConfigured
    ? activeRpcHostLabel.includes("helius")
      ? "Helius"
      : activeRpcPublic
        ? t("Public RPC")
        : activeRpcHostLabel.length > 18
          ? `${activeRpcHostLabel.slice(0, 16)}…`
          : activeRpcHostLabel
    : t("Set RPC");

  return (
    <div className="wallet-workspace">
      <div className="wt-wallets-root wt-pane-shell">
        <h1 className="sr-only">{t("Wallets")}</h1>

        <header
          className="wt-subbar wt-wallets-subbar"
          role="region"
          aria-label={t("Wallets")}
        >
          <div className="wt-subbar-left">
            <div
              className="wt-subbar-nav"
              role="tablist"
              aria-label={t("Wallet sections")}
            >
              {(
                [
                  { id: "solana", label: t("Solana"), count: wallets.length },
                  { id: "evm", label: t("EVM"), count: evmWallets.length },
                  {
                    id: "api",
                    label: t("API Wallets"),
                    count: hlAccounts.length,
                  },
                  {
                    id: "watch",
                    label: t("Watch"),
                    count: watchedWallets.length,
                  },
                  {
                    id: "usage",
                    label: t("RPC & Usage"),
                    count: undefined,
                  },
                ] as const
              ).map((item) => (
                <button
                  key={item.id}
                  type="button"
                  role="tab"
                  aria-selected={walletSection === item.id}
                  className={`wt-subbar-tab${walletSection === item.id ? " is-active" : ""}`}
                  onClick={() => selectWalletSection(item.id)}
                >
                  <span>{item.label}</span>
                  {item.count !== undefined && (
                    <span className="f-tab-count">{item.count}</span>
                  )}
                </button>
              ))}
            </div>
          </div>

          <div className="wt-subbar-actions">
            {walletSection === "solana" && wallets.length > 0 && (
              <span className="wt-global-total f-mono">
                {`${totalSol.toFixed(2)} SOL`}
                {totalUsd > 0 ? ` · ${formatUsdValue(totalUsd)}` : ""}
              </span>
            )}
            {(walletSection === "solana" || walletSection === "evm") &&
              mainnetLive &&
              (mainnetLive.mainnetLiveForbidden ? (
                <span
                  className="f-pill"
                  data-testid="wallets-mainnet-live-pill"
                  data-tooltip={t("Locked by CLI")}
                >
                  {t("Mainnet · Locked")}
                </span>
              ) : mainnetLive.mainnetLiveEnabled ? (
                <span
                  className="f-pill is-ok"
                  data-testid="wallets-mainnet-live-pill"
                  data-tooltip={t(
                    "Mainnet signing is enabled for Solana, EVM & API wallets.",
                  )}
                >
                  {t("Mainnet Live")}
                </span>
              ) : (
                <button
                  type="button"
                  className="wt-btn-rose-sm"
                  disabled={busy}
                  data-testid="wallets-mainnet-live-enable-btn"
                  data-tooltip={t(
                    "Unlocks real Mainnet signing for all Solana, EVM & API wallets.",
                  )}
                  onClick={() => void handleEnableGlobalMainnetLive()}
                >
                  <Zap size={13} aria-hidden="true" />
                  <span>{t("Enable Mainnet")}</span>
                </button>
              ))}
            {(walletSection === "solana" || walletSection === "evm") && (
              <button
                type="button"
                className="wt-btn-soft wt-subbar-rpc-btn"
                disabled={busy}
                aria-label={t("Default RPC")}
                data-tooltip={
                  activeRpcConfigured
                    ? `${t("Default RPC")}: ${activeRpcHostLabel}`
                    : t("Set Default RPC (Helius recommended)")
                }
                onClick={() =>
                  walletSection === "evm"
                    ? setEvmDefaultRpcOpen(true)
                    : setGlobalRpcOpen(true)
                }
              >
                <Globe2 size={13} aria-hidden="true" />
                <span
                  className={`wt-rpc-dot ${!activeRpcConfigured ? "is-danger" : activeRpcPublic ? "is-warn" : "is-ok"}`}
                  aria-hidden="true"
                />
                <span>{shortRpcChipText}</span>
              </button>
            )}
            {vaultLocked ? (
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy}
                onClick={() => setVaultUnlockModal({ open: true, retry: null })}
              >
                <LockKeyhole size={13} aria-hidden="true" />
                <span>{t("Unlock Vault")}</span>
              </button>
            ) : (
              ownerPasswordSet && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy}
                  data-tooltip={t("Lock signer vault")}
                  onClick={() => void handleLockVault()}
                >
                  <LockKeyhole size={13} aria-hidden="true" />
                  <span>{t("Lock")}</span>
                </button>
              )
            )}
            <div className="wt-wmenu-wrap" ref={toolsMenuRef}>
              <button
                type="button"
                className="wt-btn-soft wt-tools-btn"
                disabled={busy}
                aria-label={t("Wallet tools")}
                aria-expanded={toolsMenuOpen}
                aria-haspopup="menu"
                onClick={() => setToolsMenuOpen((v) => !v)}
              >
                <span>{t("Tools")}</span>
                <ChevronDown size={13} aria-hidden="true" />
              </button>
              {toolsMenuOpen && (
                <div className="wt-wmenu wt-tools-menu" role="menu">
                  {walletSection === "solana" && (
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setToolsMenuOpen(false);
                        setBatchOpsState({ open: true, tab: "disperse" });
                      }}
                    >
                      <Layers size={13} aria-hidden="true" />
                      <span>{t("Batch Ops & Rent Reclaim")}</span>
                    </button>
                  )}
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setToolsMenuOpen(false);
                      setAddressBookOpen(true);
                    }}
                  >
                    <BookOpen size={13} aria-hidden="true" />
                    <span>{t("Address Book")}</span>
                  </button>
                  {walletSection === "solana" && (
                    <>
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => {
                          setToolsMenuOpen(false);
                          void actions.handleExportTaxCsv("standard");
                        }}
                      >
                        <Download size={13} aria-hidden="true" />
                        <span>{t("Export CSV (Standard)")}</span>
                      </button>
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => {
                          setToolsMenuOpen(false);
                          void actions.handleExportTaxCsv("koinly");
                        }}
                      >
                        <Download size={13} aria-hidden="true" />
                        <span>{t("Export CSV (Koinly)")}</span>
                      </button>
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => {
                          setToolsMenuOpen(false);
                          void actions.handleExportTaxCsv("cointracker");
                        }}
                      >
                        <Download size={13} aria-hidden="true" />
                        <span>{t("Export CSV (CoinTracker)")}</span>
                      </button>
                      {wallets.length >= 2 && (
                        <button
                          type="button"
                          role="menuitem"
                          className="is-danger"
                          onClick={() => {
                            setToolsMenuOpen(false);
                            setPanicOpen(true);
                          }}
                        >
                          <AlertTriangle size={13} aria-hidden="true" />
                          <span>{t("Emergency Evacuate")}</span>
                        </button>
                      )}
                    </>
                  )}
                </div>
              )}
            </div>
          </div>
        </header>

        <div className="wt-wallets-body">
          {walletSection === "usage" ? (
            <WalletUsageApisPanel
              core={core}
              runWithStepUp={stepUp.runWithStepUp}
              onOpenDataHub={() => navigate("data/solana")}
              onError={setError}
              onNotice={setNotice}
              t={t}
            />
          ) : walletSection === "watch" ? (
            <section className="wt-wmain" aria-label={t("Watch")}>
              <WalletWatchPanel
                core={core}
                items={watchedWallets}
                initialInspect={watchInspectSeed}
                busy={busy}
                t={t}
                onChanged={setWatchedWallets}
                onClearInitialInspect={() => setWatchInspectSeed(null)}
                onSwapTokenMint={(mint) => {
                  setSwapOutputMint(mint);
                  setActiveTab("swap");
                  selectWalletSection("solana");
                }}
                onTradeTokenMint={(mint, symbol) => {
                  if (selected) {
                    setTradeSolanaHandoff({
                      walletId: selected.id,
                      walletHandle: selected.handle,
                      mint,
                      symbol,
                    });
                  }
                  navigate("trade");
                }}
                onError={setError}
                onNotice={setNotice}
              />
            </section>
          ) : walletSection === "api" ? (
            <VenueAccountsPanel
              core={core}
              accounts={venueAccounts}
              t={t}
              runWithStepUp={stepUp.runWithStepUp}
              onChanged={setVenueAccounts}
              onError={setError}
              onNotice={setNotice}
              onOpenBridge={(acct) =>
                setBridgeModal({ open: true, account: acct ?? null })
              }
            />
          ) : walletSection === "evm" ? (
            <EvmWalletsPanel
              core={core}
              wallets={evmWallets}
              solanaWallets={wallets}
              defaultRpc={evmDefaultRpc}
              rawKeyExportAllowed={
                rawKeyExportAllowed || evmRawKeyExportAllowed
              }
              addressBook={addressBook}
              runWithStepUp={stepUp.runWithStepUp}
              busy={busy}
              setBusy={setBusy}
              setError={setError}
              setNotice={setNotice}
              onReload={loadEvmWallets}
              onOpenDefaultRpc={() => setEvmDefaultRpcOpen(true)}
              t={t}
            />
          ) : (
            <div className={`wt-wlayout${hasThreeCols ? " is-3col" : ""}`}>
              <WalletSidebar
                wallets={wallets}
                clusters={clusters}
                selectedId={viewingAll ? ALL_WALLETS_ID : (selected?.id ?? "")}
                balances={balances}
                busy={busy}
                securityPosture={securityPosture}
                ownerPasswordSet={ownerPasswordSet}
                vaultLocked={vaultLocked}
                t={t}
                onSelect={(id) => {
                  setSelectedId(id);
                  setError("");
                  setNotice("");
                }}
                onOpenNew={() =>
                  setCreateModal({
                    open: true,
                    tab: "create",
                    role: "mining",
                    createdWallet: null,
                  })
                }
                onRefreshAll={() => void refreshAllBalances()}
                onRegisterPasskey={() => void stepUp.handleRegisterPasskey()}
                onOpenPasswordSetup={stepUp.openPasswordSetup}
              />

              {viewingAll ? (
                <section className="wt-wmain" aria-label={t("Selected wallet")}>
                  <AllWalletsOverview
                    wallets={wallets}
                    balances={balances}
                    polymarketUsd={polymarketUsd}
                    t={t}
                    onSelectWallet={(id) => {
                      setSelectedId(id);
                      setActiveTab("tokens");
                    }}
                    onOpenNew={() =>
                      setCreateModal({
                        open: true,
                        tab: "create",
                        role: "mining",
                        createdWallet: null,
                      })
                    }
                  />
                </section>
              ) : selectedCluster ? (
                <WalletClusterDetailPanel
                  cluster={selectedCluster}
                  wallets={wallets}
                  balances={balances}
                  vaultLocked={vaultLocked}
                  busy={busy}
                  t={t}
                  onSelectWallet={(id) => {
                    setSelectedId(id);
                    setActiveTab("tokens");
                  }}
                  onDeriveWallet={() =>
                    void actions.handleDeriveClusterWallet(selectedCluster)
                  }
                  onRenameCluster={async (id, nextName) => {
                    setBusy(true);
                    setError("");
                    try {
                      const res = await renameWalletCluster(core, id, nextName);
                      setClusters((prev) =>
                        prev.map((c) => (c.id === id ? res.cluster : c)),
                      );
                      setNotice(t("Cluster renamed"));
                    } catch (err) {
                      const msg =
                        err instanceof Error
                          ? err.message
                          : t("Failed to rename cluster");
                      setError(msg);
                      throw err;
                    } finally {
                      setBusy(false);
                    }
                  }}
                  onOpenBackup={() =>
                    setClusterRecoveryModal({
                      open: true,
                      mode: "export",
                      cluster: selectedCluster,
                    })
                  }
                  onToggleFreeze={() =>
                    void actions.handleToggleClusterFreeze(selectedCluster)
                  }
                  onOpenBatchTab={(tab) =>
                    setBatchOpsState({
                      open: true,
                      tab,
                      clusterId: selectedCluster.id,
                    })
                  }
                />
              ) : !selected ? (
                <section className="wt-wmain" aria-label={t("Selected wallet")}>
                  <div className="wt-wpanel wt-wempty-hero">
                    <Wallet size={28} aria-hidden="true" />
                    <h2>{t("Create your first wallet")}</h2>
                    <div className="wt-wempty-actions">
                      <button
                        type="button"
                        className="wt-btn-rose-sm"
                        onClick={() =>
                          setCreateModal({
                            open: true,
                            tab: "create",
                            role: "mining",
                            createdWallet: null,
                          })
                        }
                      >
                        <Plus size={14} aria-hidden="true" />
                        <span>{t("Create Wallet")}</span>
                      </button>
                      <button
                        type="button"
                        className="wt-btn-soft"
                        onClick={() =>
                          setCreateModal({
                            open: true,
                            tab: "watch",
                            role: "watch",
                            createdWallet: null,
                          })
                        }
                      >
                        {t("Watch Address")}
                      </button>
                    </div>
                  </div>
                </section>
              ) : (
                <WalletDetailPanel
                  selected={selected}
                  wallets={wallets}
                  defaultRpc={defaultRpc}
                  selBalance={selBalance}
                  activeTab={activeTab}
                  setActiveTab={setActiveTab}
                  reviews={reviews}
                  ledger={ledger}
                  audit={audit}
                  history={history}
                  agents={agents.profiles.map((p) => ({
                    id: p.id,
                    name: p.name,
                  }))}
                  rawKeyExportAllowed={rawKeyExportAllowed}
                  mainnetLive={mainnetLive}
                  vaultLocked={vaultLocked}
                  busy={busy}
                  copiedAddress={actions.copiedAddress}
                  t={t}
                  onEnableMainnetLive={async () => {
                    setBusy(true);
                    setError("");
                    try {
                      await stepUp.runWithStepUp(
                        "custody-mainnet-toggle",
                        "*",
                        async (tok) => {
                          const next = await updateMainnetLiveStatus(
                            core,
                            true,
                            tok,
                          );
                          setMainnetLive(next);
                          window.dispatchEvent(
                            new Event("fased:mainnet-live-changed"),
                          );
                          setNotice(
                            `${selected.name}: ${t("Live trading enabled")}`,
                          );
                        },
                        undefined,
                        undefined,
                        [
                          { label: t("Wallet"), value: selected.name },
                          { label: t("Network"), value: t("Mainnet") },
                        ],
                      );
                    } catch (err) {
                      setError(
                        err instanceof Error ? err.message : t("Update failed"),
                      );
                    } finally {
                      setBusy(false);
                    }
                  }}
                  onCopyAddress={actions.copyAddress}
                  onRefreshBalance={(w) => refreshWalletBalance(w, false, true)}
                  onRefreshHistory={(id) => loadHistory(id, true)}
                  onToggleFreeze={actions.handleToggleFreeze}
                  onRenameWallet={async (id, nextName) => {
                    setBusy(true);
                    setError("");
                    try {
                      const res = await renameWallet(core, id, nextName);
                      setWallets((prev) =>
                        prev.map((w) => (w.id === id ? res.wallet : w)),
                      );
                      setNotice(t("Wallet renamed"));
                    } catch (err) {
                      const msg =
                        err instanceof Error
                          ? err.message
                          : t("Failed to rename wallet");
                      setError(msg);
                      throw err;
                    } finally {
                      setBusy(false);
                    }
                  }}
                  onOpenBackup={() => {
                    setBackupResult(null);
                    setBackupOpen(true);
                  }}
                  onOpenExportKey={() => setExportKeyOpen(true)}
                  onOpenReceive={() => setReceiveOpen(true)}
                  onOpenSendModal={(mode, mint, decimals) =>
                    setSendModal({ open: true, mode, mint, decimals })
                  }
                  onOpenGlobalRpc={() => setGlobalRpcOpen(true)}
                  onSaveMining={(draft) =>
                    actions.saveMiningSettings(selected, draft)
                  }
                  onActivateMining={() =>
                    actions.activateMiningDefaults(selected)
                  }
                  onActivateTrading={(perTx, daily) =>
                    actions.activateTradingDefaults(selected, perTx, daily)
                  }
                  onSaveConnections={(next) =>
                    actions.saveConnections(selected, next)
                  }
                  onSavePolicy={(pol) => actions.savePolicy(selected, pol)}
                  onSaveRpc={actions.handleSaveRpc}
                  onResetToDefaultRpc={actions.handleResetWalletRpc}
                  onPlanSweep={actions.handlePlanSweep}
                  onPrepareSweep={actions.handlePrepareSweep}
                  onFetchRemovalPreflight={actions.handleFetchRemovalPreflight}
                  onDrainWallet={actions.handleDrainWallet}
                  onArchiveWallet={actions.handleArchiveWallet}
                  onUnarchiveWallet={actions.handleUnarchiveWallet}
                  onDeleteWallet={actions.handleDeleteWallet}
                  onExecuteReview={actions.handleExecuteReview}
                  onFetchSwapQuote={async (req) => {
                    setBusy(true);
                    setError("");
                    try {
                      return await quoteWalletJupiterSwap(core, selected.id, {
                        ...req,
                        prepareReview: false,
                      });
                    } finally {
                      setBusy(false);
                    }
                  }}
                  onPrepareSwap={async (req) => {
                    setBusy(true);
                    setError("");
                    try {
                      const res = await quoteWalletJupiterSwap(
                        core,
                        selected.id,
                        {
                          ...req,
                          prepareReview: true,
                        },
                      );
                      await loadActivity(selected.id);
                      return res;
                    } finally {
                      setBusy(false);
                    }
                  }}
                  onCheckStatus={actions.handleCheckStatus}
                  onNavigate={(dest) => navigate(dest)}
                  onHandoffTradeToken={(mint, symbol) => {
                    setTradeSolanaHandoff({
                      walletId: selected.id,
                      walletHandle: selected.handle,
                      mint,
                      symbol,
                    });
                    navigate("trade");
                  }}
                  onInspectTokenMint={(mint) => {
                    setWatchInspectSeed({
                      address: mint,
                      mode: "token",
                      chain: "solana",
                    });
                    selectWalletSection("watch");
                  }}
                  externalSwapOutputMint={swapOutputMint}
                  onReclaimRent={async () => {
                    setBusy(true);
                    setError("");
                    setNotice("");
                    try {
                      const scan = await scanReclaimRent(core, {
                        walletIds: [selected.id],
                        execute: false,
                      });
                      const count = scan.reclaimableAccounts ?? 0;
                      if (count <= 0) {
                        setNotice(t("No empty token accounts to reclaim"));
                        return;
                      }
                      await stepUp.runWithStepUp(
                        "execute-batch",
                        "*",
                        async (tok) => {
                          const execRes = await scanReclaimRent(
                            core,
                            { walletIds: [selected.id], execute: true },
                            tok,
                          );
                          await refreshWalletBalance(selected, true, true);
                          setNotice(
                            `${t("Reclaimed")} ${execRes.totalRentSol || "0"} SOL (${execRes.closedCount ?? 0} ${t("accounts")})`,
                          );
                        },
                      );
                    } catch (err) {
                      setError(
                        err instanceof Error
                          ? err.message
                          : t("Reclaim rent failed"),
                      );
                    } finally {
                      setBusy(false);
                    }
                  }}
                />
              )}
            </div>
          )}
        </div>

        <WorkspaceTelemetry
          left={
            <>
              <StatusDotRail
                items={[
                  {
                    id: "signer",
                    label: t("Signer"),
                    tone: vaultLocked
                      ? "warn"
                      : securityPosture
                        ? "ok"
                        : "danger",
                    tooltip: `${t("Signer")} · ${
                      vaultLocked
                        ? t("Vault locked")
                        : securityPosture
                          ? t("Ready")
                          : t("Offline")
                    }`,
                    alertText: vaultLocked ? t("Vault locked") : undefined,
                    onClick: () => openSettingsModal("diagnostics"),
                  },
                  {
                    id: "solana-rpc",
                    label: t("RPC"),
                    tone: (
                      walletSection === "evm"
                        ? evmDefaultRpc?.configured
                        : defaultRpc?.configured
                    )
                      ? "ok"
                      : "warn",
                    tooltip: `${t("RPC")} · ${
                      walletSection === "evm"
                        ? evmDefaultRpc?.configured
                          ? `${rpcProviderLabel(evmDefaultRpc.host)} (${evmDefaultRpc.networkName})`
                          : t("Not configured")
                        : defaultRpc?.configured
                          ? rpcProviderLabel(defaultRpc.host)
                          : t("Not configured")
                    }`,
                    alertText: (
                      walletSection === "evm"
                        ? evmDefaultRpc?.configured
                        : defaultRpc?.configured
                    )
                      ? undefined
                      : t("RPC unconfigured"),
                    onClick: () => navigate("wallets/usage"),
                  },
                ]}
              />
              <span className="wt-tbar-item f-mono">
                {t("Wallets")}{" "}
                <b>
                  {walletSection === "evm" ? evmWallets.length : wallets.length}
                </b>
              </span>
              {hlAccounts.length > 0 && (
                <span className="wt-tbar-item f-mono">
                  {t("API Wallets")} <b>{hlAccounts.length}</b>
                </span>
              )}
            </>
          }
          right={
            <span className="wt-tbar-item f-mono">
              <b>{totalSol.toFixed(4)} SOL</b>
            </span>
          }
        />

        <WalletModals
          core={core}
          wallets={wallets}
          evmWallets={evmWallets}
          clusters={clusters}
          selected={selected}
          selBalance={selBalance}
          addressBook={addressBook}
          setAddressBook={setAddressBook}
          defaultRpc={defaultRpc}
          securityPosture={securityPosture}
          rawKeyExportAllowed={rawKeyExportAllowed}
          busy={busy}
          setBusy={setBusy}
          setError={setError}
          t={t}
          globalRpcOpen={globalRpcOpen}
          setGlobalRpcOpen={setGlobalRpcOpen}
          createModal={createModal}
          setCreateModal={setCreateModal}
          receiveOpen={receiveOpen}
          setReceiveOpen={setReceiveOpen}
          sendModal={sendModal}
          setSendModal={setSendModal}
          exportKeyOpen={exportKeyOpen}
          setExportKeyOpen={setExportKeyOpen}
          revealedKey={revealedKey}
          setRevealedKey={setRevealedKey}
          backupOpen={backupOpen}
          setBackupOpen={setBackupOpen}
          backupResult={backupResult}
          addressBookOpen={addressBookOpen}
          setAddressBookOpen={setAddressBookOpen}
          bridgeModal={bridgeModal}
          setBridgeModal={setBridgeModal}
          panicOpen={panicOpen}
          setPanicOpen={setPanicOpen}
          createClusterOpen={createClusterOpen}
          setCreateClusterOpen={setCreateClusterOpen}
          clusterRecoveryModal={clusterRecoveryModal}
          setClusterRecoveryModal={setClusterRecoveryModal}
          batchOpsOpen={batchOpsState.open}
          batchOpsTab={batchOpsState.tab}
          batchOpsClusterId={batchOpsState.clusterId}
          setBatchOpsOpen={(v) =>
            setBatchOpsState((prev) => ({ ...prev, open: v }))
          }
          pendingLoosen={actions.pendingLoosen}
          setPendingLoosen={actions.setPendingLoosen}
          stepUp={stepUp}
          loadActivity={loadActivity}
          refreshAllBalances={refreshAllBalances}
          onSaveDefaultRpc={actions.handleSaveDefaultRpc}
          onCreateNative={actions.handleCreateNative}
          onAttachExternal={actions.handleAttachExternal}
          onRestoreBackup={actions.handleRestoreBackup}
          onActivateMining={actions.activateMiningDefaults}
          onActivateTrading={(w) => actions.activateTradingDefaults(w)}
          onExecuteReview={actions.handleExecuteReview}
          onRevealPrivateKey={actions.handleRevealPrivateKey}
          onExportBackup={actions.handleExportBackup}
          onRunPanic={actions.handlePanicEvacuate}
          onCreateCluster={actions.handleCreateCluster}
          onExportClusterRecovery={actions.handleExportClusterRecovery}
          onImportClusterRecovery={actions.handleImportClusterRecovery}
          onRunBatchDisperse={actions.handleRunBatchDisperse}
          onRunBatchConsolidate={actions.handleRunBatchConsolidate}
        />

        {evmDefaultRpcOpen && (
          <EvmDefaultRpcModal
            defaultRpc={evmDefaultRpc}
            busy={busy}
            runWithStepUp={stepUp.runWithStepUp}
            core={core}
            onSaved={async (rpc) => {
              setEvmDefaultRpc(rpc);
              setNotice(t("Default EVM RPC updated"));
              await loadEvmWallets();
            }}
            onClose={() => setEvmDefaultRpcOpen(false)}
            t={t}
          />
        )}

        {vaultUnlockModal.open && (
          <VaultUnlockModal
            core={core}
            status={vaultLockStatus}
            passkeyEnabled={Boolean(securityPosture?.passkeyEnabled)}
            t={t}
            onClose={() => setVaultUnlockModal({ open: false, retry: null })}
            onUnlocked={async () => {
              const retry = vaultUnlockModal.retry;
              setVaultUnlockModal({ open: false, retry: null });
              setError("");
              setNotice(t("Signer vault unlocked."));
              pushNotification({
                source: "wallets",
                eventKey: "signer",
                tone: "success",
                sound: "fill",
                title: t("Signer vault unlocked."),
                actionRoute: "wallets/security",
                dedupeKey: "wallets:signer:unlocked",
              });
              await loadWallets();
              if (retry) {
                await retry();
              }
            }}
          />
        )}
      </div>
    </div>
  );
}
