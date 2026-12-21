import { portfolioHoldings } from "./wallet-helpers";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
} from "react";
import {
  Activity,
  ArrowLeftRight,
  BarChart3,
  Check,
  CircleHelp,
  Copy,
  ExternalLink,
  Layers,
  LockKeyhole,
  Pencil,
  Plus,
  RefreshCw,
  ShieldCheck,
  Trash2,
  X,
  Zap,
} from "../../icons";
import { listEVMWallets } from "../../evm-wallets";
import {
  openExternalBrowserURL,
  resolveDesktopBrowserOrigin,
} from "../../desktop-runtime";
import { handoffTaskDraftToTasks } from "../../tasks";
import {
  discoverBrowserEvmProviders,
  extractWalletErrorMessage,
  NoBrowserWalletError,
  signEip712WithBrowserWallet,
  signPersonalMessageWithBrowserWallet,
  type DiscoveredEvmProvider,
} from "./browser-evm-signer";
import { useBrowserWalletPicker } from "./BrowserWalletPickerModal";
import {
  approveLighterIntegrator,
  approveVenueBuilderFee,
  cancelVenueAccountOrder,
  changeLighterAccountTier,
  createVenueAccount,
  deleteVenueAccount,
  executeHyperliquidApproveAgent,
  fetchLighterNonceStatus,
  fetchMainnetLiveStatus,
  fetchVenueAccountBalance,
  fetchVenueAccountFills,
  fetchVenueAccountFunding,
  fetchVenueAccountOpenOrders,
  fetchVenueAccountPortfolio,
  fetchVenueAccountPositions,
  fetchVenueAccountSubAccounts,
  generateVenueAccountAgentKey,
  isLighterIntegratorTierEligible,
  lookupLighterAccountsByL1,
  normalizeLighterUserTier,
  registerLighterAccountKey,
  renameVenueAccount,
  setVenueAccountLiveTrading,
  testVenueAccountConnection,
  updateVenueAccountPolicy,
  type CoreRequestOnly,
  type HyperliquidSubAccountSummary,
  type LighterNonceStatus,
  type LighterSubAccountSummary,
  type MainnetLiveStatus,
  type VenueAccountPublic,
  type VenueOpenOrder,
  type VenuePortfolioPeriod,
  type VenuePosition,
  type VenueUserFill,
  type VenueUserFunding,
} from "../../wallets";
import { Dialog } from "../shared";
import {
  HyperliquidFundingModal,
  type HyperliquidFundingTab,
} from "./HyperliquidFundingModal";
import type { RunWithStepUpFn } from "./useWalletActions";
import { DONUT_PALETTE, WalletDonutChart } from "./WalletDonutChart";
import {
  formatReadableAmount,
  formatUsdValue,
  shortAddress,
} from "./wallet-helpers";

type HLTab = "positions" | "orders" | "portfolio" | "journal" | "safety";
type PortfolioWindow = "day" | "week" | "month" | "allTime";
type DesktopSignAction =
  | "approve-agent"
  | "approve-builder"
  | "lighter-register"
  | "lighter-integrator";

const ALL_HL_ID = "__all_hl__";

function isLighterAccount(
  acct: VenueAccountPublic | null | undefined,
): boolean {
  return Boolean(
    acct && (acct.venue === "lighter" || acct.accountType === "lighter_api"),
  );
}

function keyStepUpAction(acct: VenueAccountPublic | null | undefined): string {
  return isLighterAccount(acct) ? "lighter-key" : "hyperliquid-key";
}

function lighterExplorerUrl(addr: string, network?: string): string {
  if ((network || "").toLowerCase() === "testnet") {
    return `https://app.lighter.xyz/explorer/accounts/${encodeURIComponent(addr)}`;
  }
  return `https://app.lighter.xyz/explorer/accounts/${encodeURIComponent(addr)}`;
}

function hypurrAddressUrl(addr: string, network?: string): string {
  if ((network || "").toLowerCase() === "testnet") {
    return `https://app.hyperliquid-testnet.xyz/explorer/address/${encodeURIComponent(addr)}`;
  }
  return `https://hypurrscan.io/address/${encodeURIComponent(addr)}`;
}

function hypurrTxUrl(hash: string, network?: string): string {
  if ((network || "").toLowerCase() === "testnet") {
    return `https://app.hyperliquid-testnet.xyz/explorer/tx/${encodeURIComponent(hash)}`;
  }
  return `https://hypurrscan.io/tx/${encodeURIComponent(hash)}`;
}

function formatShortTime(tsMs: number): string {
  if (!tsMs) return "—";
  const d = new Date(tsMs);
  return `${String(d.getMonth() + 1).padStart(2, "0")}/${String(d.getDate()).padStart(2, "0")} ${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

export function VenueAccountsPanel({
  core,
  accounts,
  t,
  runWithStepUp,
  onChanged,
  onOpenBridge,
  onError,
  onNotice,
}: {
  core: CoreRequestOnly;
  accounts: VenueAccountPublic[];
  t: (key: string) => string;
  runWithStepUp?: RunWithStepUpFn;
  onChanged: (next: VenueAccountPublic[]) => void;
  onOpenBridge: (acct?: VenueAccountPublic) => void;
  onError?: (msg: string) => void;
  onNotice?: (msg: string) => void;
}) {
  const inspectorRef = useRef<HTMLElement>(null);
  const hlAccounts = useMemo(
    () =>
      accounts.filter(
        (a) => a.venue === "hyperliquid" || a.venue === "lighter",
      ),
    [accounts],
  );
  const [selectedId, setSelectedId] = useState("");
  const [activeTab, setActiveTab] = useState<HLTab>("positions");
  const [lighterTab, setLighterTab] = useState<
    "overview" | "positions" | "orders" | "safety"
  >("overview");
  const [portfolioWindow, setPortfolioWindow] =
    useState<PortfolioWindow>("day");
  const [journalView, setJournalView] = useState<"fills" | "funding">("fills");
  const [isWideDesktop, setIsWideDesktop] = useState(() =>
    typeof window !== "undefined" && typeof window.matchMedia === "function"
      ? window.matchMedia("(min-width: 1200px)").matches
      : true,
  );

  // Add account modal state
  const [adding, setAdding] = useState(false);
  const [addVenue, setAddVenue] = useState<"hyperliquid" | "lighter">(
    "hyperliquid",
  );
  const [helpOpen, setHelpOpen] = useState(false);
  const [name, setName] = useState("");
  const [network, setNetwork] = useState<"mainnet" | "testnet">("mainnet");
  const [mainAddress, setMainAddress] = useState("");
  const [agentAddress, setAgentAddress] = useState("");
  const [agentPrivateKey, setAgentPrivateKey] = useState("");
  const [generateAgentKey, setGenerateAgentKey] = useState(true);
  const [lighterAccountIndex, setLighterAccountIndex] = useState("");
  const [lighterApiKeyIndex, setLighterApiKeyIndex] = useState("3");
  const [lighterPrivateKey, setLighterPrivateKey] = useState("");
  const [lighterLookupBusy, setLighterLookupBusy] = useState(false);
  const [lighterLookupErr, setLighterLookupErr] = useState("");
  const [lighterDiscovered, setLighterDiscovered] = useState<
    LighterSubAccountSummary[]
  >([]);
  const [lighterNonceCache, setLighterNonceCache] = useState<
    Record<string, { loading: boolean; status?: LighterNonceStatus }>
  >({});
  const [maxOrderUsd, setMaxOrderUsd] = useState("500");
  const [maxDailyVolumeUsd, setMaxDailyVolumeUsd] = useState("2500");
  const [maxLeverage, setMaxLeverage] = useState("5");
  const [allowTasks, setAllowTasks] = useState(true);

  const [busy, setBusy] = useState(false);
  const [mainnetLive, setMainnetLive] = useState<MainnetLiveStatus | null>(
    null,
  );
  const [error, setErrorState] = useState("");
  const addingRef = useRef(adding);
  addingRef.current = adding;
  const setError = useCallback(
    (msg: string) => {
      if (addingRef.current) {
        setErrorState(msg);
      } else {
        setErrorState("");
        if (msg.trim()) onError?.(msg);
      }
    },
    [onError],
  );
  const setNotice = useCallback(
    (msg: string) => {
      if (msg.trim()) onNotice?.(msg);
    },
    [onNotice],
  );
  const [editingName, setEditingName] = useState(false);
  const [nameDraft, setNameDraft] = useState("");
  const [renaming, setRenaming] = useState(false);
  const [copiedKey, setCopiedKey] = useState("");
  const [confirmRemove, setConfirmRemove] = useState(false);
  const [subAccounts, setSubAccounts] = useState<
    HyperliquidSubAccountSummary[]
  >([]);
  const [transferModalAcct, setTransferModalAcct] =
    useState<VenueAccountPublic | null>(null);
  const [fundingModalTab, setFundingModalTab] =
    useState<HyperliquidFundingTab>("transfer");
  const [desktopSignModal, setDesktopSignModal] = useState<{
    account: VenueAccountPublic;
    action: DesktopSignAction;
    url: string;
    checking?: boolean;
  } | null>(null);
  const accountsRef = useRef(accounts);
  accountsRef.current = accounts;
  const { resolveBrowserProvider, walletPickerModal } =
    useBrowserWalletPicker(t);

  // Per-account live HL analytics cache
  const [detailCache, setDetailCache] = useState<
    Record<
      string,
      {
        loading: boolean;
        positions: VenuePosition[];
        orders: VenueOpenOrder[];
        fills: VenueUserFill[];
        funding: VenueUserFunding[];
        periods: VenuePortfolioPeriod[];
      }
    >
  >({});

  // Inspector draft state for selected account
  const selected = useMemo(() => {
    if (selectedId === ALL_HL_ID) return null;
    return hlAccounts.find((a) => a.id === selectedId) ?? hlAccounts[0] ?? null;
  }, [hlAccounts, selectedId]);
  const viewingAll = selectedId === ALL_HL_ID && hlAccounts.length > 0;

  const [draftMaxOrder, setDraftMaxOrder] = useState("500");
  const [draftMaxDailyVol, setDraftMaxDailyVol] = useState("2500");
  const [draftMaxDailyLoss, setDraftMaxDailyLoss] = useState("1000");
  const [draftMaxLev, setDraftMaxLev] = useState("5");
  const [draftAllowTasks, setDraftAllowTasks] = useState(true);
  const [draftAllowAgents, setDraftAllowAgents] = useState(false);

  useEffect(() => {
    if (
      typeof window === "undefined" ||
      typeof window.matchMedia !== "function"
    ) {
      return;
    }
    const mql = window.matchMedia("(min-width: 1200px)");
    const sync = () => setIsWideDesktop(mql.matches);
    sync();
    mql.addEventListener("change", sync);
    return () => mql.removeEventListener("change", sync);
  }, []);

  useEffect(() => {
    if (
      selectedId !== ALL_HL_ID &&
      hlAccounts.length > 0 &&
      !hlAccounts.some((a) => a.id === selectedId)
    ) {
      setSelectedId(hlAccounts[0].id);
    }
  }, [hlAccounts, selectedId]);

  useEffect(() => {
    if (!selected) return;
    setDraftMaxOrder(String(selected.policy.maxOrderUsd ?? 500));
    setDraftMaxDailyVol(String(selected.policy.maxDailyVolumeUsd ?? 2500));
    setDraftMaxDailyLoss(String(selected.policy.maxDailyLossUsd ?? 1000));
    setDraftMaxLev(String(selected.policy.maxLeverage ?? 5));
    setDraftAllowTasks(Boolean(selected.policy.allowTasks));
    setDraftAllowAgents(Boolean(selected.policy.allowAgents));
    setConfirmRemove(false);
    setEditingName(false);
    setNameDraft(selected.name);
  }, [selected?.id, selected?.updatedAt]);

  async function handleSaveRename() {
    if (!selected) return;
    const clean = nameDraft.trim();
    if (!clean) return;
    if (clean === selected.name) {
      setEditingName(false);
      return;
    }
    setRenaming(true);
    setError("");
    setNotice("");
    try {
      const res = await renameVenueAccount(core, selected.id, clean);
      onChanged(
        accountsRef.current.map((a) =>
          a.id === selected.id ? res.account : a,
        ),
      );
      setEditingName(false);
      setNotice(t("Wallet renamed."));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to rename wallet"),
      );
    } finally {
      setRenaming(false);
    }
  }

  useEffect(() => {
    setLighterTab("overview");
  }, [selected?.id]);

  useEffect(() => {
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
  }, [core]);

  async function handleToggleAccountLiveTrading(
    acct: VenueAccountPublic,
    enable: boolean,
  ) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const exec = async (tok?: string) => {
        const res = await setVenueAccountLiveTrading(
          core,
          acct.id,
          enable,
          tok,
        );
        setMainnetLive({
          mainnetLiveEnabled: res.mainnetLiveEnabled,
          mainnetLiveSource: res.mainnetLiveSource,
          mainnetLiveForbidden: res.mainnetLiveForbidden,
        });
        onChanged(
          accountsRef.current.map((a) =>
            a.id === res.account.id ? res.account : a,
          ),
        );
        window.dispatchEvent(new Event("fased:mainnet-live-changed"));
        setNotice(
          enable
            ? `${acct.name}: ${t("Live trading enabled")}`
            : `${acct.name}: ${t("Live trading paused")}`,
        );
      };
      if (enable && runWithStepUp) {
        await runWithStepUp(
          "custody-mainnet-toggle",
          "*",
          exec,
          undefined,
          undefined,
          [
            { label: t("Wallet"), value: acct.name },
            { label: t("Network"), value: t("Mainnet") },
          ],
        );
      } else {
        await exec();
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Update failed"));
    } finally {
      setBusy(false);
    }
  }

  // Handle Desktop -> System Browser external signing deep links
  // (e.g. #wallets/api?hlAction=approve-agent&accountId=ven_...).
  useEffect(() => {
    if (typeof window === "undefined" || hlAccounts.length === 0) return;
    const hash = window.location.hash || "";
    const qIdx = hash.indexOf("?");
    if (qIdx < 0) return;
    const params = new URLSearchParams(hash.slice(qIdx + 1));
    const hlAction = (params.get("hlAction") || "").trim();
    const acctId = (params.get("accountId") || "").trim();
    if (!hlAction || !acctId) return;
    const target = hlAccounts.find((a) => a.id === acctId);
    if (!target) return;

    setSelectedId(target.id);
    if (hlAction === "funding") {
      const tabParam = (params.get("tab") || "").trim();
      setFundingModalTab(
        tabParam === "deposit" || tabParam === "withdraw"
          ? tabParam
          : "transfer",
      );
      setTransferModalAcct(target);
    } else if (hlAction === "approve-agent") {
      setNotice(
        `${t("Ready to sign in browser wallet")} · ${t("Click Approve Agent below")}`,
      );
    } else if (hlAction === "approve-builder") {
      setNotice(
        `${t("Ready to sign in browser wallet")} · ${t("Click Approve Builder Fee below")}`,
      );
    } else if (hlAction === "lighter-register") {
      setNotice(
        `${t("Ready to sign in browser wallet")} · ${t("Click Register API Key below")}`,
      );
    } else if (hlAction === "lighter-integrator") {
      setNotice(
        `${t("Ready to sign in browser wallet")} · ${t("Click Approve Integrator below")}`,
      );
    }
    const cleanHash = hash.slice(0, qIdx);
    try {
      window.history.replaceState(null, "", cleanHash || "#wallets/api");
    } catch {
      // ignore restricted history API
    }
  }, [hlAccounts, t]);

  function isDesktopSignActionDone(
    acct: VenueAccountPublic,
    action: DesktopSignAction,
  ): boolean {
    if (action === "approve-agent") return Boolean(acct.agentApproved);
    if (action === "approve-builder") return Boolean(acct.builderFeeApproved);
    if (action === "lighter-register")
      return Boolean(acct.lighterKeyRegistered);
    if (action === "lighter-integrator")
      return Boolean(acct.integratorFeeApproved);
    return false;
  }

  async function openDesktopBrowserSignModal(
    acct: VenueAccountPublic,
    action: DesktopSignAction,
  ) {
    const origin = await resolveDesktopBrowserOrigin();
    const url = `${origin}/#wallets/api?hlAction=${encodeURIComponent(action)}&accountId=${encodeURIComponent(acct.id)}`;
    setDesktopSignModal({ account: acct, action, url });
  }

  async function checkDesktopSignCompletion(
    acctId: string,
    action: DesktopSignAction,
    showBusy = false,
  ) {
    if (showBusy) {
      setDesktopSignModal((prev) =>
        prev ? { ...prev, checking: true } : prev,
      );
    }
    try {
      const ref = await fetchVenueAccountBalance(core, acctId);
      const nextList = accountsRef.current.map((a) =>
        a.id === acctId ? ref.account : a,
      );
      onChanged(nextList);
      if (isDesktopSignActionDone(ref.account, action)) {
        setDesktopSignModal(null);
        setNotice(t("Approved via browser wallet"));
      }
    } catch {
      // Keep polling quietly while user finishes signing in browser.
    } finally {
      if (showBusy) {
        setDesktopSignModal((prev) =>
          prev ? { ...prev, checking: false } : prev,
        );
      }
    }
  }

  useEffect(() => {
    if (!desktopSignModal) return;
    const { account, action } = desktopSignModal;
    const timer = window.setInterval(() => {
      void checkDesktopSignCompletion(account.id, action, false);
    }, 2500);
    return () => window.clearInterval(timer);
  }, [desktopSignModal?.account.id, desktopSignModal?.action]);

  async function hasMatchingLocalEvmWallet(
    mainAddr?: string,
  ): Promise<boolean> {
    const want = (mainAddr || "").trim().toLowerCase();
    if (!want) return false;
    try {
      const evmRes = await listEVMWallets(core);
      return (evmRes.wallets ?? []).some(
        (w) => w.address.trim().toLowerCase() === want,
      );
    } catch {
      return false;
    }
  }

  async function loadLighterNonce(acct: VenueAccountPublic) {
    if (!isLighterAccount(acct) || !acct.lighterAccountIndex) return;
    setLighterNonceCache((p) => ({
      ...p,
      [acct.id]: { loading: true, status: p[acct.id]?.status },
    }));
    try {
      const st = await fetchLighterNonceStatus(core, acct.id);
      setLighterNonceCache((p) => ({
        ...p,
        [acct.id]: { loading: false, status: st },
      }));
    } catch {
      setLighterNonceCache((p) => ({
        ...p,
        [acct.id]: { loading: false, status: p[acct.id]?.status },
      }));
    }
  }

  async function loadLighterLivePositionsAndOrders(acct: VenueAccountPublic) {
    if (!isLighterAccount(acct)) return;
    setDetailCache((p) => ({
      ...p,
      [acct.id]: {
        loading: true,
        positions: p[acct.id]?.positions ?? [],
        orders: p[acct.id]?.orders ?? [],
        fills: p[acct.id]?.fills ?? [],
        funding: p[acct.id]?.funding ?? [],
        periods: p[acct.id]?.periods ?? [],
      },
    }));
    const [posRes, ordRes] = await Promise.allSettled([
      fetchVenueAccountPositions(core, acct.id),
      fetchVenueAccountOpenOrders(core, acct.id),
    ]);
    setDetailCache((p) => ({
      ...p,
      [acct.id]: {
        loading: false,
        positions:
          posRes.status === "fulfilled"
            ? (posRes.value.positions ?? [])
            : (p[acct.id]?.positions ?? []),
        orders:
          ordRes.status === "fulfilled"
            ? (ordRes.value.orders ?? [])
            : (p[acct.id]?.orders ?? []),
        fills: p[acct.id]?.fills ?? [],
        funding: p[acct.id]?.funding ?? [],
        periods: p[acct.id]?.periods ?? [],
      },
    }));
  }

  async function loadAccountAnalytics(acct: VenueAccountPublic, force = false) {
    if (isLighterAccount(acct)) {
      await loadLighterNonce(acct);
      return;
    }
    if (
      !force &&
      detailCache[acct.id]?.positions &&
      !detailCache[acct.id].loading
    ) {
      // already fetched once; still allow explicit refresh via force
    }
    setDetailCache((p) => ({
      ...p,
      [acct.id]: {
        loading: true,
        positions: p[acct.id]?.positions ?? [],
        orders: p[acct.id]?.orders ?? [],
        fills: p[acct.id]?.fills ?? [],
        funding: p[acct.id]?.funding ?? [],
        periods: p[acct.id]?.periods ?? [],
      },
    }));
    const [posRes, ordRes, fillRes, fundRes, pfRes] = await Promise.allSettled([
      fetchVenueAccountPositions(core, acct.id),
      fetchVenueAccountOpenOrders(core, acct.id),
      fetchVenueAccountFills(core, acct.id),
      fetchVenueAccountFunding(core, acct.id),
      fetchVenueAccountPortfolio(core, acct.id),
    ]);
    setDetailCache((p) => ({
      ...p,
      [acct.id]: {
        loading: false,
        positions:
          posRes.status === "fulfilled"
            ? (posRes.value.positions ?? [])
            : (p[acct.id]?.positions ?? []),
        orders:
          ordRes.status === "fulfilled"
            ? (ordRes.value.orders ?? [])
            : (p[acct.id]?.orders ?? []),
        fills:
          fillRes.status === "fulfilled"
            ? (fillRes.value.fills ?? [])
            : (p[acct.id]?.fills ?? []),
        funding:
          fundRes.status === "fulfilled"
            ? (fundRes.value.funding ?? [])
            : (p[acct.id]?.funding ?? []),
        periods:
          pfRes.status === "fulfilled"
            ? (pfRes.value.periods ?? [])
            : (p[acct.id]?.periods ?? []),
      },
    }));
  }

  useEffect(() => {
    if (!selected) return;
    if (isLighterAccount(selected)) {
      if (!lighterNonceCache[selected.id]) {
        void loadLighterNonce(selected);
      }
      return;
    }
    if (!detailCache[selected.id]) {
      void loadAccountAnalytics(selected);
    }
  }, [selected?.id]);

  function openAddModal(venue: "hyperliquid" | "lighter" = "hyperliquid") {
    setAddVenue(venue);
    setError("");
    setLighterLookupErr("");
    setLighterDiscovered([]);
    setAdding(true);
  }

  async function handleLighterLookup() {
    const addr = mainAddress.trim();
    if (!addr) {
      setLighterLookupErr(t("Enter Main 0x address first"));
      return;
    }
    setLighterLookupBusy(true);
    setLighterLookupErr("");
    try {
      const res = await lookupLighterAccountsByL1(core, addr, network);
      const subs = res.subAccounts ?? [];
      setLighterDiscovered(subs);
      if (subs.length > 0) {
        setLighterAccountIndex(String(subs[0].index));
      } else {
        setLighterLookupErr(t("No Lighter account found for this address"));
      }
    } catch (err) {
      setLighterDiscovered([]);
      setLighterLookupErr(
        err instanceof Error ? err.message : t("Lighter lookup failed"),
      );
    } finally {
      setLighterLookupBusy(false);
    }
  }

  async function copyText(text: string, tag: string) {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(tag);
      window.setTimeout(() => setCopiedKey(""), 1400);
    } catch {
      // ignore clipboard errors
    }
  }

  async function handleCreate(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const isLtr = addVenue === "lighter";
      const parsedAcctIdx = Number(lighterAccountIndex);
      const parsedKeyIdx = Number(lighterApiKeyIndex);
      const payload = isLtr
        ? {
            name: name.trim(),
            accountType: "lighter_api" as const,
            venue: "lighter" as const,
            network,
            mainAddress: mainAddress.trim(),
            lighterAccountIndex:
              Number.isFinite(parsedAcctIdx) && parsedAcctIdx > 0
                ? Math.trunc(parsedAcctIdx)
                : 0,
            lighterApiKeyIndex:
              Number.isFinite(parsedKeyIdx) &&
              parsedKeyIdx >= 0 &&
              parsedKeyIdx <= 254
                ? Math.trunc(parsedKeyIdx)
                : 3,
            lighterPrivateKey: generateAgentKey
              ? undefined
              : lighterPrivateKey.trim() || undefined,
            generateAgentKey,
            withdrawalsEnabled: false,
            policy: {
              approvalMode: "bounded_auto" as const,
              maxOrderUsd: Number(maxOrderUsd) || 500,
              maxDailyVolumeUsd: Number(maxDailyVolumeUsd) || 2500,
              maxDailyLossUsd: Number(maxDailyVolumeUsd) || 2500,
              maxLeverage: Number(maxLeverage) || 5,
              marginMode: "isolated" as const,
              spotOnly: false,
              allowTasks,
              allowAgents: false,
              frozen: false,
              ...(network === "mainnet" ? { liveTradingEnabled: false } : {}),
            },
          }
        : {
            name: name.trim(),
            accountType: "hyperliquid_api" as const,
            venue: "hyperliquid" as const,
            network,
            mainAddress: mainAddress.trim(),
            agentAddress: generateAgentKey
              ? undefined
              : agentAddress.trim() || undefined,
            agentPrivateKey: generateAgentKey
              ? undefined
              : agentPrivateKey.trim() || undefined,
            generateAgentKey,
            withdrawalsEnabled: false,
            policy: {
              approvalMode: "bounded_auto" as const,
              maxOrderUsd: Number(maxOrderUsd) || 500,
              maxDailyVolumeUsd: Number(maxDailyVolumeUsd) || 2500,
              maxDailyLossUsd: Number(maxDailyVolumeUsd) || 2500,
              maxLeverage: Number(maxLeverage) || 5,
              marginMode: "isolated" as const,
              spotOnly: false,
              allowTasks,
              allowAgents: false,
              frozen: false,
              ...(network === "mainnet" ? { liveTradingEnabled: false } : {}),
            },
          };
      const runCreate = async (tok?: string) => {
        const res = await createVenueAccount(core, payload, tok);
        const createdFinal = res.account;
        onChanged([...accounts, createdFinal]);
        setSelectedId(createdFinal.id);
        setAdding(false);
        setName("");
        setMainAddress("");
        setAgentAddress("");
        setAgentPrivateKey("");
        setLighterAccountIndex("");
        setLighterApiKeyIndex("3");
        setLighterPrivateKey("");
        setLighterDiscovered([]);
        setLighterLookupErr("");
        setGenerateAgentKey(true);
        setNotice(`${t("Connected")}: ${createdFinal.name}`);
      };
      if (runWithStepUp) {
        const regScope = `register:${network === "testnet" ? "testnet" : "mainnet"}`;
        await runWithStepUp(
          isLtr ? "lighter-key" : "hyperliquid-key",
          regScope,
          runCreate,
        );
      } else {
        await runCreate();
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not add API wallet"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleGenerateAgentKey(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const runRotate = async (tok?: string) => {
        const res = await generateVenueAccountAgentKey(core, acct.id, tok);
        const nextFinal = res.account;
        onChanged(accounts.map((a) => (a.id === nextFinal.id ? nextFinal : a)));
        if (isLighterAccount(nextFinal)) {
          setNotice(
            `${t("Rotated Lighter L2 key")}: ${shortAddress(nextFinal.lighterPublicKeyHex || "", 8, 6)} — ${t("click Register API Key")}`,
          );
          void loadLighterNonce(nextFinal);
        } else {
          setNotice(
            `${t("Generated vault agent key")}: ${shortAddress(nextFinal.agentAddress || "")} — ${t("click Approve Agent to authorize on Hyperliquid")}`,
          );
        }
      };
      if (runWithStepUp) {
        await runWithStepUp(keyStepUpAction(acct), acct.id, runRotate);
      } else {
        await runRotate();
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not generate agent key"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleRegisterLighterKey(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    const applyRegDone = async (
      done: Awaited<ReturnType<typeof registerLighterAccountKey>>,
    ) => {
      onChanged(accounts.map((a) => (a.id === acct.id ? done.account : a)));
      setNotice(done.message || t("Lighter API key registered"));
      await loadLighterNonce(done.account);
    };
    const signWithBrowser = async (
      browserProviders?: DiscoveredEvmProvider[],
    ) => {
      const picked = await resolveBrowserProvider(
        acct.mainAddress,
        browserProviders,
      );
      if (!picked) throw new NoBrowserWalletError();
      const runBrowser = async (tok?: string) => {
        const prepFinal = await registerLighterAccountKey(
          core,
          acct.id,
          { useLocalWallet: false },
          tok,
        );
        if (prepFinal.submitted) {
          await applyRegDone(prepFinal);
          return;
        }
        if (!prepFinal.prepareId || !prepFinal.messageToSign) {
          throw new Error(
            t("Could not prepare Lighter registration challenge"),
          );
        }
        const { signature: l1Sig } = await signPersonalMessageWithBrowserWallet(
          {
            expectedAddress: acct.mainAddress,
            message: prepFinal.messageToSign,
            provider: picked.provider,
            providerName: picked.name,
          },
        );
        const done = await registerLighterAccountKey(core, acct.id, {
          prepareId: prepFinal.prepareId,
          l1Sig,
        });
        await applyRegDone(done);
      };
      if (runWithStepUp) {
        await runWithStepUp("lighter-sign", acct.id, runBrowser);
      } else {
        await runBrowser();
      }
    };
    try {
      const hasLocal = await hasMatchingLocalEvmWallet(acct.mainAddress);
      const browserProviders = await discoverBrowserEvmProviders();
      if (!hasLocal) {
        if (browserProviders.length > 0) {
          await signWithBrowser(browserProviders);
          return;
        }
        await openDesktopBrowserSignModal(acct, "lighter-register");
        return;
      }
      const runLocal = async (tok?: string) => {
        const done = await registerLighterAccountKey(
          core,
          acct.id,
          { useLocalWallet: true },
          tok,
        );
        await applyRegDone(done);
      };
      try {
        if (runWithStepUp) {
          await runWithStepUp("lighter-sign", acct.id, runLocal);
        } else {
          await runLocal();
        }
      } catch (localErr) {
        const msg = localErr instanceof Error ? localErr.message : "";
        if (
          msg.toLowerCase().includes("no custody v2 evm") ||
          msg.toLowerCase().includes("matching")
        ) {
          if (browserProviders.length > 0) {
            await signWithBrowser();
          } else {
            await openDesktopBrowserSignModal(acct, "lighter-register");
          }
        } else {
          throw localErr;
        }
      }
    } catch (err) {
      if (err instanceof NoBrowserWalletError) {
        await openDesktopBrowserSignModal(acct, "lighter-register");
      } else {
        setError(
          extractWalletErrorMessage(
            err,
            t("Could not register Lighter API key"),
          ),
        );
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleChangeLighterTier(
    acct: VenueAccountPublic,
    tier: "plus" | "advanced",
  ) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await changeLighterAccountTier(core, acct.id, tier);
      onChanged(accounts.map((a) => (a.id === acct.id ? res.account : a)));
      setNotice(
        res.message ||
          `${t("Account tier")}: ${tier === "advanced" ? "Advanced" : "Plus"}`,
      );
    } catch (err) {
      setError(
        extractWalletErrorMessage(err, t("Could not switch Lighter tier")),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleApproveLighterIntegrator(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    const applyApproveDone = (
      done: Awaited<ReturnType<typeof approveLighterIntegrator>>,
    ) => {
      onChanged(accounts.map((a) => (a.id === acct.id ? done.account : a)));
      setNotice(done.message || t("Lighter integrator approved"));
    };
    const signWithBrowser = async (
      browserProviders?: DiscoveredEvmProvider[],
    ) => {
      const picked = await resolveBrowserProvider(
        acct.mainAddress,
        browserProviders,
      );
      if (!picked) throw new NoBrowserWalletError();
      const runBrowser = async (tok?: string) => {
        const prepFinal = await approveLighterIntegrator(
          core,
          acct.id,
          { useLocalWallet: false },
          tok,
        );
        if (prepFinal.submitted) {
          applyApproveDone(prepFinal);
          return;
        }
        if (!prepFinal.prepareId || !prepFinal.messageToSign) {
          throw new Error(t("Could not prepare Lighter integrator challenge"));
        }
        const { signature: l1Sig } = await signPersonalMessageWithBrowserWallet(
          {
            expectedAddress: acct.mainAddress,
            message: prepFinal.messageToSign,
            provider: picked.provider,
            providerName: picked.name,
          },
        );
        const done = await approveLighterIntegrator(core, acct.id, {
          prepareId: prepFinal.prepareId,
          l1Sig,
        });
        applyApproveDone(done);
      };
      if (runWithStepUp) {
        await runWithStepUp("lighter-sign", acct.id, runBrowser);
      } else {
        await runBrowser();
      }
    };
    try {
      const hasLocal = await hasMatchingLocalEvmWallet(acct.mainAddress);
      const browserProviders = await discoverBrowserEvmProviders();
      if (!hasLocal) {
        if (browserProviders.length > 0) {
          await signWithBrowser(browserProviders);
          return;
        }
        await openDesktopBrowserSignModal(acct, "lighter-integrator");
        return;
      }
      const runLocal = async (tok?: string) => {
        const done = await approveLighterIntegrator(
          core,
          acct.id,
          { useLocalWallet: true },
          tok,
        );
        applyApproveDone(done);
      };
      try {
        if (runWithStepUp) {
          await runWithStepUp("lighter-sign", acct.id, runLocal);
        } else {
          await runLocal();
        }
      } catch (localErr) {
        const msg = localErr instanceof Error ? localErr.message : "";
        if (
          msg.toLowerCase().includes("no custody v2 evm") ||
          msg.toLowerCase().includes("matching")
        ) {
          if (browserProviders.length > 0) {
            await signWithBrowser();
          } else {
            await openDesktopBrowserSignModal(acct, "lighter-integrator");
          }
        } else {
          throw localErr;
        }
      }
    } catch (err) {
      if (err instanceof NoBrowserWalletError) {
        await openDesktopBrowserSignModal(acct, "lighter-integrator");
      } else {
        setError(
          extractWalletErrorMessage(
            err,
            t("Could not approve Lighter integrator"),
          ),
        );
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleRefreshAll() {
    setBusy(true);
    setError("");
    try {
      const updated = [...accounts];
      for (const acct of hlAccounts) {
        try {
          const res = await fetchVenueAccountBalance(core, acct.id);
          const idx = updated.findIndex((a) => a.id === acct.id);
          if (idx >= 0) updated[idx] = res.account;
        } catch {
          // continue refreshing remaining wallets
        }
      }
      onChanged(updated);
      if (selected) {
        await loadAccountAnalytics(selected, true);
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleRefreshAccount(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await fetchVenueAccountBalance(core, acct.id);
      onChanged(accounts.map((a) => (a.id === acct.id ? res.account : a)));
      await loadAccountAnalytics(res.account, true);
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("Could not refresh venue balance"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleTestConnection(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await testVenueAccountConnection(core, acct.id);
      onChanged(accounts.map((a) => (a.id === acct.id ? res.account : a)));
      if (isLighterAccount(res.account)) {
        void loadLighterNonce(res.account);
      }
      if (res.probe.ok) {
        setNotice(res.probe.message || t("Connection verified"));
      } else {
        setError(res.probe.message || t("Connection test failed"));
      }
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("Could not test venue connection"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleSavePolicy() {
    if (!selected) return;
    setBusy(true);
    setError("");
    setNotice("");
    const nextPolicy = {
      ...selected.policy,
      approvalMode: (selected.withdrawalsEnabled
        ? "manual_review"
        : "bounded_auto") as "manual_review" | "bounded_auto",
      maxOrderUsd: Math.max(1, Number(draftMaxOrder) || 500),
      maxDailyVolumeUsd: Math.max(1, Number(draftMaxDailyVol) || 2500),
      maxDailyLossUsd: Math.max(1, Number(draftMaxDailyLoss) || 1000),
      maxLeverage: Math.max(1, Math.min(50, Number(draftMaxLev) || 5)),
      allowTasks: draftAllowTasks,
      allowAgents: draftAllowAgents,
    };
    const run = async (stepUpToken?: string) => {
      const res = await updateVenueAccountPolicy(
        core,
        selected.id,
        nextPolicy,
        undefined,
        stepUpToken,
      );
      onChanged(accounts.map((a) => (a.id === selected.id ? res.account : a)));
      setNotice(t("Limits saved"));
    };
    try {
      if (runWithStepUp && selected.custodyV2Managed) {
        await runWithStepUp(keyStepUpAction(selected), selected.id, run);
      } else {
        await run();
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not update policy"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleFreeze(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    const nextPolicy = {
      ...acct.policy,
      frozen: !acct.policy.frozen,
    };
    const run = async (stepUpToken?: string) => {
      const res = await updateVenueAccountPolicy(
        core,
        acct.id,
        nextPolicy,
        undefined,
        stepUpToken,
      );
      onChanged(accounts.map((a) => (a.id === acct.id ? res.account : a)));
      setNotice(
        res.account.policy.frozen ? t("Wallet frozen") : t("Wallet unfrozen"),
      );
    };
    try {
      if (runWithStepUp && acct.custodyV2Managed) {
        await runWithStepUp(keyStepUpAction(acct), acct.id, run);
      } else {
        await run();
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not update policy"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleCancelOrder(orderId: string, symbol: string) {
    if (!selected) return;
    setBusy(true);
    setError("");
    try {
      const signAction = isLighterAccount(selected)
        ? "lighter-sign"
        : "hyperliquid-sign";
      if (runWithStepUp && selected.custodyV2Managed) {
        await runWithStepUp(signAction, selected.id, async (tok) => {
          await cancelVenueAccountOrder(
            core,
            selected.id,
            orderId,
            symbol,
            tok,
          );
        });
      } else {
        await cancelVenueAccountOrder(core, selected.id, orderId, symbol);
      }
      setNotice(`${t("Order cancelled")} · ${symbol}`);
      if (isLighterAccount(selected)) {
        await loadLighterLivePositionsAndOrders(selected);
      } else {
        await loadAccountAnalytics(selected, true);
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not cancel order"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleApproveBuilderFee(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const hasLocal = await hasMatchingLocalEvmWallet(acct.mainAddress);
      const browserProviders = await discoverBrowserEvmProviders();

      if (!hasLocal && browserProviders.length > 0 && acct.mainAddress) {
        const picked = await resolveBrowserProvider(
          acct.mainAddress,
          browserProviders,
        );
        if (!picked) throw new NoBrowserWalletError();
        const prep = await approveVenueBuilderFee(core, acct.id, {});
        if (prep.typedData && prep.nonce) {
          const { r, s, v } = await signEip712WithBrowserWallet({
            expectedAddress: acct.mainAddress,
            network: acct.network,
            typedData: prep.typedData,
            provider: picked.provider,
            providerName: picked.name,
          });
          const sub = await approveVenueBuilderFee(core, acct.id, {
            nonce: prep.nonce,
            r,
            s,
            v,
          });
          onChanged(accounts.map((a) => (a.id === acct.id ? sub.account : a)));
          if (sub.message) setNotice(sub.message);
          return;
        }
      }
      if (hasLocal) {
        let localRes: Awaited<
          ReturnType<typeof approveVenueBuilderFee>
        > | null = null;
        if (runWithStepUp) {
          const ran = await runWithStepUp("evm-sign", acct.id, async (tok) => {
            localRes = await approveVenueBuilderFee(
              core,
              acct.id,
              { useLocalWallet: true },
              tok,
            );
          });
          if (!ran) return;
        } else {
          localRes = await approveVenueBuilderFee(core, acct.id, {
            useLocalWallet: true,
          });
        }
        if (localRes) {
          onChanged(
            accounts.map((a) => (a.id === acct.id ? localRes!.account : a)),
          );
          if (localRes.message) setNotice(localRes.message);
          return;
        }
      }
      // Verify on-chain first; if still unapproved and no local/browser wallet is available, hand off to Desktop browser sign modal.
      const res = await approveVenueBuilderFee(core, acct.id, {
        verifyOnchainOnly: true,
      });
      onChanged(accounts.map((a) => (a.id === acct.id ? res.account : a)));
      if (res.approved) {
        if (res.message) setNotice(res.message);
        return;
      }
      if (!hasLocal && browserProviders.length === 0 && acct.mainAddress) {
        await openDesktopBrowserSignModal(acct, "approve-builder");
        return;
      }
      if (res.message) setNotice(res.message);
    } catch (err) {
      if (err instanceof NoBrowserWalletError) {
        await openDesktopBrowserSignModal(acct, "approve-builder");
      } else {
        setError(
          extractWalletErrorMessage(err, t("Could not verify builder fee")),
        );
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleApproveAgent(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    const markApproved = (agentName?: string) => {
      onChanged(
        accounts.map((a) =>
          a.id === acct.id ? { ...a, agentApproved: true } : a,
        ),
      );
      setNotice(
        `${t("Agent approved on Hyperliquid")}: ${agentName || acct.name}`,
      );
    };
    const signApproveWithBrowserWallet = async (
      browserProviders?: DiscoveredEvmProvider[],
    ) => {
      const picked = await resolveBrowserProvider(
        acct.mainAddress,
        browserProviders,
      );
      if (!picked) throw new NoBrowserWalletError();
      const prep = await executeHyperliquidApproveAgent(core, acct.id, {
        agentAddress: acct.agentAddress,
        agentName: acct.name,
        useLocalWallet: false,
      });
      if (prep.submitted) {
        markApproved(prep.agentName);
        return;
      }
      if (!acct.mainAddress || !prep.typedData) {
        throw new Error(
          t("Could not prepare Hyperliquid ApproveAgent payload"),
        );
      }
      const { r, s, v } = await signEip712WithBrowserWallet({
        expectedAddress: acct.mainAddress,
        network: acct.network,
        typedData: prep.typedData,
        provider: picked.provider,
        providerName: picked.name,
      });
      const sub = await executeHyperliquidApproveAgent(core, acct.id, {
        agentAddress: prep.agentAddress || acct.agentAddress,
        agentName: prep.agentName || acct.name,
        nonce: prep.nonce,
        r,
        s,
        v,
      });
      if (sub.submitted) {
        markApproved(sub.agentName);
      }
    };
    try {
      const hasLocal = await hasMatchingLocalEvmWallet(acct.mainAddress);
      const browserProviders = await discoverBrowserEvmProviders();
      if (!hasLocal) {
        if (browserProviders.length > 0) {
          await signApproveWithBrowserWallet(browserProviders);
          return;
        }
        await openDesktopBrowserSignModal(acct, "approve-agent");
        return;
      }
      const runLocal = async (stepUpToken?: string) => {
        const res = await executeHyperliquidApproveAgent(
          core,
          acct.id,
          {
            agentAddress: acct.agentAddress,
            agentName: acct.name,
            useLocalWallet: true,
          },
          stepUpToken,
        );
        if (res.submitted) {
          markApproved(res.agentName);
        }
      };
      try {
        if (runWithStepUp) {
          await runWithStepUp("evm-sign", acct.id, runLocal);
        } else {
          await runLocal();
        }
      } catch (localErr) {
        const msg = localErr instanceof Error ? localErr.message : "";
        if (
          msg.toLowerCase().includes("no custody v2 evm wallet") ||
          msg.toLowerCase().includes("custody")
        ) {
          if (browserProviders.length > 0) {
            await signApproveWithBrowserWallet();
          } else {
            await openDesktopBrowserSignModal(acct, "approve-agent");
          }
        } else {
          throw localErr;
        }
      }
    } catch (err) {
      if (err instanceof NoBrowserWalletError) {
        await openDesktopBrowserSignModal(acct, "approve-agent");
      } else {
        setError(extractWalletErrorMessage(err, t("Approve Agent failed")));
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleLoadSubAccounts(acct: VenueAccountPublic) {
    try {
      const res = await fetchVenueAccountSubAccounts(core, acct.id);
      setSubAccounts(res.subaccounts ?? []);
    } catch {
      setSubAccounts([]);
    }
  }

  async function handleDelete(id: string) {
    setBusy(true);
    setError("");
    const targetAcct = accounts.find((a) => a.id === id);
    const runDelete = async (tok?: string) => {
      await deleteVenueAccount(core, id, tok);
      onChanged(accounts.filter((a) => a.id !== id));
      setConfirmRemove(false);
      setSelectedId("");
      setNotice(t("Wallet removed"));
    };
    try {
      if (runWithStepUp) {
        await runWithStepUp(keyStepUpAction(targetAcct), id, runDelete);
      } else {
        await runDelete();
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not remove account"),
      );
    } finally {
      setBusy(false);
    }
  }

  const holdings = useMemo(
    () => portfolioHoldings(hlAccounts, [], {}),
    [hlAccounts],
  );
  const totalEquityUsd = holdings.live;
  const totalAvailUsd = holdings.accounts.reduce(
    (acc, a) => acc + (a.withdrawableUsd ?? NaN),
    0,
  );
  const totalPositionsCount = holdings.accounts.reduce(
    (acc, a) => acc + (a.openPositions ?? 0),
    0,
  );

  const curAnalytics = selected ? detailCache[selected.id] : undefined;
  const positions = curAnalytics?.positions ?? [];
  const orders = curAnalytics?.orders ?? [];
  const fills = curAnalytics?.fills ?? [];
  const funding = curAnalytics?.funding ?? [];
  const periods = curAnalytics?.periods ?? [];

  const equity = selected?.accountValueUsd || 0;
  const avail = Math.min(equity, Math.max(0, selected?.withdrawableUsd || 0));
  const marginUsed = Math.max(0, equity - avail);
  const totalUpnl = positions.reduce(
    (acc, pos) => acc + (pos.unrealizedPnl || 0),
    0,
  );
  const totalNotional = positions.reduce(
    (acc, pos) =>
      acc +
      Math.abs((pos.quantity || 0) * (pos.markPrice || pos.entryPrice || 0)),
    0,
  );

  const activePeriod = useMemo(() => {
    const match = periods.find((p) => p.period === portfolioWindow);
    return match ?? periods[0] ?? null;
  }, [periods, portfolioWindow]);

  const pnlStats = useMemo(() => {
    let realizedPnl = 0;
    let totalFees = 0;
    let wins = 0;
    let closedTrades = 0;
    for (const f of fills) {
      const pnl = Number(f.closedPnl || "0") || 0;
      const fee = Number(f.fee || "0") || 0;
      totalFees += Math.abs(fee);
      if (pnl !== 0) {
        closedTrades++;
        if (pnl > 0) wins++;
        realizedPnl += pnl;
      }
    }
    const netFunding = funding.reduce(
      (acc, f) => acc + (Number(f.usdc || "0") || 0),
      0,
    );
    return {
      realizedPnl,
      totalFees,
      netFunding,
      winRate: closedTrades > 0 ? Math.round((wins / closedTrades) * 100) : 0,
    };
  }, [fills, funding]);

  const chartSeries = useMemo(() => {
    const pts = activePeriod?.accountValueHistory ?? [];
    if (pts.length < 2) return null;
    const minY = Math.min(...pts.map((p) => p.value));
    const maxY = Math.max(...pts.map((p) => p.value));
    const span = maxY - minY || 1;
    const w = 560;
    const h = 136;
    const padY = 12;
    const coords = pts.map((p, idx) => {
      const x = (idx / (pts.length - 1)) * w;
      const y = padY + (1 - (p.value - minY) / span) * (h - padY * 2);
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    });
    const lastVal = pts[pts.length - 1].value;
    const firstVal = pts[0].value;
    return {
      line: coords.join(" "),
      area: `0,${h} ${coords.join(" ")} ${w},${h}`,
      positive: lastVal >= firstVal,
      delta: lastVal - firstVal,
      firstVal,
      lastVal,
    };
  }, [activePeriod]);

  const selectedMainnetLive = Boolean(
    selected &&
    selected.network === "mainnet" &&
    !mainnetLive?.mainnetLiveForbidden &&
    mainnetLive?.mainnetLiveEnabled &&
    selected.policy.liveTradingEnabled === true,
  );

  const inspectorElement = selected ? (
    <div className="wt-wtab-stack">
      {selected.network === "mainnet" && (
        <section
          className="wt-wcard"
          aria-label={t("Live Trading")}
          data-testid="venue-live-trading-card"
        >
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <Zap size={15} aria-hidden="true" />
              <h3>{t("Live Trading")}</h3>
            </div>
            <span
              className={`f-pill ${selectedMainnetLive ? "is-ok" : ""}`}
              data-testid="venue-live-trading-pill"
            >
              {mainnetLive?.mainnetLiveForbidden
                ? t("Locked by CLI")
                : selectedMainnetLive
                  ? t("Live")
                  : t("Locked")}
            </span>
          </div>
          {!mainnetLive?.mainnetLiveForbidden && (
            <button
              type="button"
              className={selectedMainnetLive ? "wt-btn-soft" : "wt-btn-rose-sm"}
              disabled={busy}
              data-testid="venue-live-trading-toggle-btn"
              onClick={() =>
                void handleToggleAccountLiveTrading(
                  selected,
                  !selectedMainnetLive,
                )
              }
            >
              {selectedMainnetLive ? t("Pause Live") : t("Enable Live")}
            </button>
          )}
        </section>
      )}
      <section className="wt-wcard" aria-label={t("Spending limits")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <ShieldCheck size={15} aria-hidden="true" />
            <h3>{t("Approval & Limits")}</h3>
          </div>
          {selected.withdrawalsEnabled ? (
            <span className="f-pill f-mono">{t("Manual")}</span>
          ) : (
            <span
              className="wt-exec-badge"
              aria-label={t("Automatic (Policy-Capped)")}
              data-tooltip={`${t("Execution")}: ${t("Automatic (Policy-Capped)")}`}
              data-tooltip-align="right"
            >
              <Zap size={13} aria-hidden="true" />
            </span>
          )}
        </div>

        <div className="wt-form-stack">
          <div className="wt-policy-grid">
            <label className="wt-field">
              <span>{t("Max order (USD)")}</span>
              <input
                type="number"
                min="1"
                value={draftMaxOrder}
                onChange={(e) => setDraftMaxOrder(e.target.value)}
              />
            </label>
            <label className="wt-field">
              <span>{t("Max daily volume (USD)")}</span>
              <input
                type="number"
                min="1"
                value={draftMaxDailyVol}
                onChange={(e) => setDraftMaxDailyVol(e.target.value)}
              />
            </label>
            <label className="wt-field">
              <span>{t("Daily loss limit (USD)")}</span>
              <input
                type="number"
                min="1"
                value={draftMaxDailyLoss}
                onChange={(e) => setDraftMaxDailyLoss(e.target.value)}
              />
            </label>
            <label className="wt-field">
              <span>{t("Max leverage")}</span>
              <input
                type="number"
                min="1"
                max="50"
                value={draftMaxLev}
                onChange={(e) => setDraftMaxLev(e.target.value)}
              />
            </label>
          </div>

          <div className="wt-toggle-list">
            <label className="wt-toggle-row">
              <span>{t("Allow automated tasks")}</span>
              <input
                type="checkbox"
                checked={draftAllowTasks}
                onChange={(e) => setDraftAllowTasks(e.target.checked)}
              />
            </label>
            <label className="wt-toggle-row">
              <span>{t("Allow AI & Bots automation")}</span>
              <input
                type="checkbox"
                checked={draftAllowAgents}
                onChange={(e) => setDraftAllowAgents(e.target.checked)}
              />
            </label>
          </div>

          <div className="wt-wcard-foot">
            <span />
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={busy}
              onClick={() => void handleSavePolicy()}
            >
              {t("Save limits")}
            </button>
          </div>
        </div>
      </section>

      {!isLighterAccount(selected) &&
        selected.network === "mainnet" &&
        selected.builderAddress && (
          <section className="wt-wcard" aria-label={t("Builder fee")}>
            <div className="wt-wcard-head">
              <div className="wt-wcard-title">
                <ShieldCheck size={15} aria-hidden="true" />
                <h3>{t("Builder fee")}</h3>
              </div>
              <span
                className={`f-pill ${selected.builderFeeApproved ? "is-ok" : "is-warn"}`}
              >
                {selected.builderFeeApproved
                  ? `${selected.builderFeeRatePct || "0.03%"} ✓`
                  : t("Not verified")}
              </span>
            </div>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              title={t("Covers native Perps, Spot & all HIP-3 (xyz) markets")}
              onClick={() => void handleApproveBuilderFee(selected)}
            >
              {selected.builderFeeApproved
                ? `${t("Builder fee")} (${selected.builderFeeRatePct || "0.03%"})`
                : `${t("Approve builder fee")} (${selected.builderFeeRatePct || "0.03%"})`}
            </button>
          </section>
        )}

      {isLighterAccount(selected) &&
        (selected.integratorAccountIndex ?? 0) > 0 && (
          <section className="wt-wcard" aria-label={t("Integrator fee")}>
            <div className="wt-wcard-head">
              <div className="wt-wcard-title">
                <ShieldCheck size={15} aria-hidden="true" />
                <h3>{t("Integrator fee")}</h3>
              </div>
              <span
                className={`f-pill ${selected.integratorFeeApproved && isLighterIntegratorTierEligible(selected.lighterUserTier) ? "is-ok" : "is-warn"}`}
              >
                {selected.integratorFeeApproved &&
                isLighterIntegratorTierEligible(selected.lighterUserTier)
                  ? `${selected.integratorFeeRatePct || "0.03%"} / ${selected.integratorMakerFeeRatePct || "0.01%"} ✓`
                  : !isLighterIntegratorTierEligible(selected.lighterUserTier)
                    ? t("Lighter Plus tier required")
                    : t("Not verified")}
              </span>
            </div>
            <div className="wt-wmeta-note f-mono">
              {`#${selected.integratorAccountIndex} · ${t("Taker")} ${selected.integratorFeeRatePct || "0.03%"} · ${t("Maker")} ${selected.integratorMakerFeeRatePct || "0.01%"}`}
            </div>
            {selected.network === "mainnet" &&
              selected.lighterKeyRegistered &&
              !isLighterIntegratorTierEligible(selected.lighterUserTier) && (
                <button
                  type="button"
                  className="wt-btn-rose-sm"
                  data-testid="lighter-card-switch-plus-btn"
                  disabled={busy}
                  title={t(
                    "Lighter Plus tier (0.004% maker / 0.01% taker, 4,000 tx/min) is required for Fased integrator fees",
                  )}
                  onClick={() => void handleChangeLighterTier(selected, "plus")}
                >
                  {t("Switch to Plus")}
                </button>
              )}
            <button
              type="button"
              className={
                isLighterIntegratorTierEligible(selected.lighterUserTier) &&
                !selected.integratorFeeApproved
                  ? "wt-btn-rose-sm"
                  : "wt-btn-soft"
              }
              disabled={busy}
              onClick={() => void handleApproveLighterIntegrator(selected)}
            >
              {selected.integratorFeeApproved
                ? `${t("Integrator fee")} (${selected.integratorFeeRatePct || "0.03%"} / ${selected.integratorMakerFeeRatePct || "0.01%"})`
                : `${t("Approve Integrator")} (${selected.integratorFeeRatePct || "0.03%"} / ${selected.integratorMakerFeeRatePct || "0.01%"})`}
            </button>
          </section>
        )}

      <section className="wt-wcard" aria-label={t("Wallet Safety")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <LockKeyhole size={15} aria-hidden="true" />
            <h3>{t("Security & Lifecycle")}</h3>
          </div>
        </div>
        <div className="wt-wsafety-actions">
          <button
            type="button"
            className="wt-btn-soft"
            title={t("Test connection")}
            disabled={busy}
            onClick={() => void handleTestConnection(selected)}
          >
            <Activity size={13} aria-hidden="true" />
            <span>{t("Test")}</span>
          </button>
          <button
            type="button"
            className="wt-btn-soft"
            title={
              selected.policy.frozen ? t("Unfreeze wallet") : t("Freeze wallet")
            }
            disabled={busy}
            onClick={() => void handleToggleFreeze(selected)}
          >
            <LockKeyhole size={13} aria-hidden="true" />
            <span>{t(selected.policy.frozen ? "Unfreeze" : "Freeze")}</span>
          </button>
          {!confirmRemove ? (
            <button
              type="button"
              className="wt-btn-soft is-danger"
              title={t("Remove wallet")}
              disabled={busy}
              onClick={() => setConfirmRemove(true)}
            >
              <Trash2 size={13} aria-hidden="true" />
              <span>{t("Remove")}</span>
            </button>
          ) : (
            <div className="wt-wconfirm-inline">
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy}
                onClick={() => void handleDelete(selected.id)}
              >
                {t("Confirm remove")}
              </button>
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                onClick={() => setConfirmRemove(false)}
              >
                {t("Cancel")}
              </button>
            </div>
          )}
        </div>
      </section>
    </div>
  ) : null;

  return (
    <>
      <div
        className={`wt-wlayout${selected && isWideDesktop ? " is-3col" : ""} wt-venue-panel`}
      >
        <aside className="wt-wsiderail" aria-label={t("API Wallets")}>
          <div className="wt-wsiderail-head">
            <h2>{t("API Wallets")}</h2>
            <div className="wt-wsiderail-tools">
              <div className="wt-help-anchor">
                <button
                  type="button"
                  className="f-icon-btn"
                  aria-label={t("API wallet setup guide")}
                  aria-expanded={helpOpen}
                  data-tooltip={t("API wallet setup guide")}
                  onClick={() => setHelpOpen((v) => !v)}
                >
                  <CircleHelp size={13} aria-hidden="true" />
                </button>
                {helpOpen && (
                  <div className="wt-help-popover" role="dialog">
                    <strong>{t("Trade-only Exchange API Keys")}</strong>
                    <span>
                      {t(
                        "Connect non-custodial agent or API wallets (Hyperliquid and supported venues) with trading permissions only — withdrawals remain disabled on-exchange.",
                      )}
                    </span>
                    <a
                      href="https://docs.fased.ai/guide/api-wallets"
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      {t("Open API Wallet Docs")}
                    </a>
                  </div>
                )}
              </div>
              <button
                type="button"
                className="f-icon-btn"
                data-tooltip={t("Refresh balances")}
                aria-label={t("Refresh balances")}
                disabled={busy || hlAccounts.length === 0}
                onClick={() => void handleRefreshAll()}
              >
                <RefreshCw size={13} aria-hidden="true" />
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy}
                onClick={() => openAddModal("hyperliquid")}
              >
                <Plus size={13} aria-hidden="true" />
                <span>{t("New")}</span>
              </button>
            </div>
          </div>

          {hlAccounts.length === 0 ? (
            <div className="wt-wlist-empty">
              <span>{t("No API wallets yet")}</span>
            </div>
          ) : (
            <div className="wt-wlist">
              {hlAccounts.length > 1 && (
                <button
                  type="button"
                  className={`wt-wrow wt-wrow-all${viewingAll ? " is-selected" : ""}`}
                  onClick={() => setSelectedId(ALL_HL_ID)}
                >
                  <div className="wt-wrow-top">
                    <span className="wt-wrow-name">
                      <Layers size={13} aria-hidden="true" />
                      <span>{t("All API Wallets")}</span>
                      <span className="f-pill f-mono">{hlAccounts.length}</span>
                    </span>
                    <strong className="wt-wrow-bal f-mono">
                      {t("Live") +
                        " " +
                        (totalEquityUsd === undefined
                          ? "—"
                          : formatUsdValue(totalEquityUsd))}
                    </strong>
                  </div>
                </button>
              )}

              {hlAccounts.map((acct) => {
                const isSel = selected?.id === acct.id;
                const isLtr = isLighterAccount(acct);
                const statusTone = acct.policy.frozen
                  ? "danger"
                  : acct.lastTestedAt && !acct.lastConnectionOk
                    ? "danger"
                    : "ok";
                return (
                  <button
                    key={acct.id}
                    type="button"
                    className={`wt-wrow${isSel ? " is-selected" : ""}`}
                    onClick={() => setSelectedId(acct.id)}
                  >
                    <div className="wt-wrow-top">
                      <span className="wt-wrow-name">
                        <span
                          className={`wt-dot is-${statusTone}`}
                          aria-hidden="true"
                        />
                        <span className="wt-wrow-name-label">{acct.name}</span>
                        <span className="f-pill f-mono">
                          {isLtr ? "LTR" : "HL"}
                        </span>
                      </span>
                      <span className="wt-wrow-right f-mono">
                        {formatUsdValue(acct.accountValueUsd || 0) || "$0.00"}
                      </span>
                    </div>
                    <div className="wt-wrow-bot">
                      <span className="f-mono wt-wmeta-note">
                        {isLtr
                          ? `#${acct.lighterAccountIndex || "—"} · Key #${acct.lighterApiKeyIndex ?? 3}`
                          : acct.mainAddress
                            ? shortAddress(acct.mainAddress, 6, 4)
                            : t("Hyperliquid")}
                      </span>
                      <span className="wt-wmeta-note f-mono">
                        {isLtr
                          ? acct.lighterKeyRegistered
                            ? t("Registered")
                            : t("Unregistered")
                          : `${acct.openPositions ?? 0} pos · ${acct.openOrders ?? 0} ord`}
                      </span>
                    </div>
                  </button>
                );
              })}
            </div>
          )}
        </aside>

        {hlAccounts.length === 0 ? (
          <section className="wt-wmain" aria-label={t("API Wallets")}>
            <div className="wt-wpanel wt-wempty-hero">
              <BarChart3 size={28} aria-hidden="true" />
              <h2>{t("Connect API Wallet")}</h2>
              <div className="wt-wempty-actions">
                <button
                  type="button"
                  className="wt-btn-rose-sm"
                  onClick={() => openAddModal("hyperliquid")}
                >
                  <Plus size={14} aria-hidden="true" />
                  <span>{t("Hyperliquid API")}</span>
                </button>
                <button
                  type="button"
                  className="wt-btn-soft"
                  data-testid="api-connect-lighter-btn"
                  onClick={() => openAddModal("lighter")}
                >
                  <Plus size={14} aria-hidden="true" />
                  <span>{t("Lighter API")}</span>
                </button>
              </div>
            </div>
          </section>
        ) : viewingAll || !selected ? (
          <section className="wt-wmain" aria-label={t("All API Wallets")}>
            <div className="wt-wpanel wt-whero">
              <div className="wt-whero-top">
                <div className="wt-whero-id">
                  <h2>{t("All API Wallets")}</h2>
                  <span className="f-pill f-mono">{hlAccounts.length}</span>
                </div>
                <div className="wt-whero-actions">
                  <button
                    type="button"
                    className="wt-btn-rose-sm"
                    onClick={() => openAddModal("hyperliquid")}
                  >
                    <Plus size={13} aria-hidden="true" />
                    <span>{t("Hyperliquid API")}</span>
                  </button>
                  <button
                    type="button"
                    className="wt-btn-soft"
                    data-testid="api-connect-lighter-btn"
                    onClick={() => openAddModal("lighter")}
                  >
                    <Plus size={13} aria-hidden="true" />
                    <span>{t("Lighter API")}</span>
                  </button>
                </div>
              </div>
              <div className="wt-wkpibar">
                <div className="wt-wkpi">
                  <span>{t("Total Equity")}</span>
                  <strong className="f-mono">
                    {t("Live") +
                      " " +
                      (totalEquityUsd === undefined
                        ? "—"
                        : formatUsdValue(totalEquityUsd))}
                  </strong>
                </div>
                <div className="wt-wkpi">
                  <span>{t("Live withdrawable")}</span>
                  <strong className="f-mono">
                    {holdings.hasLive && Number.isFinite(totalAvailUsd)
                      ? formatUsdValue(totalAvailUsd)
                      : "—"}
                  </strong>
                </div>
                <div className="wt-wkpi">
                  <span>{t("Live open positions")}</span>
                  <strong className="f-mono">{totalPositionsCount}</strong>
                </div>
                <div className="wt-wkpi">
                  <span>{t("Accounts")}</span>
                  <strong className="f-mono">{hlAccounts.length}</strong>
                </div>
              </div>
              {totalEquityUsd !== undefined &&
                totalEquityUsd > 0 &&
                holdings.accounts.every(
                  (a) => (a.accountValueUsd ?? 0) >= 0,
                ) && (
                  <WalletDonutChart
                    slices={holdings.accounts
                      .filter((a) => (a.accountValueUsd || 0) > 0)
                      .slice(0, 5)
                      .map((a, idx) => ({
                        label: a.name,
                        pct: ((a.accountValueUsd || 0) / totalEquityUsd) * 100,
                        display: formatUsdValue(a.accountValueUsd || 0),
                        color: DONUT_PALETTE[idx % DONUT_PALETTE.length],
                      }))}
                    centerTop={formatUsdValue(totalEquityUsd)}
                    centerSub={t("Mainnet")}
                  />
                )}
              <div className="wt-hairline-table">
                {hlAccounts.map((acct) => (
                  <div key={acct.id} className="wt-hairline-row wt-tok-row">
                    <div className="wt-tok-left">
                      <span
                        className={`wt-dot is-${acct.policy.frozen ? "danger" : "ok"}`}
                      />
                      <div className="wt-tok-meta">
                        <strong>{acct.name}</strong>
                        <span className="wt-wmeta-note f-mono">
                          {acct.mainAddress
                            ? shortAddress(acct.mainAddress, 8, 6)
                            : acct.network}
                        </span>
                      </div>
                    </div>
                    <div className="wt-tok-right">
                      <strong className="f-mono">
                        {formatUsdValue(acct.accountValueUsd || 0) || "$0.00"}
                      </strong>
                      <button
                        type="button"
                        className="wt-btn-soft"
                        onClick={() => setSelectedId(acct.id)}
                      >
                        {t("Open")}
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          </section>
        ) : isLighterAccount(selected) ? (
          <>
            <section className="wt-wmain" aria-label={selected.name}>
              {(() => {
                const ltrNonceEntry = lighterNonceCache[selected.id];
                const ltrNonce = ltrNonceEntry?.status;
                const keyRegistered = Boolean(
                  ltrNonce?.registeredOnchain ?? selected.lighterKeyRegistered,
                );
                const nextNonceVal =
                  ltrNonce?.nextNonce ?? selected.lighterNextNonce ?? 0;
                const apiKeyList = ltrNonce?.apiKeys ?? [];
                const keyIdx = selected.lighterApiKeyIndex ?? 3;
                return (
                  <>
                    <div className="wt-wpanel wt-whero">
                      <div className="wt-whero-top">
                        <div className="wt-whero-id">
                          {editingName ? (
                            <div className="wt-rename-inline">
                              <input
                                className="wt-rename-input"
                                data-testid="api-wallet-rename-input"
                                aria-label={t("Wallet name")}
                                value={nameDraft}
                                disabled={renaming}
                                autoFocus
                                maxLength={64}
                                onChange={(e) => setNameDraft(e.target.value)}
                                onKeyDown={(e) => {
                                  if (e.key === "Enter") {
                                    e.preventDefault();
                                    void handleSaveRename();
                                  } else if (e.key === "Escape") {
                                    setNameDraft(selected.name);
                                    setEditingName(false);
                                  }
                                }}
                              />
                              <button
                                type="button"
                                className="f-icon-btn"
                                data-testid="api-wallet-rename-save"
                                aria-label={t("Save name")}
                                data-tooltip={t("Save")}
                                disabled={renaming || !nameDraft.trim()}
                                onClick={() => void handleSaveRename()}
                              >
                                <Check size={13} aria-hidden="true" />
                              </button>
                              <button
                                type="button"
                                className="f-icon-btn"
                                aria-label={t("Cancel")}
                                data-tooltip={t("Cancel")}
                                disabled={renaming}
                                onClick={() => {
                                  setNameDraft(selected.name);
                                  setEditingName(false);
                                }}
                              >
                                <X size={13} aria-hidden="true" />
                              </button>
                            </div>
                          ) : (
                            <>
                              <h2>{selected.name}</h2>
                              <button
                                type="button"
                                className="f-icon-btn"
                                data-testid="api-wallet-rename-btn"
                                aria-label={t("Rename wallet")}
                                data-tooltip={t("Rename wallet")}
                                disabled={busy}
                                onClick={() => {
                                  setNameDraft(selected.name);
                                  setEditingName(true);
                                }}
                              >
                                <Pencil size={12} aria-hidden="true" />
                              </button>
                            </>
                          )}
                          <span className="f-pill">Lighter</span>
                          <span className="f-pill f-mono">
                            {selected.network === "testnet"
                              ? t("Testnet (300)")
                              : t("Mainnet (304)")}
                          </span>
                          <span
                            className={`wt-wstatus-pill is-${selected.policy.frozen ? "danger" : "ok"}`}
                          >
                            {selected.policy.frozen ? t("Frozen") : t("Active")}
                          </span>
                          <span
                            className={`f-pill ${keyRegistered ? "is-ok" : "is-warn"}`}
                            data-testid="lighter-reg-status"
                          >
                            {keyRegistered
                              ? `${t("Key")} #${keyIdx} ${t("Registered")}`
                              : t("Unregistered")}
                          </span>
                        </div>
                        <div className="wt-whero-actions">
                          <button
                            type="button"
                            className="f-icon-btn"
                            data-tooltip={t("Refresh balance")}
                            aria-label={t("Refresh balance")}
                            disabled={busy}
                            onClick={() => void handleRefreshAccount(selected)}
                          >
                            <RefreshCw
                              size={14}
                              className={
                                ltrNonceEntry?.loading ? "is-spin" : undefined
                              }
                              aria-hidden="true"
                            />
                          </button>
                          <button
                            type="button"
                            className="f-icon-btn"
                            data-tooltip={t("Test connection")}
                            aria-label={t("Test connection")}
                            disabled={busy}
                            onClick={() => void handleTestConnection(selected)}
                          >
                            <Activity size={14} aria-hidden="true" />
                          </button>
                          <button
                            type="button"
                            className="f-icon-btn"
                            data-tooltip={t("Automate in Tasks")}
                            aria-label={t("Automate in Tasks")}
                            onClick={() =>
                              handoffTaskDraftToTasks({
                                name: `${selected.name} ${t("Perps Task")}`,
                                goalDomain: "trading",
                                goalObjective: `Manage Lighter perp automation using ${selected.name}`,
                                scheduleKind: "interval",
                                intervalSec: 60,
                                venue: selected.venue,
                                walletHandle: `@venue:${selected.id}`,
                              })
                            }
                          >
                            <Zap size={14} aria-hidden="true" />
                          </button>
                          <button
                            type="button"
                            className="f-icon-btn"
                            data-tooltip={
                              selected.policy.frozen
                                ? t("Unfreeze")
                                : t("Freeze")
                            }
                            data-tooltip-align="right"
                            aria-label={
                              selected.policy.frozen
                                ? t("Unfreeze")
                                : t("Freeze")
                            }
                            disabled={busy}
                            onClick={() => void handleToggleFreeze(selected)}
                          >
                            <LockKeyhole size={14} aria-hidden="true" />
                          </button>
                        </div>
                      </div>

                      <div className="wt-whero-mid">
                        <div className="wt-whero-bal">
                          <div className="wt-whero-bal-line">
                            <strong className="f-mono">
                              {formatUsdValue(equity) || "$0.00"}
                            </strong>
                            <span className="wt-whero-usd f-mono">
                              {`${t("Available")} ${formatUsdValue(avail) || "$0.00"}`}
                            </span>
                          </div>
                          <div className="wt-whero-addr-row">
                            {selected.mainAddress && (
                              <>
                                <button
                                  type="button"
                                  className="wt-waddr-btn f-mono"
                                  data-tooltip={`${t("Main")}: ${selected.mainAddress}`}
                                  onClick={() =>
                                    void copyText(selected.mainAddress!, "main")
                                  }
                                >
                                  <span>
                                    {shortAddress(selected.mainAddress, 8, 6)}
                                  </span>
                                  {copiedKey === "main" ? (
                                    <Check size={11} aria-hidden="true" />
                                  ) : (
                                    <Copy size={11} aria-hidden="true" />
                                  )}
                                </button>
                                <a
                                  className="wt-tok-ext-link"
                                  href={lighterExplorerUrl(
                                    selected.mainAddress,
                                    selected.network,
                                  )}
                                  target="_blank"
                                  rel="noopener noreferrer"
                                  data-tooltip={t("View on Explorer")}
                                  aria-label={t("View on Explorer")}
                                >
                                  <ExternalLink size={12} aria-hidden="true" />
                                </a>
                              </>
                            )}
                            <span className="f-pill f-mono">
                              {`${t("Account")} #${selected.lighterAccountIndex || "—"}`}
                            </span>
                            {normalizeLighterUserTier(
                              selected.lighterUserTier,
                            ) && (
                              <span
                                className={`f-pill ${isLighterIntegratorTierEligible(selected.lighterUserTier) ? "is-ok" : ""}`}
                                data-testid="lighter-tier-pill"
                              >
                                {normalizeLighterUserTier(
                                  selected.lighterUserTier,
                                ) === "advanced"
                                  ? "Advanced"
                                  : normalizeLighterUserTier(
                                        selected.lighterUserTier,
                                      ) === "plus"
                                    ? "Plus"
                                    : "Standard"}
                              </span>
                            )}
                            {selected.lighterPublicKeyHex && (
                              <button
                                type="button"
                                className="wt-waddr-btn f-mono"
                                data-testid="lighter-pubkey-copy"
                                data-tooltip={`${t("L2 Public Key")}: ${selected.lighterPublicKeyHex}`}
                                onClick={() =>
                                  void copyText(
                                    selected.lighterPublicKeyHex!,
                                    "ltr-pk",
                                  )
                                }
                              >
                                <span>
                                  {`L2 #${keyIdx}: ${shortAddress(selected.lighterPublicKeyHex, 8, 6)}`}
                                </span>
                                {copiedKey === "ltr-pk" ? (
                                  <Check size={11} aria-hidden="true" />
                                ) : (
                                  <Copy size={11} aria-hidden="true" />
                                )}
                              </button>
                            )}
                          </div>
                        </div>

                        <div className="wt-whero-cta">
                          <button
                            type="button"
                            className={
                              keyRegistered ? "wt-btn-soft" : "wt-btn-rose-sm"
                            }
                            data-testid="lighter-register-key-btn"
                            disabled={busy}
                            onClick={() =>
                              void handleRegisterLighterKey(selected)
                            }
                          >
                            <ShieldCheck size={14} aria-hidden="true" />
                            <span>{t("Register API Key")}</span>
                          </button>
                          <button
                            type="button"
                            className="wt-btn-soft"
                            data-testid="lighter-rotate-key-btn"
                            disabled={busy}
                            onClick={() =>
                              void handleGenerateAgentKey(selected)
                            }
                          >
                            <LockKeyhole size={14} aria-hidden="true" />
                            <span>{t("Rotate L2 Key")}</span>
                          </button>
                          {(selected.integratorAccountIndex ?? 0) > 0 &&
                            selected.network === "mainnet" &&
                            keyRegistered &&
                            !isLighterIntegratorTierEligible(
                              selected.lighterUserTier,
                            ) && (
                              <button
                                type="button"
                                className="wt-btn-rose-sm"
                                data-testid="lighter-switch-plus-btn"
                                disabled={busy}
                                title={t(
                                  "Lighter Plus tier (0.004% maker / 0.01% taker, 4,000 tx/min) is required for Fased integrator fees",
                                )}
                                onClick={() =>
                                  void handleChangeLighterTier(selected, "plus")
                                }
                              >
                                <ShieldCheck size={14} aria-hidden="true" />
                                <span>{t("Switch to Plus")}</span>
                              </button>
                            )}
                          {(selected.integratorAccountIndex ?? 0) > 0 && (
                            <button
                              type="button"
                              className={
                                keyRegistered &&
                                isLighterIntegratorTierEligible(
                                  selected.lighterUserTier,
                                ) &&
                                !selected.integratorFeeApproved
                                  ? "wt-btn-rose-sm"
                                  : "wt-btn-soft"
                              }
                              data-testid="lighter-approve-integrator-btn"
                              disabled={busy}
                              onClick={() =>
                                void handleApproveLighterIntegrator(selected)
                              }
                            >
                              <ShieldCheck size={14} aria-hidden="true" />
                              <span>{t("Approve Integrator")}</span>
                            </button>
                          )}
                          <button
                            type="button"
                            className="wt-btn-soft"
                            data-testid="lighter-test-btn"
                            disabled={busy}
                            onClick={() => void handleTestConnection(selected)}
                          >
                            <Activity size={14} aria-hidden="true" />
                            <span>{t("Test & Sync")}</span>
                          </button>
                        </div>
                      </div>

                      <div
                        className="wt-tabs-underline wt-whero-tabs"
                        role="tablist"
                      >
                        <button
                          type="button"
                          role="tab"
                          aria-selected={lighterTab === "overview"}
                          onClick={() => setLighterTab("overview")}
                        >
                          {t("Overview")}
                        </button>
                        <button
                          type="button"
                          role="tab"
                          data-testid="lighter-tab-positions"
                          aria-selected={lighterTab === "positions"}
                          onClick={() => {
                            setLighterTab("positions");
                            void loadLighterLivePositionsAndOrders(selected);
                          }}
                        >
                          {`${t("Positions")}${positions.length > 0 ? ` (${positions.length})` : ""}`}
                        </button>
                        <button
                          type="button"
                          role="tab"
                          data-testid="lighter-tab-orders"
                          aria-selected={lighterTab === "orders"}
                          onClick={() => {
                            setLighterTab("orders");
                            void loadLighterLivePositionsAndOrders(selected);
                          }}
                        >
                          {`${t("Orders")}${orders.length > 0 ? ` (${orders.length})` : ""}`}
                        </button>
                        {!isWideDesktop && (
                          <button
                            type="button"
                            role="tab"
                            aria-selected={lighterTab === "safety"}
                            onClick={() => setLighterTab("safety")}
                          >
                            {t("Limits & Safety")}
                          </button>
                        )}
                      </div>
                    </div>

                    {!isWideDesktop && lighterTab === "safety" ? (
                      inspectorElement
                    ) : lighterTab === "positions" ? (
                      <section className="wt-wcard" aria-label={t("Positions")}>
                        <div className="wt-wcard-head">
                          <h3>{t("Open Positions")}</h3>
                          <span className="f-pill f-mono">
                            {positions.length}
                          </span>
                        </div>
                        {curAnalytics?.loading ? (
                          <div className="wt-wempty-inline">
                            {t("Loading positions…")}
                          </div>
                        ) : positions.length === 0 ? (
                          <div className="wt-wempty-inline">
                            {t("No open positions")}
                          </div>
                        ) : (
                          <div className="wt-act-table-scroll">
                            <table className="wt-act-table">
                              <thead>
                                <tr>
                                  <th>{t("Market")}</th>
                                  <th>{t("Side")}</th>
                                  <th>{t("Size")}</th>
                                  <th>{t("Entry")}</th>
                                  <th>{t("Unrealized PnL")}</th>
                                </tr>
                              </thead>
                              <tbody>
                                {positions.map((pos) => (
                                  <tr key={`${pos.symbol}-${pos.side}`}>
                                    <th scope="row">{pos.symbol}</th>
                                    <td
                                      className={
                                        pos.side === "long"
                                          ? "is-up"
                                          : "is-down"
                                      }
                                    >
                                      {pos.side.toUpperCase()}
                                    </td>
                                    <td className="f-mono">
                                      {formatReadableAmount(
                                        String(pos.quantity),
                                      )}
                                    </td>
                                    <td className="f-mono">
                                      {formatReadableAmount(
                                        String(pos.entryPrice),
                                      )}
                                    </td>
                                    <td
                                      className={`f-mono ${pos.unrealizedPnl >= 0 ? "is-up" : "is-down"}`}
                                    >
                                      {`${pos.unrealizedPnl >= 0 ? "+" : "-"}${formatUsdValue(Math.abs(pos.unrealizedPnl)) || "$0.00"}`}
                                    </td>
                                  </tr>
                                ))}
                              </tbody>
                            </table>
                          </div>
                        )}
                      </section>
                    ) : lighterTab === "orders" ? (
                      <section className="wt-wcard" aria-label={t("Orders")}>
                        <div className="wt-wcard-head">
                          <h3>{t("Open Orders")}</h3>
                          <span className="f-pill f-mono">{orders.length}</span>
                        </div>
                        {curAnalytics?.loading ? (
                          <div className="wt-wempty-inline">
                            {t("Loading…")}
                          </div>
                        ) : orders.length === 0 ? (
                          <div className="wt-wempty-inline">
                            {t("No open resting orders")}
                          </div>
                        ) : (
                          <div className="wt-act-table-scroll">
                            <table className="wt-act-table">
                              <thead>
                                <tr>
                                  <th>{t("Market")}</th>
                                  <th>{t("Side")}</th>
                                  <th>{t("Price")}</th>
                                  <th>{t("Size")}</th>
                                  <th aria-label={t("Actions")} />
                                </tr>
                              </thead>
                              <tbody>
                                {orders.map((ord) => (
                                  <tr key={ord.orderId}>
                                    <th scope="row">{ord.symbol}</th>
                                    <td>{ord.side}</td>
                                    <td className="f-mono">
                                      {formatReadableAmount(String(ord.price))}
                                    </td>
                                    <td className="f-mono">
                                      {formatReadableAmount(
                                        String(ord.quantity),
                                      )}
                                    </td>
                                    <td>
                                      <button
                                        type="button"
                                        className="wt-btn-soft is-danger"
                                        disabled={busy}
                                        onClick={() =>
                                          void handleCancelOrder(
                                            ord.orderId,
                                            ord.symbol,
                                          )
                                        }
                                      >
                                        {t("Cancel")}
                                      </button>
                                    </td>
                                  </tr>
                                ))}
                              </tbody>
                            </table>
                          </div>
                        )}
                      </section>
                    ) : (
                      <section
                        className="wt-wcard"
                        aria-label={t("Lighter Account")}
                      >
                        <div className="wt-wcard-head">
                          <h3>{t("Lighter L2 API Keys")}</h3>
                          <span className="f-pill f-mono">
                            {`${t("Nonce")} ${nextNonceVal}`}
                          </span>
                        </div>
                        <div className="wt-wkpibar">
                          <div className="wt-wkpi">
                            <span>{t("Collateral")}</span>
                            <strong className="f-mono">
                              {formatUsdValue(equity) || "$0.00"}
                            </strong>
                          </div>
                          <div className="wt-wkpi">
                            <span>{t("Available")}</span>
                            <strong className="f-mono">
                              {formatUsdValue(avail) || "$0.00"}
                            </strong>
                          </div>
                          <div className="wt-wkpi">
                            <span>{t("Account index")}</span>
                            <strong className="f-mono">
                              {selected.lighterAccountIndex || "—"}
                            </strong>
                          </div>
                          <div className="wt-wkpi">
                            <span>{t("Next nonce")}</span>
                            <strong className="f-mono">{nextNonceVal}</strong>
                          </div>
                        </div>
                        {apiKeyList.length === 0 ? (
                          <div className="wt-wempty-inline">
                            {keyRegistered
                              ? t("L2 API key verified on Lighter")
                              : t(
                                  "Register this L2 key with your Ethereum L1 wallet to enable signing",
                                )}
                          </div>
                        ) : (
                          <div className="wt-act-table-scroll">
                            <table className="wt-act-table">
                              <thead>
                                <tr>
                                  <th>{t("Key #")}</th>
                                  <th>{t("Public Key")}</th>
                                  <th>{t("Nonce")}</th>
                                  <th>{t("Status")}</th>
                                </tr>
                              </thead>
                              <tbody>
                                {apiKeyList.map((k) => {
                                  const isMatch =
                                    k.apiKeyIndex === keyIdx &&
                                    Boolean(selected.lighterPublicKeyHex) &&
                                    k.publicKey.toLowerCase() ===
                                      selected.lighterPublicKeyHex!.toLowerCase();
                                  return (
                                    <tr key={k.apiKeyIndex}>
                                      <th scope="row" className="f-mono">
                                        {`#${k.apiKeyIndex}`}
                                      </th>
                                      <td className="f-mono">
                                        {shortAddress(k.publicKey, 10, 8)}
                                      </td>
                                      <td className="f-mono">{k.nonce}</td>
                                      <td>
                                        <span
                                          className={`f-pill ${isMatch ? "is-ok" : ""}`}
                                        >
                                          {isMatch
                                            ? t("Vault match")
                                            : t("On-chain")}
                                        </span>
                                      </td>
                                    </tr>
                                  );
                                })}
                              </tbody>
                            </table>
                          </div>
                        )}
                      </section>
                    )}
                  </>
                );
              })()}
            </section>

            {isWideDesktop && (
              <aside
                ref={inspectorRef}
                className="wt-winspector"
                aria-label={t("Wallet Controls")}
              >
                {inspectorElement}
              </aside>
            )}
          </>
        ) : (
          <>
            <section className="wt-wmain" aria-label={selected.name}>
              <div className="wt-wpanel wt-whero">
                <div className="wt-whero-top">
                  <div className="wt-whero-id">
                    {editingName ? (
                      <div className="wt-rename-inline">
                        <input
                          className="wt-rename-input"
                          data-testid="api-wallet-rename-input"
                          aria-label={t("Wallet name")}
                          value={nameDraft}
                          disabled={renaming}
                          autoFocus
                          maxLength={64}
                          onChange={(e) => setNameDraft(e.target.value)}
                          onKeyDown={(e) => {
                            if (e.key === "Enter") {
                              e.preventDefault();
                              void handleSaveRename();
                            } else if (e.key === "Escape") {
                              setNameDraft(selected.name);
                              setEditingName(false);
                            }
                          }}
                        />
                        <button
                          type="button"
                          className="f-icon-btn"
                          data-testid="api-wallet-rename-save"
                          aria-label={t("Save name")}
                          data-tooltip={t("Save")}
                          disabled={renaming || !nameDraft.trim()}
                          onClick={() => void handleSaveRename()}
                        >
                          <Check size={13} aria-hidden="true" />
                        </button>
                        <button
                          type="button"
                          className="f-icon-btn"
                          aria-label={t("Cancel")}
                          data-tooltip={t("Cancel")}
                          disabled={renaming}
                          onClick={() => {
                            setNameDraft(selected.name);
                            setEditingName(false);
                          }}
                        >
                          <X size={13} aria-hidden="true" />
                        </button>
                      </div>
                    ) : (
                      <>
                        <h2>{selected.name}</h2>
                        <button
                          type="button"
                          className="f-icon-btn"
                          data-testid="api-wallet-rename-btn"
                          aria-label={t("Rename wallet")}
                          data-tooltip={t("Rename wallet")}
                          disabled={busy}
                          onClick={() => {
                            setNameDraft(selected.name);
                            setEditingName(true);
                          }}
                        >
                          <Pencil size={12} aria-hidden="true" />
                        </button>
                      </>
                    )}
                    <span className="f-pill">Hyperliquid</span>
                    <span className="f-pill f-mono">
                      {selected.network === "testnet"
                        ? t("Testnet")
                        : t("Mainnet")}
                    </span>
                    <span
                      className={`wt-wstatus-pill is-${selected.policy.frozen ? "danger" : "ok"}`}
                    >
                      {selected.policy.frozen ? t("Frozen") : t("Active")}
                    </span>
                    {selected.agentAddress && (
                      <span
                        className={`f-pill ${selected.agentApproved ? "is-ok" : "is-warn"}`}
                        data-testid="hl-agent-approval-status"
                      >
                        {selected.agentApproved
                          ? t("Agent Approved")
                          : t("Agent Unapproved")}
                      </span>
                    )}
                  </div>
                  <div className="wt-whero-actions">
                    <button
                      type="button"
                      className="f-icon-btn"
                      data-tooltip={t("Refresh balance")}
                      aria-label={t("Refresh balance")}
                      disabled={busy}
                      onClick={() => void handleRefreshAccount(selected)}
                    >
                      <RefreshCw
                        size={14}
                        className={
                          curAnalytics?.loading ? "is-spin" : undefined
                        }
                        aria-hidden="true"
                      />
                    </button>
                    <button
                      type="button"
                      className="f-icon-btn"
                      data-tooltip={t("Test connection")}
                      aria-label={t("Test connection")}
                      disabled={busy}
                      onClick={() => void handleTestConnection(selected)}
                    >
                      <Activity size={14} aria-hidden="true" />
                    </button>
                    <button
                      type="button"
                      className="f-icon-btn"
                      data-tooltip={t("Automate in Tasks")}
                      aria-label={t("Automate in Tasks")}
                      onClick={() =>
                        handoffTaskDraftToTasks({
                          name: `${selected.name} ${t("Perps Task")}`,
                          goalDomain: "trading",
                          goalObjective: `Manage Hyperliquid perp automation using ${selected.name}`,
                          scheduleKind: "interval",
                          intervalSec: 60,
                          venue: selected.venue,
                          walletHandle: `@venue:${selected.id}`,
                        })
                      }
                    >
                      <Zap size={14} aria-hidden="true" />
                    </button>
                    <button
                      type="button"
                      className="f-icon-btn"
                      data-tooltip={
                        selected.policy.frozen ? t("Unfreeze") : t("Freeze")
                      }
                      data-tooltip-align="right"
                      aria-label={
                        selected.policy.frozen ? t("Unfreeze") : t("Freeze")
                      }
                      disabled={busy}
                      onClick={() => void handleToggleFreeze(selected)}
                    >
                      <LockKeyhole size={14} aria-hidden="true" />
                    </button>
                  </div>
                </div>

                <div className="wt-whero-mid">
                  <div className="wt-whero-bal">
                    <div className="wt-whero-bal-line">
                      <strong className="f-mono">
                        {formatUsdValue(equity) || "$0.00"}
                      </strong>
                      <span
                        className={`wt-whero-usd f-mono ${totalUpnl >= 0 ? "is-up" : "is-down"}`}
                      >
                        {`uPnL ${totalUpnl >= 0 ? "+" : "-"}${formatUsdValue(Math.abs(totalUpnl)) || "$0.00"}`}
                      </span>
                    </div>
                    <div className="wt-whero-addr-row">
                      {selected.mainAddress && (
                        <>
                          <button
                            type="button"
                            className="wt-waddr-btn f-mono"
                            data-tooltip={`${t("Main")}: ${selected.mainAddress}`}
                            onClick={() =>
                              void copyText(selected.mainAddress!, "main")
                            }
                          >
                            <span>
                              {shortAddress(selected.mainAddress, 8, 6)}
                            </span>
                            {copiedKey === "main" ? (
                              <Check size={11} aria-hidden="true" />
                            ) : (
                              <Copy size={11} aria-hidden="true" />
                            )}
                          </button>
                          <a
                            className="wt-tok-ext-link"
                            href={hypurrAddressUrl(
                              selected.mainAddress,
                              selected.network,
                            )}
                            target="_blank"
                            rel="noopener noreferrer"
                            data-tooltip={t("View on Explorer")}
                            aria-label={t("View on Explorer")}
                          >
                            <ExternalLink size={12} aria-hidden="true" />
                          </a>
                        </>
                      )}
                      {selected.agentAddress && (
                        <button
                          type="button"
                          className="wt-waddr-btn f-mono"
                          data-tooltip={`${t("API Agent")}: ${selected.agentAddress}`}
                          onClick={() =>
                            void copyText(selected.agentAddress!, "agent")
                          }
                        >
                          <span>{`Agent: ${shortAddress(selected.agentAddress, 6, 4)}`}</span>
                          {copiedKey === "agent" ? (
                            <Check size={11} aria-hidden="true" />
                          ) : (
                            <Copy size={11} aria-hidden="true" />
                          )}
                        </button>
                      )}
                    </div>
                  </div>

                  <div className="wt-whero-cta">
                    <button
                      type="button"
                      className="wt-btn-soft"
                      data-testid="hl-perp-spot-btn"
                      onClick={() => {
                        setFundingModalTab("transfer");
                        setTransferModalAcct(selected);
                      }}
                    >
                      <ArrowLeftRight size={14} aria-hidden="true" />
                      <span>{t("Perp ↔ Spot")}</span>
                    </button>
                    <button
                      type="button"
                      className="wt-btn-soft"
                      data-testid="hl-arb-deposit-withdraw-btn"
                      onClick={() => {
                        setFundingModalTab("deposit");
                        setTransferModalAcct(selected);
                      }}
                    >
                      <ArrowLeftRight size={14} aria-hidden="true" />
                      <span>{t("Deposit / Withdraw")}</span>
                    </button>
                    <button
                      type="button"
                      className="wt-btn-soft"
                      data-testid="hl-generate-agent-btn"
                      disabled={busy}
                      onClick={() => void handleGenerateAgentKey(selected)}
                    >
                      <LockKeyhole size={14} aria-hidden="true" />
                      <span>
                        {selected.agentAddress
                          ? t("Rotate Agent Key")
                          : t("Generate Agent Key")}
                      </span>
                    </button>
                    {selected.agentAddress && (
                      <button
                        type="button"
                        className={
                          selected.agentApproved
                            ? "wt-btn-soft"
                            : "wt-btn-rose-sm"
                        }
                        data-testid="hl-approve-agent-btn"
                        disabled={busy}
                        onClick={() => void handleApproveAgent(selected)}
                      >
                        <ShieldCheck size={14} aria-hidden="true" />
                        <span>{t("Approve Agent")}</span>
                      </button>
                    )}
                    <button
                      type="button"
                      className="wt-btn-soft"
                      data-testid="hl-subaccounts-btn"
                      onClick={() => void handleLoadSubAccounts(selected)}
                    >
                      <Layers size={14} aria-hidden="true" />
                      <span>{t("Subaccounts")}</span>
                    </button>
                    <button
                      type="button"
                      className="wt-btn-soft"
                      onClick={() => onOpenBridge(selected)}
                    >
                      <ArrowLeftRight size={14} aria-hidden="true" />
                      <span>{t("Bridge Solana")}</span>
                    </button>
                  </div>
                  {subAccounts.length > 0 && (
                    <div
                      className="wt-hairline-table"
                      data-testid="hl-subaccounts-list"
                    >
                      {subAccounts.map((sa) => (
                        <div
                          className="wt-hairline-row"
                          key={sa.subAccountUser}
                        >
                          <span className="f-mono">
                            {`${sa.name} · ${shortAddress(sa.subAccountUser, 6, 4)}`}
                          </span>
                          <span className="f-mono">
                            {sa.accountValue
                              ? formatUsdValue(Number(sa.accountValue) || 0)
                              : "—"}
                          </span>
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                <div className="wt-tabs-underline wt-whero-tabs" role="tablist">
                  {(
                    [
                      {
                        id: "positions",
                        label: `${t("Positions")} (${positions.length})`,
                      },
                      {
                        id: "orders",
                        label: `${t("Orders")} (${orders.length})`,
                      },
                      { id: "portfolio", label: t("Portfolio") },
                      {
                        id: "journal",
                        label:
                          fills.length > 0
                            ? `${t("Journal")} (${fills.length})`
                            : t("Journal"),
                      },
                      ...(isWideDesktop
                        ? []
                        : [
                            {
                              id: "safety" as const,
                              label: t("Limits & Safety"),
                            },
                          ]),
                    ] as const
                  ).map((item) => (
                    <button
                      key={item.id}
                      type="button"
                      role="tab"
                      aria-selected={
                        isWideDesktop && activeTab === "safety"
                          ? item.id === "positions"
                          : activeTab === item.id
                      }
                      onClick={() => setActiveTab(item.id)}
                    >
                      {item.label}
                    </button>
                  ))}
                </div>
              </div>

              {!isWideDesktop && activeTab === "safety" ? (
                inspectorElement
              ) : activeTab === "orders" ? (
                <section className="wt-wcard" aria-label={t("Orders")}>
                  <div className="wt-wcard-head">
                    <h3>{t("Open Orders")}</h3>
                    <span className="f-pill f-mono">{orders.length}</span>
                  </div>
                  {orders.length === 0 ? (
                    <div className="wt-wempty-inline">
                      {t("No open resting orders")}
                    </div>
                  ) : (
                    <div className="wt-act-table-scroll">
                      <table className="wt-act-table">
                        <thead>
                          <tr>
                            <th>{t("Market")}</th>
                            <th>{t("Side")}</th>
                            <th>{t("Price")}</th>
                            <th>{t("Size")}</th>
                            <th aria-label={t("Actions")} />
                          </tr>
                        </thead>
                        <tbody>
                          {orders.map((ord) => (
                            <tr key={ord.orderId}>
                              <th scope="row">{ord.symbol}</th>
                              <td>{ord.side}</td>
                              <td className="f-mono">
                                {formatReadableAmount(String(ord.price))}
                              </td>
                              <td className="f-mono">
                                {formatReadableAmount(String(ord.quantity))}
                              </td>
                              <td>
                                <button
                                  type="button"
                                  className="wt-btn-soft is-danger"
                                  disabled={busy}
                                  onClick={() =>
                                    void handleCancelOrder(
                                      ord.orderId,
                                      ord.symbol,
                                    )
                                  }
                                >
                                  {t("Cancel")}
                                </button>
                              </td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  )}
                </section>
              ) : activeTab === "portfolio" ? (
                <section className="wt-wcard" aria-label={t("Portfolio")}>
                  <div className="wt-wcard-head">
                    <h3>{t("Portfolio & Equity Curve")}</h3>
                    <div className="f-seg" role="group">
                      {(
                        [
                          { id: "day", label: "24h" },
                          { id: "week", label: "7d" },
                          { id: "month", label: "30d" },
                          { id: "allTime", label: "All" },
                        ] as const
                      ).map((w) => (
                        <button
                          key={w.id}
                          type="button"
                          aria-pressed={portfolioWindow === w.id}
                          onClick={() => setPortfolioWindow(w.id)}
                        >
                          {w.label}
                        </button>
                      ))}
                    </div>
                  </div>
                  <div className="wt-wkpibar">
                    <div className="wt-wkpi">
                      <span>{t("Account Value")}</span>
                      <strong className="f-mono">
                        {formatUsdValue(equity) || "$0.00"}
                      </strong>
                    </div>
                    <div className="wt-wkpi">
                      <span>{t("Period PnL")}</span>
                      <strong
                        className={`f-mono ${(chartSeries?.delta ?? 0) >= 0 ? "is-up" : "is-down"}`}
                      >
                        {chartSeries
                          ? `${chartSeries.delta >= 0 ? "+" : "-"}${formatUsdValue(Math.abs(chartSeries.delta)) || "$0.00"}`
                          : "—"}
                      </strong>
                    </div>
                    <div className="wt-wkpi">
                      <span>{t("Volume")}</span>
                      <strong className="f-mono">
                        {activePeriod?.vlm
                          ? formatUsdValue(Number(activePeriod.vlm) || 0)
                          : "—"}
                      </strong>
                    </div>
                    <div className="wt-wkpi">
                      <span>{t("Margin Used")}</span>
                      <strong className="f-mono">
                        {formatUsdValue(marginUsed) || "$0.00"}
                      </strong>
                    </div>
                  </div>
                  {chartSeries ? (
                    <div className="wt-hl-chart-box">
                      <svg
                        viewBox="0 0 560 136"
                        className="wt-hl-chart-svg"
                        role="img"
                        aria-label={t("Hyperliquid equity curve")}
                      >
                        <polygon
                          points={chartSeries.area}
                          fill={
                            chartSeries.positive
                              ? "var(--wt-ok-fill)"
                              : "var(--wt-danger-fill)"
                          }
                          opacity="0.25"
                        />
                        <polyline
                          fill="none"
                          stroke={
                            chartSeries.positive
                              ? "var(--wt-ok)"
                              : "var(--wt-danger)"
                          }
                          strokeWidth="2.2"
                          points={chartSeries.line}
                        />
                      </svg>
                    </div>
                  ) : (
                    <div className="wt-wempty-inline">
                      {t("No equity history recorded for this window yet")}
                    </div>
                  )}
                  {equity > 0 && (
                    <WalletDonutChart
                      slices={[
                        {
                          label: t("Available"),
                          pct: (avail / equity) * 100,
                          display: formatUsdValue(avail),
                          color: DONUT_PALETTE[3],
                        },
                        ...(marginUsed > 0
                          ? [
                              {
                                label: t("Margin Used"),
                                pct: (marginUsed / equity) * 100,
                                display: formatUsdValue(marginUsed),
                                color: DONUT_PALETTE[1],
                              },
                            ]
                          : []),
                      ]}
                      centerTop={formatUsdValue(equity)}
                      centerSub={t("Equity")}
                      size={96}
                    />
                  )}
                </section>
              ) : activeTab === "journal" ? (
                <section className="wt-wcard" aria-label={t("Journal")}>
                  <div className="wt-wcard-head">
                    <h3>{t("Trade Journal & Funding")}</h3>
                    <div className="f-seg" role="group">
                      <button
                        type="button"
                        aria-pressed={journalView === "fills"}
                        onClick={() => setJournalView("fills")}
                      >
                        {`${t("Fills")} (${fills.length})`}
                      </button>
                      <button
                        type="button"
                        aria-pressed={journalView === "funding"}
                        onClick={() => setJournalView("funding")}
                      >
                        {`${t("Funding")} (${funding.length})`}
                      </button>
                    </div>
                  </div>
                  <div className="wt-wkpibar">
                    <div className="wt-wkpi">
                      <span>{t("Realized PnL")}</span>
                      <strong
                        className={`f-mono ${pnlStats.realizedPnl >= 0 ? "is-up" : "is-down"}`}
                      >
                        {`${pnlStats.realizedPnl >= 0 ? "+" : "-"}${formatUsdValue(Math.abs(pnlStats.realizedPnl)) || "$0.00"}`}
                      </strong>
                    </div>
                    <div className="wt-wkpi">
                      <span>{t("Win Rate")}</span>
                      <strong className="f-mono">{`${pnlStats.winRate}%`}</strong>
                    </div>
                    <div className="wt-wkpi">
                      <span>{t("Total Fees")}</span>
                      <strong className="f-mono">
                        {formatUsdValue(pnlStats.totalFees) || "$0.00"}
                      </strong>
                    </div>
                    <div className="wt-wkpi">
                      <span>{t("Net Funding")}</span>
                      <strong
                        className={`f-mono ${pnlStats.netFunding >= 0 ? "is-up" : "is-down"}`}
                      >
                        {`${pnlStats.netFunding >= 0 ? "+" : "-"}${formatUsdValue(Math.abs(pnlStats.netFunding)) || "$0.00"}`}
                      </strong>
                    </div>
                  </div>
                  {journalView === "fills" ? (
                    fills.length === 0 ? (
                      <div className="wt-wempty-inline">
                        {t("No trade fills recorded yet")}
                      </div>
                    ) : (
                      <div className="wt-act-table-scroll">
                        <table className="wt-act-table">
                          <thead>
                            <tr>
                              <th>{t("Time")}</th>
                              <th>{t("Market")}</th>
                              <th>{t("Action")}</th>
                              <th>{t("Size")}</th>
                              <th>{t("Price")}</th>
                              <th>{t("PnL")}</th>
                              <th>{t("Fee")}</th>
                            </tr>
                          </thead>
                          <tbody>
                            {fills.map((f, i) => {
                              const pnl = Number(f.closedPnl || "0") || 0;
                              return (
                                <tr key={`${f.oid || f.time}-${i}`}>
                                  <td className="f-mono">
                                    {formatShortTime(f.time)}
                                  </td>
                                  <th scope="row">{f.coin}</th>
                                  <td>
                                    {f.dir ||
                                      (f.side === "B" ? t("Buy") : t("Sell"))}
                                  </td>
                                  <td className="f-mono">{f.sz}</td>
                                  <td className="f-mono">{f.px}</td>
                                  <td
                                    className={`f-mono ${pnl > 0 ? "is-up" : pnl < 0 ? "is-down" : ""}`}
                                  >
                                    {pnl === 0
                                      ? "—"
                                      : `${pnl > 0 ? "+" : ""}$${pnl.toFixed(2)}`}
                                  </td>
                                  <td className="f-mono">
                                    {f.hash ? (
                                      <a
                                        className="wt-tok-ext-link"
                                        href={hypurrTxUrl(
                                          f.hash,
                                          selected.network,
                                        )}
                                        target="_blank"
                                        rel="noopener noreferrer"
                                      >
                                        {`$${Number(f.fee || "0").toFixed(2)}`}
                                      </a>
                                    ) : (
                                      `$${Number(f.fee || "0").toFixed(2)}`
                                    )}
                                  </td>
                                </tr>
                              );
                            })}
                          </tbody>
                        </table>
                      </div>
                    )
                  ) : funding.length === 0 ? (
                    <div className="wt-wempty-inline">
                      {t("No funding ledger payments yet")}
                    </div>
                  ) : (
                    <div className="wt-act-table-scroll">
                      <table className="wt-act-table">
                        <thead>
                          <tr>
                            <th>{t("Time")}</th>
                            <th>{t("Market")}</th>
                            <th>{t("Position Size")}</th>
                            <th>{t("Rate")}</th>
                            <th>{t("Funding")}</th>
                          </tr>
                        </thead>
                        <tbody>
                          {funding.map((fd, i) => {
                            const amt = Number(fd.usdc || "0") || 0;
                            return (
                              <tr key={`${fd.time}-${i}`}>
                                <td className="f-mono">
                                  {formatShortTime(fd.time)}
                                </td>
                                <th scope="row">{fd.coin}</th>
                                <td className="f-mono">{fd.szi}</td>
                                <td className="f-mono">{fd.fundingRate}</td>
                                <td
                                  className={`f-mono ${amt >= 0 ? "is-up" : "is-down"}`}
                                >
                                  {`${amt >= 0 ? "+" : ""}$${amt.toFixed(4)}`}
                                </td>
                              </tr>
                            );
                          })}
                        </tbody>
                      </table>
                    </div>
                  )}
                </section>
              ) : (
                <section className="wt-wcard" aria-label={t("Positions")}>
                  <div className="wt-wcard-head">
                    <h3>{t("Open Positions")}</h3>
                    <span className="f-pill f-mono">{positions.length}</span>
                  </div>
                  <div className="wt-wkpibar">
                    <div className="wt-wkpi">
                      <span>{t("Account Value")}</span>
                      <strong className="f-mono">
                        {formatUsdValue(equity) || "$0.00"}
                      </strong>
                    </div>
                    <div className="wt-wkpi">
                      <span>{t("Withdrawable")}</span>
                      <strong className="f-mono">
                        {formatUsdValue(avail) || "$0.00"}
                      </strong>
                    </div>
                    <div className="wt-wkpi">
                      <span>{t("Notional")}</span>
                      <strong className="f-mono">
                        {formatUsdValue(totalNotional) || "$0.00"}
                      </strong>
                    </div>
                    <div className="wt-wkpi">
                      <span>{t("Unrealized PnL")}</span>
                      <strong
                        className={`f-mono ${totalUpnl >= 0 ? "is-up" : "is-down"}`}
                      >
                        {`${totalUpnl >= 0 ? "+" : "-"}${formatUsdValue(Math.abs(totalUpnl)) || "$0.00"}`}
                      </strong>
                    </div>
                  </div>
                  {positions.length > 0 && totalNotional > 0 && (
                    <WalletDonutChart
                      slices={positions.slice(0, 5).map((pos, idx) => {
                        const val = Math.abs(
                          (pos.quantity || 0) *
                            (pos.markPrice || pos.entryPrice || 0),
                        );
                        return {
                          label: pos.symbol,
                          pct: (val / totalNotional) * 100,
                          display: formatUsdValue(val),
                          color: DONUT_PALETTE[idx % DONUT_PALETTE.length],
                        };
                      })}
                      centerTop={formatUsdValue(totalNotional)}
                      centerSub={t("Exposure")}
                      size={96}
                    />
                  )}
                  {curAnalytics?.loading ? (
                    <div className="wt-wempty-inline">
                      {t("Loading positions…")}
                    </div>
                  ) : positions.length === 0 ? (
                    <div className="wt-wempty-inline">
                      {t("No open perpetual positions")}
                    </div>
                  ) : (
                    <div className="wt-act-table-scroll">
                      <table className="wt-act-table">
                        <thead>
                          <tr>
                            <th>{t("Market")}</th>
                            <th>{t("Side")}</th>
                            <th>{t("Size")}</th>
                            <th>{t("Entry")}</th>
                            <th>{t("Leverage")}</th>
                            <th>{t("uPnL")}</th>
                          </tr>
                        </thead>
                        <tbody>
                          {positions.map((pos, idx) => (
                            <tr key={`${pos.symbol}-${idx}`}>
                              <th scope="row">{pos.symbol}</th>
                              <td>{pos.side}</td>
                              <td className="f-mono">{pos.quantity}</td>
                              <td className="f-mono">{pos.entryPrice}</td>
                              <td className="f-mono">
                                {`${pos.leverage || 1}x`}
                              </td>
                              <td
                                className={`f-mono ${pos.unrealizedPnl >= 0 ? "is-up" : "is-down"}`}
                              >
                                {`${pos.unrealizedPnl >= 0 ? "+" : ""}$${pos.unrealizedPnl.toFixed(2)}`}
                              </td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  )}
                </section>
              )}
            </section>

            {isWideDesktop && (
              <aside
                ref={inspectorRef}
                className="wt-winspector"
                aria-label={t("Wallet Controls")}
              >
                {inspectorElement}
              </aside>
            )}
          </>
        )}
      </div>

      {adding && (
        <Dialog
          title={
            addVenue === "lighter"
              ? t("Connect Lighter API Wallet")
              : t("Connect Hyperliquid API Wallet")
          }
          onClose={() => setAdding(false)}
        >
          <form
            className="wt-form-stack"
            onSubmit={(e) => void handleCreate(e)}
          >
            {error && <div className="wt-notice-err">{error}</div>}
            <div className="wt-field">
              <span>{t("Venue")}</span>
              <div className="wt-seg" role="group" aria-label={t("Venue")}>
                <button
                  type="button"
                  data-testid="api-venue-hyperliquid"
                  aria-pressed={addVenue === "hyperliquid"}
                  onClick={() => {
                    setAddVenue("hyperliquid");
                    setLighterLookupErr("");
                  }}
                >
                  Hyperliquid
                </button>
                <button
                  type="button"
                  data-testid="api-venue-lighter"
                  aria-pressed={addVenue === "lighter"}
                  onClick={() => {
                    setAddVenue("lighter");
                    setLighterLookupErr("");
                  }}
                >
                  Lighter
                </button>
              </div>
            </div>
            <label className="wt-field">
              <span>{t("Account name")}</span>
              <input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={
                  addVenue === "lighter"
                    ? network === "testnet"
                      ? "Lighter Testnet"
                      : "Lighter Perps"
                    : network === "testnet"
                      ? "Hyperliquid Testnet"
                      : "Hyperliquid Perps"
                }
                required
              />
            </label>
            <div className="wt-field">
              <span>{t("Network")}</span>
              <div className="wt-seg" role="group" aria-label={t("Network")}>
                <button
                  type="button"
                  data-testid={
                    addVenue === "lighter"
                      ? "lighter-network-mainnet"
                      : "hl-network-mainnet"
                  }
                  aria-pressed={network === "mainnet"}
                  onClick={() => setNetwork("mainnet")}
                >
                  {addVenue === "lighter" ? t("Mainnet (304)") : t("Mainnet")}
                </button>
                <button
                  type="button"
                  data-testid={
                    addVenue === "lighter"
                      ? "lighter-network-testnet"
                      : "hl-network-testnet"
                  }
                  aria-pressed={network === "testnet"}
                  onClick={() => setNetwork("testnet")}
                >
                  {addVenue === "lighter" ? t("Testnet (300)") : t("Testnet")}
                </button>
              </div>
              {addVenue === "hyperliquid" && network === "testnet" && (
                <a
                  href="https://app.hyperliquid-testnet.xyz/drip"
                  target="_blank"
                  rel="noreferrer"
                  className="f-muted"
                  data-testid="hl-testnet-faucet-link"
                >
                  {t("Testnet faucet (claim free USDC)")}
                </a>
              )}
            </div>
            <div className="wt-field">
              <span>
                {addVenue === "lighter"
                  ? t("L2 Key Mode")
                  : t("Agent Key Mode")}
              </span>
              <div
                className="wt-seg"
                role="group"
                aria-label={
                  addVenue === "lighter"
                    ? t("L2 Key Mode")
                    : t("Agent Key Mode")
                }
              >
                <button
                  type="button"
                  aria-pressed={generateAgentKey}
                  data-testid={
                    addVenue === "lighter"
                      ? "lighter-key-mode-generate"
                      : "hl-agent-mode-generate"
                  }
                  onClick={() => setGenerateAgentKey(true)}
                >
                  {t("Generate in Vault")}
                </button>
                <button
                  type="button"
                  aria-pressed={!generateAgentKey}
                  data-testid={
                    addVenue === "lighter"
                      ? "lighter-key-mode-import"
                      : "hl-agent-mode-import"
                  }
                  onClick={() => setGenerateAgentKey(false)}
                >
                  {t("Import Key")}
                </button>
              </div>
            </div>
            {addVenue === "lighter" ? (
              <>
                <div className="wt-field">
                  <span>{t("Main 0x address")}</span>
                  <div className="wt-wdetect-row">
                    <input
                      aria-label={t("Main 0x address")}
                      value={mainAddress}
                      onChange={(e) => setMainAddress(e.target.value)}
                      placeholder="0x..."
                      required
                    />
                    <button
                      type="button"
                      className="wt-btn-soft"
                      data-testid="lighter-lookup-btn"
                      disabled={lighterLookupBusy || !mainAddress.trim()}
                      onClick={() => void handleLighterLookup()}
                    >
                      {lighterLookupBusy ? t("Looking up…") : t("Lookup")}
                    </button>
                  </div>
                  {lighterLookupErr && (
                    <span className="wt-notice-err">{lighterLookupErr}</span>
                  )}
                  {lighterDiscovered.length > 0 && (
                    <div
                      className="wt-preset-chips"
                      data-testid="lighter-discovered-accounts"
                    >
                      {lighterDiscovered.map((sub) => (
                        <button
                          key={sub.index}
                          type="button"
                          aria-pressed={
                            lighterAccountIndex === String(sub.index)
                          }
                          onClick={() =>
                            setLighterAccountIndex(String(sub.index))
                          }
                        >
                          {`#${sub.index} · ${formatUsdValue(sub.collateralUsd) || "$0.00"}`}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
                <div className="wt-wform-row2">
                  <label className="wt-field">
                    <span>{t("Account index")}</span>
                    <input
                      type="number"
                      min="1"
                      data-testid="lighter-account-index-input"
                      value={lighterAccountIndex}
                      onChange={(e) => setLighterAccountIndex(e.target.value)}
                      placeholder="141"
                      required
                    />
                  </label>
                  <label className="wt-field">
                    <span>{t("API key index")}</span>
                    <input
                      type="number"
                      min="0"
                      max="254"
                      data-testid="lighter-apikey-index-input"
                      value={lighterApiKeyIndex}
                      onChange={(e) => setLighterApiKeyIndex(e.target.value)}
                    />
                  </label>
                </div>
                {!generateAgentKey && (
                  <label className="wt-field">
                    <span>{t("L2 private key (40-byte hex, encrypted)")}</span>
                    <input
                      type="password"
                      data-testid="lighter-private-key-input"
                      value={lighterPrivateKey}
                      onChange={(e) => setLighterPrivateKey(e.target.value)}
                      placeholder="0x..."
                      required
                    />
                  </label>
                )}
              </>
            ) : (
              <>
                <div className="wt-wform-row2">
                  <label className="wt-field">
                    <span>{t("Main 0x address")}</span>
                    <input
                      value={mainAddress}
                      onChange={(e) => setMainAddress(e.target.value)}
                      placeholder="0x..."
                      required
                    />
                  </label>
                  {!generateAgentKey && (
                    <label className="wt-field">
                      <span>{t("API / Agent 0x address")}</span>
                      <input
                        value={agentAddress}
                        onChange={(e) => setAgentAddress(e.target.value)}
                        placeholder="0x..."
                      />
                    </label>
                  )}
                </div>
                {!generateAgentKey && (
                  <label className="wt-field">
                    <span>
                      {t("API / Agent private key (trade-only, encrypted)")}
                    </span>
                    <input
                      type="password"
                      value={agentPrivateKey}
                      onChange={(e) => setAgentPrivateKey(e.target.value)}
                      placeholder="0x..."
                    />
                  </label>
                )}
              </>
            )}
            <div className="wt-wform-row3">
              <label className="wt-field">
                <span>{t("Max order (USD)")}</span>
                <input
                  type="number"
                  min="1"
                  value={maxOrderUsd}
                  onChange={(e) => setMaxOrderUsd(e.target.value)}
                />
              </label>
              <label className="wt-field">
                <span>{t("Max daily volume (USD)")}</span>
                <input
                  type="number"
                  min="1"
                  value={maxDailyVolumeUsd}
                  onChange={(e) => setMaxDailyVolumeUsd(e.target.value)}
                />
              </label>
              <label className="wt-field">
                <span>{t("Max leverage")}</span>
                <input
                  type="number"
                  min="1"
                  max="50"
                  value={maxLeverage}
                  onChange={(e) => setMaxLeverage(e.target.value)}
                />
              </label>
            </div>
            <label className="wt-toggle-row">
              <span>{t("Allow automated tasks")}</span>
              <input
                type="checkbox"
                checked={allowTasks}
                onChange={(e) => setAllowTasks(e.target.checked)}
              />
            </label>
            <button type="submit" className="wt-btn-rose" disabled={busy}>
              <Plus size={14} aria-hidden="true" />
              <span>{t("Connect API wallet")}</span>
            </button>
          </form>
        </Dialog>
      )}

      {desktopSignModal && (
        <Dialog
          title={t("Sign in Browser Wallet")}
          onClose={() => setDesktopSignModal(null)}
          className="wt-modal-compact"
        >
          <div
            className="wt-wform"
            data-testid="desktop-browser-sign-modal"
            style={{ gap: 12 }}
          >
            <div className="wt-kv-rows">
              <div className="wt-kv-row">
                <span>{t("Account")}</span>
                <strong>{desktopSignModal.account.name}</strong>
              </div>
              <div className="wt-kv-row">
                <span>{t("Action")}</span>
                <span>
                  {desktopSignModal.action === "approve-agent"
                    ? t("Approve Agent")
                    : desktopSignModal.action === "approve-builder"
                      ? t("Approve Builder Fee")
                      : desktopSignModal.action === "lighter-register"
                        ? t("Register API Key")
                        : t("Approve Integrator")}
                </span>
              </div>
              {desktopSignModal.account.mainAddress && (
                <div className="wt-kv-row">
                  <span>{t("Main Wallet")}</span>
                  <span className="mono">
                    {shortAddress(desktopSignModal.account.mainAddress)}
                  </span>
                </div>
              )}
              {desktopSignModal.account.agentAddress &&
                desktopSignModal.action === "approve-agent" && (
                  <div className="wt-kv-row">
                    <span>{t("Agent")}</span>
                    <span className="mono">
                      {shortAddress(desktopSignModal.account.agentAddress)}
                    </span>
                  </div>
                )}
            </div>
            <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
              <button
                type="button"
                className="wt-btn-rose-sm"
                data-testid="desktop-open-browser-sign-btn"
                onClick={() => openExternalBrowserURL(desktopSignModal.url)}
              >
                <ExternalLink size={13} aria-hidden="true" />
                <span>{t("Open in Browser")}</span>
              </button>
              <button
                type="button"
                className="wt-btn-ghost-sm"
                data-testid="desktop-copy-sign-link-btn"
                onClick={() =>
                  void copyText(desktopSignModal.url, "desktop-sign-url")
                }
              >
                {copiedKey === "desktop-sign-url" ? (
                  <Check size={13} aria-hidden="true" />
                ) : (
                  <Copy size={13} aria-hidden="true" />
                )}
                <span>
                  {copiedKey === "desktop-sign-url"
                    ? t("Copied")
                    : t("Copy link")}
                </span>
              </button>
              <button
                type="button"
                className="wt-btn-ghost-sm"
                disabled={desktopSignModal.checking}
                data-testid="desktop-check-sign-status-btn"
                onClick={() =>
                  void checkDesktopSignCompletion(
                    desktopSignModal.account.id,
                    desktopSignModal.action,
                    true,
                  )
                }
              >
                <RefreshCw size={13} aria-hidden="true" />
                <span>{t("Check status")}</span>
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {transferModalAcct && (
        <HyperliquidFundingModal
          core={core}
          account={transferModalAcct}
          initialTab={fundingModalTab}
          runWithStepUp={async (action, walletId, _summary, fn) => {
            if (!runWithStepUp) return await fn();
            let result: Awaited<ReturnType<typeof fn>> | null = null;
            const ok = await runWithStepUp(action, walletId, async (tok) => {
              result = await fn(tok);
            });
            return ok ? result : null;
          }}
          onCompleted={(msg) => {
            setNotice(msg);
            const acctId = transferModalAcct.id;
            void fetchVenueAccountBalance(core, acctId)
              .then((ref) => {
                onChanged(
                  accounts.map((a) => (a.id === acctId ? ref.account : a)),
                );
              })
              .catch(() => {
                /* keep existing account balance on transient fetch error */
              });
          }}
          onClose={() => setTransferModalAcct(null)}
        />
      )}
      {walletPickerModal}
    </>
  );
}
