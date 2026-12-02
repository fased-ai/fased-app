import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type FormEvent,
} from "react";
import { CoreError, useCore } from "../core";
import { mapWithConcurrency } from "../lib/rpc-pace";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import {
  ArrowDownLeft,
  ArrowLeftRight,
  ArrowUpRight,
  Check,
  Copy,
  Globe2,
  MoreHorizontal,
  Plus,
  RefreshCw,
  Wallet,
} from "../icons";
import { signWalletStandardTransaction } from "../wallet-standard";
import { setTradeSolanaHandoff } from "../trade-engine";
import { updateMiningPolicy } from "../wen-mining";
import {
  attachExternalWallet,
  checkAddressPoisoning,
  createNativeWallet,
  createWalletCluster,
  deleteWallet,
  executeNativeWalletReview,
  exportEncryptedBackup,
  exportPrivacyViewingKey,
  exportRawPrivateKey,
  exportTaxCSV,
  fetchWalletBalance,
  fetchWalletHistory,
  isWebAuthnAvailable,
  listAddressBook,
  listVenueAccounts,
  listWalletActivity,
  listWalletClusters,
  listWallets,
  planWalletSweep,
  prepareWalletReview,
  prepareWalletSweep,
  quoteWalletJupiterSwap,
  reconcileWalletLedger,
  registerOwnerPasskey,
  requestPasskeyStepUpToken,
  requestStepUpToken,
  restoreEncryptedBackup,
  runBatchConsolidate,
  runBatchDisperse,
  runPanicEvacuate,
  scanReclaimRent,
  setLocalOwnerPassword,
  setWalletClusterFreeze,
  setWalletFreeze,
  submitHardwareSignedReview,
  updateDefaultSolanaRPC,
  updateWalletConnections,
  updateWalletPolicy,
  updateWalletRPC,
  type AddressBookEntry,
  type ApprovalMode,
  type AuditEntry,
  type BatchConsolidateResponse,
  type BatchDisperseResponse,
  type LedgerEntry,
  type OnchainTxRecord,
  type PanicEvacuateResponse,
  type PrivacyViewingKeyExport,
  type RawKeyExport,
  type RentReclaimResponse,
  type SolanaWallet,
  type SweepPlan,
  type VenueAccountPublic,
  type WalletBalanceResult,
  type WalletCluster,
  type WalletConnections,
  type WalletPolicy,
  type WalletReview,
  type WalletRole,
  type WalletRPCStatus,
  type WalletSecurityPosture,
} from "../wallets";
import { AddressBookModal } from "../components/wallets/AddressBookModal";
import { AllWalletsOverview } from "../components/wallets/AllWalletsOverview";
import { BackupModal } from "../components/wallets/BackupModal";
import { BatchOpsModal } from "../components/wallets/BatchOpsModal";
import { CreateClusterModal } from "../components/wallets/CreateClusterModal";
import {
  CreateWalletModal,
  type CreateModalTab,
} from "../components/wallets/CreateWalletModal";
import { EvacuateVaultModal } from "../components/wallets/EvacuateVaultModal";
import { ExportPrivateKeyModal } from "../components/wallets/ExportPrivateKeyModal";
import { GlobalRpcModal } from "../components/wallets/GlobalRpcModal";
import { HyperliquidBridgeModal } from "../components/wallets/HyperliquidBridgeModal";
import { ReceiveModal } from "../components/wallets/ReceiveModal";
import {
  SendSwapModal,
  type SendSwapMode,
} from "../components/wallets/SendSwapModal";
import {
  ConfirmLimitIncreaseModal,
  StepUpModal,
  type StepUpMode,
} from "../components/wallets/StepUpModal";
import { VenueAccountsPanel } from "../components/wallets/VenueAccountsPanel";
import { WalletActivityTab } from "../components/wallets/WalletActivityTab";
import { WalletLimitsTab } from "../components/wallets/WalletLimitsTab";
import {
  WalletOverviewTab,
  type MiningDraft,
} from "../components/wallets/WalletOverviewTab";
import {
  ALL_WALLETS_ID,
  VENUES_VIEW_ID,
  WalletSidebar,
} from "../components/wallets/WalletSidebar";
import { WatchAccountsSection } from "../components/wallets/WatchAccountsSection";
import {
  buildTradingActivationConnections,
  buildTradingActivationPolicy,
  custodyLabel,
  formatSolFromLamports,
  formatUsdValue,
  normalizeClusterChoice,
  operationLabel,
  resolveRecipientLabel,
  roleLabel,
  rpcProviderLabel,
  shortAddress,
  solToLamportsString,
} from "../components/wallets/wallet-helpers";
import "../accounts.css";

type WalletDetailTab = "tokens" | "activity" | "safety";

export function WalletsWorkspace() {
  const { t } = useUI();
  const core = useCore();
  const { agents, navigate } = useWorkspace();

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
  const [rawKeyExportAllowed, setRawKeyExportAllowed] = useState(false);
  const [exportKeyOpen, setExportKeyOpen] = useState(false);
  const [revealedKey, setRevealedKey] = useState<RawKeyExport | null>(null);
  const [heroMenuOpen, setHeroMenuOpen] = useState(false);
  const heroMenuRef = useRef<HTMLDivElement>(null);

  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [copiedAddress, setCopiedAddress] = useState(false);
  const [detectedProvider, setDetectedProvider] = useState("");

  // Modals
  const [createModal, setCreateModal] = useState<{
    open: boolean;
    tab: CreateModalTab;
    role: WalletRole;
    createdWallet: SolanaWallet | null;
  }>(() => {
    try {
      const preset = sessionStorage.getItem("fased:wallets:presetRole");
      if (preset) sessionStorage.removeItem("fased:wallets:presetRole");
      if (
        preset === "mining" ||
        preset === "trading" ||
        preset === "vault" ||
        preset === "agent"
      ) {
        return { open: true, tab: "create", role: preset, createdWallet: null };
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
  const [backupOpen, setBackupOpen] = useState(false);
  const [backupResult, setBackupResult] = useState<{
    fingerprint: string;
    filename: string;
  } | null>(null);

  // Portable watch-account modals (kept out of primary workspace unless opened)
  const [watchAddOpen, setWatchAddOpen] = useState(false);
  const [watchBackupOpen, setWatchBackupOpen] = useState(false);
  const [watchRefreshSignal, setWatchRefreshSignal] = useState(0);

  // Wave 7: Address Book, Multi-Venue Accounts, Hyperliquid Bridge & Panic Evacuate
  const [addressBook, setAddressBook] = useState<AddressBookEntry[]>([]);
  const [venueAccounts, setVenueAccounts] = useState<VenueAccountPublic[]>([]);
  const [addressBookOpen, setAddressBookOpen] = useState(false);
  const [bridgeModal, setBridgeModal] = useState<{
    open: boolean;
    account?: VenueAccountPublic | null;
  }>({ open: false, account: null });
  const [panicOpen, setPanicOpen] = useState(false);

  // Wave 8: HD Wallet Clusters & Batch Ops
  const [clusters, setClusters] = useState<WalletCluster[]>([]);
  const [createClusterOpen, setCreateClusterOpen] = useState(false);
  const [batchOpsOpen, setBatchOpsOpen] = useState(false);

  // Limit increase confirmation state
  const [pendingLoosen, setPendingLoosen] = useState<{
    summaryRows: { label: string; value: string }[];
    run: () => Promise<void>;
  } | null>(null);

  // Step-up auth modal state
  const [stepUpMode, setStepUpMode] = useState<StepUpMode>("");
  const [stepUpPassword, setStepUpPassword] = useState("");
  const [stepUpPasswordConfirm, setStepUpPasswordConfirm] = useState("");
  const [stepUpError, setStepUpError] = useState("");
  const [stepUpSummary, setStepUpSummary] = useState<
    { label: string; value: string; mono?: boolean }[]
  >([]);
  const pendingStepUpRef = useRef<{
    action: string;
    walletId: string;
    bindingDigest?: string;
    summary?: { label: string; value: string; mono?: boolean }[];
    fn: (stepUpToken?: string) => Promise<void>;
  } | null>(null);

  const viewingAll = selectedId === ALL_WALLETS_ID && wallets.length > 0;
  const viewingVenues = selectedId === VENUES_VIEW_ID;
  const selected =
    viewingAll || viewingVenues
      ? null
      : (wallets.find((w) => w.id === selectedId) ?? wallets[0] ?? null);

  useEffect(() => {
    if (!heroMenuOpen) return;
    const onDocClick = (e: MouseEvent) => {
      if (!heroMenuRef.current?.contains(e.target as Node)) {
        setHeroMenuOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setHeroMenuOpen(false);
    };
    document.addEventListener("mousedown", onDocClick);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDocClick);
      document.removeEventListener("keydown", onKey);
    };
  }, [heroMenuOpen]);

  const balanceFetchedRef = useRef<Set<string>>(new Set());

  const loadWallets = useCallback(async () => {
    if (core.mode !== "ready") return [];
    try {
      const res = await listWallets(core);
      const list = res.wallets ?? [];
      setWallets(list);
      if (res.security) setSecurityPosture(res.security);
      if (res.defaultRpc) setDefaultRpc(res.defaultRpc);
      if (typeof res.ownerPasswordSet === "boolean") {
        setOwnerPasswordSet(res.ownerPasswordSet);
      }
      if (typeof res.rawKeyExportAllowed === "boolean") {
        setRawKeyExportAllowed(res.rawKeyExportAllowed);
      }
      if (list.length > 0) {
        setSelectedId((prev) =>
          prev === ALL_WALLETS_ID ||
          prev === VENUES_VIEW_ID ||
          list.some((w) => w.id === prev)
            ? prev
            : list[0].id,
        );
      } else {
        setSelectedId((prev) => (prev === VENUES_VIEW_ID ? prev : ""));
      }
      void Promise.allSettled([
        listAddressBook(core),
        listVenueAccounts(core),
        listWalletClusters(core),
      ]).then(([abRes, venRes, cluRes]) => {
        if (abRes.status === "fulfilled") {
          setAddressBook(abRes.value.entries ?? []);
        }
        if (venRes.status === "fulfilled") {
          setVenueAccounts(venRes.value.accounts ?? []);
        }
        if (cluRes.status === "fulfilled") {
          setClusters(cluRes.value.clusters ?? []);
        }
      });
      return list;
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load wallets");
      return [];
    }
  }, [core.mode, core.request]);

  const historyCacheRef = useRef<
    Map<string, { fetchedAt: number; txs: OnchainTxRecord[] }>
  >(new Map());

  const loadHistory = useCallback(
    async (walletId: string, force = false) => {
      if (!walletId || core.mode !== "ready") return;
      const cached = historyCacheRef.current.get(walletId);
      if (!force && cached && Date.now() - cached.fetchedAt < 60_000) {
        setHistory(cached.txs);
        return;
      }
      try {
        const res = await fetchWalletHistory(core, walletId, 15);
        const txs = res.transactions ?? [];
        historyCacheRef.current.set(walletId, { fetchedAt: Date.now(), txs });
        setHistory(txs);
      } catch {
        setHistory(cached?.txs ?? []);
      }
    },
    [core.mode, core.request],
  );

  const loadActivity = useCallback(
    async (walletId: string) => {
      if (!walletId || core.mode !== "ready") return;
      try {
        const res = await listWalletActivity(core, walletId);
        setReviews(res.reviews ?? []);
        setLedger(res.ledger ?? []);
        setAudit(res.audit ?? []);
      } catch {
        setReviews([]);
        setLedger([]);
        setAudit([]);
      }
    },
    [core.mode, core.request],
  );

  const refreshWalletBalance = useCallback(
    async (w: SolanaWallet, silent = false) => {
      if (!silent) {
        setBusy(true);
        setError("");
      }
      try {
        const bal = await fetchWalletBalance(core, w.id);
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

  // Auto-load balances when wallets list appears so users never stare at "SOL —".
  // Pace to max 2 concurrent waves (>= 550ms spacing) so multi-wallet mounts stay <= Helius Free's 2 DAS RPS cap.
  useEffect(() => {
    if (core.mode !== "ready" || wallets.length === 0) return;
    let active = true;
    const toFetch = wallets.filter(
      (w) => w.rpc.configured && !balanceFetchedRef.current.has(w.id),
    );
    if (toFetch.length === 0) return;
    for (const w of toFetch) {
      balanceFetchedRef.current.add(w.id);
    }
    void mapWithConcurrency(
      toFetch,
      2,
      async (w) => {
        const bal = await fetchWalletBalance(core, w.id);
        if (active) setBalances((prev) => ({ ...prev, [w.id]: bal }));
      },
      { minWaveDelayMs: 550, isCancelled: () => !active },
    );
    return () => {
      active = false;
    };
  }, [core, core.mode, wallets]);

  useEffect(() => {
    if (!selected) {
      setReviews([]);
      setLedger([]);
      setAudit([]);
      setHistory([]);
      return;
    }
    const cachedHist = historyCacheRef.current.get(selected.id);
    setHistory(cachedHist ? cachedHist.txs : []);
    void loadActivity(selected.id);
    if (activeTab === "activity") {
      void loadHistory(selected.id);
    }
  }, [selected?.id, selected?.updatedAt, activeTab, loadActivity, loadHistory]);

  async function refreshAllBalances() {
    setBusy(true);
    setError("");
    try {
      const list = await loadWallets();
      const configured = list.filter((w) => w.rpc.configured);
      await mapWithConcurrency(
        configured,
        2,
        async (w) => {
          const bal = await fetchWalletBalance(core, w.id);
          setBalances((prev) => ({ ...prev, [w.id]: bal }));
        },
        { minWaveDelayMs: 550 },
      );
      if (selected) {
        await loadActivity(selected.id);
        if (activeTab === "activity") {
          await loadHistory(selected.id, true);
        }
      }
    } finally {
      setBusy(false);
    }
  }

  function isStepUpAuthError(err: unknown): boolean {
    return (
      err instanceof CoreError &&
      (err.code === "wrong_password" ||
        err.code === "step_up_required" ||
        err.code === "owner_password_required" ||
        err.code === "signer_owner_auth_unenrolled")
    );
  }

  async function runWithStepUp(
    action: string,
    walletId: string,
    fn: (stepUpToken?: string) => Promise<void>,
    initialToken?: string,
    bindingDigest?: string,
    summary?: { label: string; value: string; mono?: boolean }[],
  ): Promise<boolean> {
    try {
      await fn(initialToken || undefined);
      return true;
    } catch (err) {
      if (
        !initialToken &&
        err instanceof CoreError &&
        (err.code === "owner_password_required" ||
          err.code === "step_up_required")
      ) {
        const effectiveDigest = err.bindingDigest || bindingDigest;
        const rows = [...(summary ?? [])];
        if (
          effectiveDigest &&
          !rows.some((r) => r.label === "Digest" || r.label === "Tx Digest")
        ) {
          rows.push({
            label: "Digest",
            value: shortAddress(effectiveDigest, 8, 8),
            mono: true,
          });
        }
        pendingStepUpRef.current = {
          action,
          walletId,
          bindingDigest: effectiveDigest,
          summary: rows,
          fn,
        };
        setStepUpPassword("");
        setStepUpPasswordConfirm("");
        setStepUpError("");
        setStepUpSummary(rows);
        setStepUpMode(
          err.code === "owner_password_required" ? "password_setup" : "step_up",
        );
        return false;
      }
      throw err;
    }
  }

  async function handleSubmitPasskeyStepUp() {
    const pending = pendingStepUpRef.current;
    if (!pending) return;
    setBusy(true);
    setError("");
    setStepUpError("");
    try {
      const res = await requestPasskeyStepUpToken(
        core,
        pending.action,
        pending.walletId,
        pending.bindingDigest ?? "",
      );
      await runWithStepUp(
        pending.action,
        pending.walletId,
        pending.fn,
        res.stepUpToken,
        pending.bindingDigest,
        pending.summary,
      );
      pendingStepUpRef.current = null;
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setStepUpSummary([]);
      setStepUpError("");
      setStepUpMode("");
    } catch (err) {
      const msg =
        err instanceof Error ? err.message : "Passkey confirmation failed";
      if (isStepUpAuthError(err)) {
        setStepUpError(msg);
      } else {
        pendingStepUpRef.current = null;
        setStepUpMode("");
        setStepUpSummary([]);
        setStepUpError("");
        setError(msg);
      }
    } finally {
      setBusy(false);
    }
  }

  async function completePasskeyRegistration(password?: string) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      let beginTok: string | undefined;
      let finishTok: string | undefined;
      if (ownerPasswordSet && password) {
        beginTok = (
          await requestStepUpToken(core, password, "passkey-register", "*")
        ).stepUpToken;
        finishTok = (
          await requestStepUpToken(core, password, "passkey-register", "*")
        ).stepUpToken;
      }
      const res = await registerOwnerPasskey(
        core,
        `Passkey ${new Date().toISOString().slice(0, 10)}`,
        beginTok,
        finishTok,
      );
      setNotice(`Passkey added (${res.passkey.label})`);
      await loadWallets();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Passkey setup failed");
    } finally {
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setBusy(false);
    }
  }

  async function handleRegisterPasskey() {
    if (!isWebAuthnAvailable()) {
      setError("Passkeys require localhost or HTTPS");
      return;
    }
    if (ownerPasswordSet) {
      pendingStepUpRef.current = null;
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setStepUpSummary([{ label: t("Action"), value: t("Add Passkey") }]);
      setStepUpMode("passkey_register");
      return;
    }
    await completePasskeyRegistration();
  }

  async function handleSubmitStepUp(e: FormEvent) {
    e.preventDefault();
    const pw = stepUpPassword;
    const mode = stepUpMode;
    if (mode === "password_setup" && pw !== stepUpPasswordConfirm) {
      setStepUpError(t("Passwords do not match"));
      return;
    }
    if (mode === "passkey_register") {
      setStepUpPassword("");
      setStepUpError("");
      setStepUpMode("");
      setStepUpSummary([]);
      await completePasskeyRegistration(pw);
      return;
    }
    setBusy(true);
    setError("");
    setStepUpError("");
    let authStage = true;
    try {
      const pending = pendingStepUpRef.current;
      if (mode === "password_setup") {
        await setLocalOwnerPassword(core, pw);
        setOwnerPasswordSet(true);
      }
      let stepUpToken = "";
      if (pending) {
        const res = await requestStepUpToken(
          core,
          pw,
          pending.action,
          pending.walletId,
          pending.bindingDigest ?? "",
        );
        stepUpToken = res.stepUpToken;
      }
      authStage = false;
      if (pending) {
        await runWithStepUp(
          pending.action,
          pending.walletId,
          pending.fn,
          stepUpToken,
          pending.bindingDigest,
          pending.summary,
        );
      } else {
        setNotice("Owner password saved");
        await loadWallets();
      }
      pendingStepUpRef.current = null;
      setStepUpMode("");
      setStepUpSummary([]);
      setStepUpError("");
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Confirmation failed";
      if (authStage || isStepUpAuthError(err)) {
        setStepUpError(msg);
      } else {
        pendingStepUpRef.current = null;
        setStepUpMode("");
        setStepUpSummary([]);
        setStepUpError("");
        setError(msg);
      }
    } finally {
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setBusy(false);
    }
  }

  // ---- Wallet lifecycle actions ----

  async function handleCreateNative(req: {
    name: string;
    role: WalletRole;
    rpcUrl: string;
  }): Promise<SolanaWallet | null> {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await createNativeWallet(core, req);
      const created = res.wallet;
      setSelectedId(created.id);
      setActiveTab("tokens");
      setNotice(`${created.name} created`);
      setCreateModal((p) => ({ ...p, open: false, createdWallet: null }));
      await loadWallets();
      return created;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not create wallet");
      return null;
    } finally {
      setBusy(false);
    }
  }

  async function handleAttachExternal(req: {
    custody: "hardware_standard" | "watch_only";
    name: string;
    role: WalletRole;
    publicKey: string;
    rpcUrl: string;
  }): Promise<SolanaWallet | null> {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await attachExternalWallet(core, req);
      setSelectedId(res.wallet.id);
      setActiveTab("tokens");
      setNotice(`${res.wallet.name} added`);
      await loadWallets();
      return res.wallet;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not attach wallet");
      return null;
    } finally {
      setBusy(false);
    }
  }

  async function handleRestoreBackup(req: {
    archive: unknown;
    passphrase: string;
    name: string;
    rpcUrl: string;
  }): Promise<SolanaWallet | null> {
    setBusy(true);
    setError("");
    setNotice("");
    let restored: SolanaWallet | null = null;
    try {
      await runWithStepUp("restore", "*", async (stepUp) => {
        const res = await restoreEncryptedBackup(core, req, stepUp);
        restored = res.wallet;
        setSelectedId(res.wallet.id);
        setActiveTab("tokens");
        setCreateModal((p) => ({ ...p, open: false, createdWallet: null }));
        setNotice(`${res.wallet.name} restored`);
        await loadWallets();
      });
      return restored;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Restore failed");
      return null;
    } finally {
      setBusy(false);
    }
  }

  async function saveMiningSettings(
    target: SolanaWallet,
    draft: MiningDraft,
    confirmLoosen = false,
    autoDefaults = false,
  ) {
    setBusy(true);
    setError("");
    setNotice("");
    const cluster = normalizeClusterChoice(target.rpc.cluster);
    const perRoundLamports = solToLamportsString(draft.maxPerRoundSol || "0.5");
    const dailyLamports = solToLamportsString(draft.maxDailySol || "5");
    const approvalMode = autoDefaults
      ? "bounded_auto"
      : draft.autoClaim && target.policy.approvalMode === "manual_review"
        ? "semi_auto"
        : target.policy.approvalMode;
    const autoApproveMaxUsd =
      approvalMode === "bounded_auto"
        ? target.policy.autoApproveMaxUsd && target.policy.autoApproveMaxUsd > 0
          ? target.policy.autoApproveMaxUsd
          : 250
        : undefined;
    const autoConfirmManual = autoDefaults
      ? true
      : target.policy.autoConfirmManual;
    try {
      await runWithStepUp(
        "policy",
        target.id,
        async (stepUp) => {
          await updateMiningPolicy(
            core,
            {
              walletId: target.id,
              approvalMode,
              autoApproveMaxUsd,
              autoConfirmManual,
              maxPerTxLamports: perRoundLamports,
              maxDailyLamports: dailyLamports,
              mining: {
                cluster,
                maxSolPerRoundLamports: perRoundLamports,
                maxDailySolLamports: dailyLamports,
                allowedStrategies:
                  target.policy.mining?.allowedStrategies ?? [],
                autoClaim: draft.autoClaim,
                autoStakeWensat: draft.autoStakeWensat,
                allowFallbackCrank: draft.allowFallbackCrank,
                allowMainnet:
                  cluster === "mainnet-beta"
                    ? Boolean(target.policy.mining?.allowMainnet)
                    : false,
              },
              confirmLoosen: confirmLoosen || Boolean(stepUp),
              expectedPolicyHash: target.policy.policyHash,
            },
            stepUp,
          );
          setPendingLoosen(null);
          setCreateModal((p) =>
            p.createdWallet?.id === target.id
              ? { ...p, open: false, createdWallet: null }
              : p,
          );
          setNotice("Mining settings saved");
          await loadWallets();
        },
        undefined,
        undefined,
        [
          { label: t("Wallet"), value: target.name },
          {
            label: t("Limits"),
            value: `${draft.maxPerRoundSol} SOL / round · ${draft.maxDailySol} SOL / day`,
          },
        ],
      );
    } catch (err) {
      const msg =
        err instanceof Error ? err.message : "Could not update mining settings";
      if (!confirmLoosen && msg.toLowerCase().includes("confirmation")) {
        setPendingLoosen({
          summaryRows: [
            {
              label: t("Max per round (SOL)"),
              value: `${draft.maxPerRoundSol} SOL`,
            },
            {
              label: t("Daily mining limit (SOL)"),
              value: `${draft.maxDailySol} SOL`,
            },
          ],
          run: () => saveMiningSettings(target, draft, true, autoDefaults),
        });
      } else {
        setError(msg);
      }
    } finally {
      setBusy(false);
    }
  }

  async function activateMiningDefaults(target: SolanaWallet) {
    await saveMiningSettings(
      target,
      {
        maxPerRoundSol: "0.5",
        maxDailySol: "5",
        autoClaim: true,
        autoStakeWensat: false,
        allowFallbackCrank: false,
      },
      true,
      true,
    );
  }

  async function savePolicy(
    target: SolanaWallet,
    nextPolicy: WalletPolicy,
    confirmLoosen = false,
    afterSave?: () => Promise<void>,
  ) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await runWithStepUp(
        "policy",
        target.id,
        async (stepUp) => {
          await updateWalletPolicy(
            core,
            target.id,
            {
              policy: nextPolicy,
              confirmLoosen: confirmLoosen || Boolean(stepUp),
              expectedPolicyHash: target.policy.policyHash,
            },
            stepUp,
          );
          setPendingLoosen(null);
          setNotice("Limits saved");
          await loadWallets();
          if (afterSave) {
            await afterSave();
          }
        },
        undefined,
        undefined,
        [
          { label: t("Wallet"), value: target.name },
          {
            label: t("Limits"),
            value: `${formatSolFromLamports(nextPolicy.solCap.maxPerTxRaw)} / ${formatSolFromLamports(nextPolicy.solCap.maxDailyRaw)} SOL`,
          },
        ],
      );
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Could not save limits";
      if (!confirmLoosen && msg.toLowerCase().includes("confirmation")) {
        setPendingLoosen({
          summaryRows: [
            {
              label: t("Max per trade (SOL)"),
              value: `${formatSolFromLamports(nextPolicy.solCap.maxPerTxRaw)} SOL`,
            },
            {
              label: t("Daily limit (SOL)"),
              value: `${formatSolFromLamports(nextPolicy.solCap.maxDailyRaw)} SOL`,
            },
          ],
          run: () => savePolicy(target, nextPolicy, true, afterSave),
        });
      } else {
        setError(msg);
      }
    } finally {
      setBusy(false);
    }
  }

  async function saveConnections(
    target: SolanaWallet,
    nextConnections: WalletConnections,
  ) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await runWithStepUp("connections", target.id, async (stepUp) => {
        await updateWalletConnections(core, target.id, nextConnections, stepUp);
        setCreateModal((p) =>
          p.createdWallet?.id === target.id
            ? { ...p, open: false, createdWallet: null }
            : p,
        );
        setNotice("Connections saved");
        await loadWallets();
      });
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not save connections",
      );
    } finally {
      setBusy(false);
    }
  }

  async function activateTradingDefaults(
    target: SolanaWallet,
    perTxSol = "1",
    dailySol = "5",
  ) {
    const nextPolicy = buildTradingActivationPolicy(target, perTxSol, dailySol);
    const nextConns = buildTradingActivationConnections(target);
    await savePolicy(target, nextPolicy, true, async () => {
      await saveConnections(target, nextConns);
    });
  }

  async function handleSaveDefaultRpc(
    primaryUrl: string,
    fallbackUrl: string,
  ): Promise<boolean> {
    setBusy(true);
    setError("");
    setNotice("");
    let saved = false;
    try {
      await runWithStepUp(
        "rpc",
        "default",
        async (stepUp) => {
          const res = await updateDefaultSolanaRPC(
            core,
            primaryUrl,
            fallbackUrl,
            stepUp,
          );
          saved = true;
          setDefaultRpc(res.defaultRpc);
          setGlobalRpcOpen(false);
          setNotice(
            `Workspace RPC updated (${rpcProviderLabel(res.defaultRpc.host)})`,
          );
          const list = await loadWallets();
          for (const w of list) {
            if (w.rpc.usingDefaultRpc && w.rpc.configured) {
              void refreshWalletBalance(w, true);
            }
          }
        },
        undefined,
        undefined,
        [
          { label: t("Scope"), value: t("All wallets") },
          { label: t("Action"), value: t("Workspace Solana RPC") },
        ],
      );
      return saved;
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not update workspace RPC",
      );
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleResetWalletRpc(): Promise<boolean> {
    if (!selected) return false;
    setBusy(true);
    setError("");
    setNotice("");
    let saved = false;
    try {
      await runWithStepUp(
        "rpc",
        selected.id,
        async (stepUp) => {
          const res = await updateWalletRPC(core, selected.id, "", "", stepUp);
          saved = true;
          setNotice(
            `${selected.name} → ${t("Workspace RPC")} (${rpcProviderLabel(res.wallet.rpc.host)})`,
          );
          await loadWallets();
          await refreshWalletBalance(res.wallet, true);
        },
        undefined,
        undefined,
        [
          { label: t("Wallet"), value: selected.name },
          { label: t("Action"), value: t("Use Workspace RPC") },
        ],
      );
      return saved;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not update RPC");
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveRpc(
    primaryUrl: string,
    fallbackUrl: string,
  ): Promise<boolean> {
    if (!selected) return false;
    setBusy(true);
    setError("");
    setNotice("");
    let saved = false;
    try {
      await runWithStepUp(
        "rpc",
        selected.id,
        async (stepUp) => {
          const res = await updateWalletRPC(
            core,
            selected.id,
            primaryUrl,
            fallbackUrl,
            stepUp,
          );
          saved = true;
          setNotice(`RPC updated (${rpcProviderLabel(res.wallet.rpc.host)})`);
          await loadWallets();
          await refreshWalletBalance(res.wallet, true);
        },
        undefined,
        undefined,
        [
          { label: t("Wallet"), value: selected.name },
          { label: t("Action"), value: t("Update RPC") },
        ],
      );
      return saved;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not update RPC");
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleFreeze() {
    if (!selected) return;
    setBusy(true);
    setError("");
    setNotice("");
    const willFreeze = !selected.policy.frozen;
    try {
      if (willFreeze) {
        await setWalletFreeze(core, selected.id, true, "Owner freeze");
        setNotice(`${selected.name} frozen`);
        await loadWallets();
      } else {
        await runWithStepUp("unfreeze", selected.id, async (stepUp) => {
          await setWalletFreeze(core, selected.id, false, "", stepUp);
          setNotice(`${selected.name} unfrozen`);
          await loadWallets();
        });
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not update freeze");
    } finally {
      setBusy(false);
    }
  }

  async function handleDeleteWallet() {
    if (!selected) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await runWithStepUp("delete", selected.id, async (stepUp) => {
        await deleteWallet(core, selected.id, stepUp);
        setNotice(`${selected.name} removed`);
        await loadWallets();
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not remove wallet");
    } finally {
      setBusy(false);
    }
  }

  async function handleExportBackup(passphrase: string) {
    if (!selected) return;
    setBusy(true);
    setError("");
    try {
      await runWithStepUp("backup", selected.id, async (stepUp) => {
        const res = await exportEncryptedBackup(
          core,
          selected.id,
          passphrase,
          stepUp,
        );
        const blob = new Blob([JSON.stringify(res.archive, null, 2)], {
          type: "application/json",
        });
        const url = URL.createObjectURL(blob);
        const a = document.createElement("a");
        a.href = url;
        a.download = res.filename;
        a.click();
        URL.revokeObjectURL(url);
        setBackupResult({
          fingerprint: res.fingerprint,
          filename: res.filename,
        });
        await loadActivity(selected.id);
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Backup failed");
    } finally {
      setBusy(false);
    }
  }

  async function handleRevealPrivateKey(): Promise<void> {
    if (!selected) return;
    setBusy(true);
    setError("");
    try {
      await runWithStepUp(
        "export-raw-key",
        selected.id,
        async (stepUp) => {
          const out = await exportRawPrivateKey(
            core,
            selected.id,
            true,
            stepUp,
          );
          setRevealedKey(out);
          await loadActivity(selected.id);
        },
        undefined,
        undefined,
        [
          { label: t("Wallet"), value: selected.name },
          { label: t("Action"), value: t("Reveal Private Key") },
        ],
      );
    } finally {
      setBusy(false);
    }
  }

  async function handlePlanSweep(): Promise<SweepPlan | null> {
    if (!selected) return null;
    setBusy(true);
    setError("");
    try {
      return await planWalletSweep(core, selected.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not preview sweep");
      return null;
    } finally {
      setBusy(false);
    }
  }

  async function handlePrepareSweep() {
    if (!selected) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await prepareWalletSweep(core, selected.id);
      await loadActivity(selected.id);
      setActiveTab("activity");
      setNotice(
        `${res.reviews.length} sweep transaction${res.reviews.length === 1 ? "" : "s"} prepared for review`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not prepare sweep");
    } finally {
      setBusy(false);
    }
  }

  async function handleExecuteReview(rev: WalletReview): Promise<boolean> {
    const target = wallets.find((w) => w.id === rev.walletId) ?? selected;
    if (!target) return false;
    if (!rev.simulationOk) {
      setError(rev.simulationError || "Simulation failed");
      return false;
    }
    setBusy(true);
    setError("");
    setNotice("");
    const summary: { label: string; value: string; mono?: boolean }[] = [
      { label: t("Wallet"), value: target.name },
      { label: t("Action"), value: operationLabel(rev.operation) },
      {
        label: t("Recipient"),
        value: resolveRecipientLabel(rev.destination, wallets),
      },
      {
        label: t("Amount"),
        value: `${rev.amountHuman} ${rev.symbol || "SOL"}`,
      },
      {
        label: t("Network fee"),
        value: `~${formatSolFromLamports(rev.estimatedFeeLamports)} SOL`,
        mono: true,
      },
    ];
    try {
      if (rev.custody === "hardware_standard") {
        const signedB64 = await signWalletStandardTransaction({
          unsignedTxBase64: rev.unsignedTxBase64,
          expectedAddress: target.publicKey,
          cluster: target.rpc.cluster,
          preferredWalletName: detectedProvider || undefined,
        });
        await submitHardwareSignedReview(core, target.id, rev.id, signedB64);
        setNotice("Transaction submitted");
        await Promise.all([loadWallets(), loadActivity(target.id)]);
        return true;
      }
      const completed = await runWithStepUp(
        "execute",
        target.id,
        async (stepUp) => {
          await executeNativeWalletReview(core, target.id, rev.id, stepUp);
          setNotice("Transaction submitted");
          await Promise.all([loadWallets(), loadActivity(target.id)]);
        },
        undefined,
        rev.txDigest,
        summary,
      );
      return completed;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Transaction failed");
      await loadActivity(target.id);
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleCheckStatus(entry: LedgerEntry) {
    if (!selected) return;
    setBusy(true);
    setError("");
    try {
      const out = await reconcileWalletLedger(core, selected.id, entry.id);
      setNotice(`Status updated: ${out.entry.state}`);
      await Promise.all([loadWallets(), loadActivity(selected.id)]);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Status check failed");
    } finally {
      setBusy(false);
    }
  }

  async function handleCreateCluster(req: {
    name: string;
    count: number;
    role: WalletRole;
    maxPerTxSol?: string;
    maxDailySol?: string;
    approvalMode?: ApprovalMode;
  }): Promise<boolean> {
    setBusy(true);
    setError("");
    let ok = false;
    try {
      await runWithStepUp(
        "wallet-create",
        "*",
        async (stepUp) => {
          const res = await createWalletCluster(core, req, stepUp);
          setClusters((prev) => [...prev, res.cluster]);
          setNotice(`${res.cluster.name} (${res.wallets.length}) created`);
          await loadWallets();
          ok = true;
        },
        undefined,
        undefined,
        [
          { label: t("Cluster"), value: req.name },
          { label: t("Wallets"), value: String(req.count) },
        ],
      );
      return ok;
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not create wallet cluster",
      );
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleClusterFreeze(cluster: WalletCluster) {
    setBusy(true);
    setError("");
    const nextFrozen = !cluster.frozen;
    try {
      const apply = async (stepUp?: string) => {
        const res = await setWalletClusterFreeze(
          core,
          cluster.id,
          nextFrozen,
          undefined,
          stepUp,
        );
        setClusters((prev) =>
          prev.map((c) => (c.id === cluster.id ? res.cluster : c)),
        );
        setNotice(
          res.cluster.frozen ? t("Cluster frozen") : t("Cluster unfrozen"),
        );
        await loadWallets();
      };
      if (!nextFrozen) {
        await runWithStepUp(
          "unfreeze-cluster",
          "*",
          apply,
          undefined,
          undefined,
          [
            {
              label: t("Action"),
              value: `${t("Unfreeze cluster")}: ${cluster.name}`,
            },
          ],
        );
      } else {
        await apply();
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not update cluster freeze",
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleRunBatchDisperse(req: {
    sourceWalletId: string;
    clusterId?: string;
    targetWalletIds?: string[];
    mode: "equal" | "custom" | "smart_top_up";
    totalSol?: string;
    targetBalanceSol?: string;
    customAmountsSol?: Record<string, string>;
    dryRun: boolean;
  }): Promise<BatchDisperseResponse | null> {
    setBusy(true);
    setError("");
    try {
      if (req.dryRun) {
        return await runBatchDisperse(core, req);
      }
      let out: BatchDisperseResponse | null = null;
      await runWithStepUp(
        "execute-batch",
        "*",
        async (stepUp) => {
          out = await runBatchDisperse(core, req, stepUp);
          await refreshAllBalances();
        },
        undefined,
        undefined,
        [{ label: t("Action"), value: t("Batch disperse") }],
      );
      return out;
    } finally {
      setBusy(false);
    }
  }

  async function handleRunBatchConsolidate(req: {
    clusterId?: string;
    sourceWalletIds?: string[];
    destinationVault: string;
    keepReserveSol?: string;
    includeTokens?: boolean;
    dryRun: boolean;
  }): Promise<BatchConsolidateResponse | null> {
    setBusy(true);
    setError("");
    try {
      if (req.dryRun) {
        return await runBatchConsolidate(core, req);
      }
      let out: BatchConsolidateResponse | null = null;
      await runWithStepUp(
        "execute-batch",
        "*",
        async (stepUp) => {
          out = await runBatchConsolidate(core, req, stepUp);
          await refreshAllBalances();
        },
        undefined,
        undefined,
        [{ label: t("Action"), value: t("Consolidate to Vault") }],
      );
      return out;
    } finally {
      setBusy(false);
    }
  }

  async function handleExportTaxCsv(
    format: "standard" | "cointracker" | "koinly",
  ) {
    setError("");
    try {
      const res = await exportTaxCSV(core, format);
      const blob = new Blob([res.csv], { type: "text/csv;charset=utf-8" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = res.filename || `fased-tax-${format}.csv`;
      a.click();
      URL.revokeObjectURL(url);
      setNotice(t("Tax CSV downloaded"));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not export tax CSV");
    }
  }

  async function handlePanicEvacuate(req: {
    destinationVault: string;
    dryRun: boolean;
    reason?: string;
  }): Promise<PanicEvacuateResponse | null> {
    if (req.dryRun) {
      setBusy(true);
      setError("");
      try {
        return await runPanicEvacuate(core, req);
      } finally {
        setBusy(false);
      }
    }
    setBusy(true);
    setError("");
    let result: PanicEvacuateResponse | null = null;
    try {
      await runWithStepUp(
        "panic-evacuate",
        "*",
        async (stepUp) => {
          result = await runPanicEvacuate(core, req, stepUp);
          await loadWallets();
        },
        undefined,
        undefined,
        [
          { label: t("Action"), value: t("Evacuate to Vault") },
          { label: t("Destination"), value: req.destinationVault },
        ],
      );
      return result;
    } finally {
      setBusy(false);
    }
  }

  async function copyAddress() {
    if (!selected) return;
    try {
      await navigator.clipboard.writeText(selected.publicKey);
      setCopiedAddress(true);
      window.setTimeout(() => setCopiedAddress(false), 1400);
    } catch {
      setError(t("Copy failed"));
    }
  }

  const selBalance = selected ? balances[selected.id] : undefined;
  const pendingCount = reviews.filter((r) => r.status === "prepared").length;
  const dailyUsedSol = selected
    ? Number(selected.dailySpentLamports || "0") / 1e9
    : 0;
  const dailyCapSol = selected
    ? Number(
        (selected.role === "mining" &&
          selected.policy.mining?.maxDailySolLamports) ||
          selected.policy.solCap.maxDailyRaw ||
          "0",
      ) / 1e9
    : 0;
  const dailyPct =
    dailyCapSol > 0 ? Math.min(100, (dailyUsedSol / dailyCapSol) * 100) : 0;
  const canSendOrSwap = Boolean(
    selected && selected.role !== "watch" && !selected.policy.frozen,
  );

  return (
    <div className="wallet-workspace">
      <div className="wt-wallets-root">
        {error && (
          <div className="wt-notice-err" role="alert">
            {error}
          </div>
        )}
        {notice && (
          <div className="wt-notice-ok" role="status">
            {notice}
          </div>
        )}

        <div
          className="wt-global-rpc-bar"
          role="region"
          aria-label={t("Workspace Solana RPC")}
        >
          <div className="wt-global-rpc-info">
            <Globe2 size={14} aria-hidden="true" />
            <span className="wt-global-rpc-title">{t("Solana RPC")}</span>
            <span
              className={`wt-global-rpc-dot${defaultRpc?.configured ? " is-ok" : ""}`}
              aria-hidden="true"
            />
            {defaultRpc?.configured ? (
              <>
                <strong className="wt-global-rpc-provider">
                  {rpcProviderLabel(defaultRpc.host)}
                </strong>
                <code className="wt-global-rpc-host f-mono">
                  {(defaultRpc.host || "").replace(/^https?:\/\//, "")}
                </code>
              </>
            ) : (
              <span className="wt-wmeta-note">{t("Not configured")}</span>
            )}
          </div>
          <button
            type="button"
            className="wt-btn-soft"
            disabled={busy}
            onClick={() => setGlobalRpcOpen(true)}
          >
            {t("Configure")}
          </button>
        </div>

        <div className="wt-wlayout">
          <WalletSidebar
            wallets={wallets}
            clusters={clusters}
            venueCount={venueAccounts.length}
            selectedId={
              viewingAll
                ? ALL_WALLETS_ID
                : viewingVenues
                  ? VENUES_VIEW_ID
                  : (selected?.id ?? "")
            }
            balances={balances}
            busy={busy}
            securityPosture={securityPosture}
            ownerPasswordSet={ownerPasswordSet}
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
            onRegisterPasskey={() => void handleRegisterPasskey()}
            onOpenPasswordSetup={() => {
              pendingStepUpRef.current = null;
              setStepUpPassword("");
              setStepUpPasswordConfirm("");
              setStepUpMode("password_setup");
            }}
            onOpenWatchAdd={() => setWatchAddOpen(true)}
            onOpenWatchBackup={() => setWatchBackupOpen(true)}
            onRefreshWatch={() => setWatchRefreshSignal((n) => n + 1)}
            onOpenAddressBook={() => setAddressBookOpen(true)}
            onOpenBridge={() =>
              setBridgeModal({
                open: true,
                account:
                  venueAccounts.find((a) => a.venue === "hyperliquid") ?? null,
              })
            }
            onExportTaxCsv={(fmt) => void handleExportTaxCsv(fmt)}
            onOpenPanicEvacuate={() => setPanicOpen(true)}
            onOpenCreateCluster={() => setCreateClusterOpen(true)}
            onOpenBatchOps={() => setBatchOpsOpen(true)}
            onToggleClusterFreeze={(c) => void handleToggleClusterFreeze(c)}
          />

          <section className="wt-wmain" aria-label={t("Selected wallet")}>
            {viewingVenues ? (
              <VenueAccountsPanel
                core={core}
                accounts={venueAccounts}
                t={t}
                onChanged={setVenueAccounts}
                onOpenBridge={(acct) =>
                  setBridgeModal({ open: true, account: acct ?? null })
                }
              />
            ) : viewingAll ? (
              <AllWalletsOverview
                wallets={wallets}
                balances={balances}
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
            ) : !selected ? (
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
                        tab: "hardware",
                        role: "vault",
                        createdWallet: null,
                      })
                    }
                  >
                    {t("Connect Hardware")}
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
            ) : (
              <>
                {/* Hero Header & Balance Card */}
                <div className="wt-wpanel wt-whero">
                  <div className="wt-whero-top">
                    <div className="wt-whero-id">
                      <h2>{selected.name}</h2>
                      <span
                        className={`wt-role-pill${selected.policy.frozen ? " is-frozen" : selected.role === "vault" ? " is-vault" : selected.role === "agent" ? " is-agent" : selected.role === "mining" ? " is-mining" : ""}`}
                      >
                        {selected.policy.frozen
                          ? t("Frozen")
                          : t(roleLabel(selected.role))}
                      </span>
                      {selected.custody !== "native_signer" && (
                        <span className="f-pill">
                          {t(custodyLabel(selected.custody))}
                        </span>
                      )}
                    </div>

                    <div className="wt-whero-actions">
                      <button
                        type="button"
                        className="wt-btn-soft wt-wrpc-chip"
                        title={selected.rpc.host || t("Change RPC")}
                        onClick={() => setActiveTab("safety")}
                      >
                        <Globe2 size={12} aria-hidden="true" />
                        <span>{rpcProviderLabel(selected.rpc.host)}</span>
                        {selBalance?.latencyMs ? (
                          <span className="f-mono">{`${selBalance.latencyMs}ms`}</span>
                        ) : null}
                      </button>
                      <button
                        type="button"
                        className="f-icon-btn"
                        aria-label={t("Refresh balance")}
                        title={t("Refresh balance")}
                        disabled={busy}
                        onClick={() => void refreshWalletBalance(selected)}
                      >
                        <RefreshCw size={14} aria-hidden="true" />
                      </button>
                      <div className="wt-wmenu-wrap" ref={heroMenuRef}>
                        <button
                          type="button"
                          className="f-icon-btn"
                          aria-label={t("Wallet actions")}
                          title={t("Wallet actions")}
                          aria-haspopup="menu"
                          aria-expanded={heroMenuOpen}
                          disabled={busy}
                          onClick={() => setHeroMenuOpen((v) => !v)}
                        >
                          <MoreHorizontal size={14} aria-hidden="true" />
                        </button>
                        {heroMenuOpen && (
                          <div className="wt-wmenu" role="menu">
                            {selected.custody === "native_signer" && (
                              <button
                                type="button"
                                role="menuitem"
                                onClick={() => {
                                  setHeroMenuOpen(false);
                                  setBackupResult(null);
                                  setBackupOpen(true);
                                }}
                              >
                                {t("Encrypted backup")}
                              </button>
                            )}
                            {rawKeyExportAllowed &&
                              selected.custody === "native_signer" && (
                                <button
                                  type="button"
                                  role="menuitem"
                                  onClick={() => {
                                    setHeroMenuOpen(false);
                                    setExportKeyOpen(true);
                                  }}
                                >
                                  {t("Export Private Key")}
                                </button>
                              )}
                            <button
                              type="button"
                              role="menuitem"
                              onClick={() => {
                                setHeroMenuOpen(false);
                                setActiveTab("safety");
                              }}
                            >
                              {t("RPC & Permissions")}
                            </button>
                            <button
                              type="button"
                              role="menuitem"
                              onClick={() => {
                                setHeroMenuOpen(false);
                                void handleToggleFreeze();
                              }}
                            >
                              {t(
                                selected.policy.frozen
                                  ? "Unfreeze wallet"
                                  : "Freeze wallet",
                              )}
                            </button>
                          </div>
                        )}
                      </div>
                    </div>
                  </div>

                  <div className="wt-whero-mid">
                    <div className="wt-whero-bal">
                      <div className="wt-whero-bal-line">
                        <strong className="f-mono">
                          {selBalance ? `${selBalance.sol} SOL` : "— SOL"}
                        </strong>
                        {selBalance?.totalUsd ? (
                          <span className="wt-whero-usd f-mono">
                            {formatUsdValue(selBalance.totalUsd)}
                          </span>
                        ) : null}
                      </div>
                      <button
                        type="button"
                        className="wt-waddr-btn f-mono"
                        title={selected.publicKey}
                        onClick={() => void copyAddress()}
                      >
                        <span>{shortAddress(selected.publicKey, 8, 8)}</span>
                        {copiedAddress ? (
                          <Check size={12} aria-hidden="true" />
                        ) : (
                          <Copy size={12} aria-hidden="true" />
                        )}
                      </button>
                    </div>

                    <div className="wt-whero-cta">
                      <button
                        type="button"
                        className="wt-btn-soft"
                        onClick={() => setReceiveOpen(true)}
                      >
                        <ArrowDownLeft size={14} aria-hidden="true" />
                        <span>{t("Receive")}</span>
                      </button>
                      {canSendOrSwap && (
                        <>
                          <button
                            type="button"
                            className="wt-btn-soft"
                            onClick={() =>
                              setSendModal({
                                open: true,
                                mode: "send",
                                mint: "",
                                decimals: "9",
                              })
                            }
                          >
                            <ArrowUpRight size={14} aria-hidden="true" />
                            <span>{t("Send")}</span>
                          </button>
                          {selected.role !== "mining" && (
                            <button
                              type="button"
                              className="wt-btn-soft"
                              onClick={() =>
                                setSendModal({
                                  open: true,
                                  mode: "swap",
                                  mint: "",
                                  decimals: "6",
                                })
                              }
                            >
                              <ArrowLeftRight size={14} aria-hidden="true" />
                              <span>{t("Swap")}</span>
                            </button>
                          )}
                        </>
                      )}
                    </div>
                  </div>

                  {dailyCapSol > 0 && (
                    <div className="wt-wusage">
                      <div className="wt-wusage-labels">
                        <span>{t("Daily usage")}</span>
                        <span className="f-mono">
                          {`${formatSolFromLamports(selected.dailySpentLamports)} / ${dailyCapSol.toFixed(2).replace(/\.?0+$/, "")} SOL`}
                        </span>
                      </div>
                      <div className="wt-wusage-track" aria-hidden="true">
                        <div
                          className="wt-wusage-fill"
                          style={{ width: `${dailyPct}%` }}
                        />
                      </div>
                    </div>
                  )}

                  <div
                    className="wt-tabs-underline wt-whero-tabs"
                    role="tablist"
                  >
                    {(
                      [
                        { id: "tokens", label: t("Tokens") },
                        {
                          id: "activity",
                          label:
                            pendingCount > 0
                              ? `${t("Activity")} (${pendingCount})`
                              : t("Activity"),
                        },
                        { id: "safety", label: t("Permissions & Safety") },
                      ] as const
                    ).map((item) => (
                      <button
                        key={item.id}
                        type="button"
                        role="tab"
                        aria-selected={activeTab === item.id}
                        onClick={() => {
                          setActiveTab(item.id);
                          if (item.id === "activity" && selected) {
                            void loadHistory(selected.id);
                          }
                        }}
                      >
                        {item.label}
                      </button>
                    ))}
                  </div>
                </div>

                {/* Active Tab Content */}
                {activeTab === "tokens" ? (
                  <WalletOverviewTab
                    wallet={selected}
                    balance={selBalance}
                    agents={(agents.view?.profiles ?? []).map((p) => ({
                      id: p.id,
                      name: p.name,
                    }))}
                    busy={busy}
                    t={t}
                    onSaveMining={(draft) =>
                      saveMiningSettings(selected, draft)
                    }
                    onActivateMining={() => activateMiningDefaults(selected)}
                    onActivateTrading={(perTx, daily) =>
                      activateTradingDefaults(selected, perTx, daily)
                    }
                    onSaveConnections={(next) =>
                      saveConnections(selected, next)
                    }
                    onOpenMine={() => navigate("mine")}
                    onOpenTrade={() => navigate("trade")}
                    onOpenSafety={() => setActiveTab("safety")}
                    onQuickSendToken={(mint, decimals) =>
                      setSendModal({
                        open: true,
                        mode: "send",
                        mint,
                        decimals: String(decimals),
                      })
                    }
                    onQuickSwapToken={(mint) =>
                      setSendModal({
                        open: true,
                        mode: "swap",
                        mint,
                        decimals: "6",
                      })
                    }
                    onQuickTradeToken={(mint, symbol) => {
                      setTradeSolanaHandoff({
                        walletId: selected.id,
                        walletHandle: selected.handle,
                        mint,
                        symbol,
                      });
                      navigate("trade");
                    }}
                  />
                ) : activeTab === "safety" ? (
                  <WalletLimitsTab
                    core={core}
                    wallet={selected}
                    wallets={wallets}
                    defaultRpc={defaultRpc}
                    balance={selBalance}
                    rawKeyExportAllowed={rawKeyExportAllowed}
                    busy={busy}
                    t={t}
                    onSavePolicy={(pol) => savePolicy(selected, pol)}
                    onSaveRpc={handleSaveRpc}
                    onResetToDefaultRpc={handleResetWalletRpc}
                    onOpenGlobalRpc={() => setGlobalRpcOpen(true)}
                    onTestConnection={() => refreshWalletBalance(selected)}
                    onPlanSweep={handlePlanSweep}
                    onPrepareSweep={handlePrepareSweep}
                    onToggleFreeze={handleToggleFreeze}
                    onOpenBackup={() => {
                      setBackupResult(null);
                      setBackupOpen(true);
                    }}
                    onOpenExportKey={() => setExportKeyOpen(true)}
                    onExportViewingKey={async (wid) => {
                      let out: PrivacyViewingKeyExport | null = null;
                      await runWithStepUp(
                        "export-key",
                        wid,
                        async (stepUp) => {
                          out = await exportPrivacyViewingKey(
                            core,
                            wid,
                            stepUp,
                          );
                        },
                        undefined,
                        undefined,
                        [
                          {
                            label: t("Action"),
                            value: t("Export Read-Only Viewing Key"),
                          },
                        ],
                      );
                      return out;
                    }}
                    onDeleteWallet={handleDeleteWallet}
                  />
                ) : (
                  <WalletActivityTab
                    wallets={wallets}
                    cluster={selected.rpc.cluster}
                    reviews={reviews}
                    ledger={ledger}
                    audit={audit}
                    history={history}
                    busy={busy}
                    t={t}
                    onExecuteReview={async (rv) => {
                      await handleExecuteReview(rv);
                    }}
                    onCheckStatus={handleCheckStatus}
                    onRefreshHistory={() => loadHistory(selected.id)}
                  />
                )}
              </>
            )}

            <WatchAccountsSection
              addOpen={watchAddOpen}
              backupOpen={watchBackupOpen}
              refreshSignal={watchRefreshSignal}
              onCloseAdd={() => setWatchAddOpen(false)}
              onCloseBackup={() => setWatchBackupOpen(false)}
            />
          </section>
        </div>

        {/* On-Demand Modals */}
        {globalRpcOpen && (
          <GlobalRpcModal
            defaultRpc={defaultRpc}
            busy={busy}
            t={t}
            onSave={handleSaveDefaultRpc}
            onClose={() => setGlobalRpcOpen(false)}
          />
        )}

        {createModal.open && (
          <CreateWalletModal
            initialTab={createModal.tab}
            initialRole={createModal.role}
            defaultRpc={defaultRpc}
            createdWallet={createModal.createdWallet}
            busy={busy}
            t={t}
            onClose={() =>
              setCreateModal((p) => ({
                ...p,
                open: false,
                createdWallet: null,
              }))
            }
            onCreateNative={handleCreateNative}
            onAttachExternal={handleAttachExternal}
            onRestoreBackup={handleRestoreBackup}
            onActivateMining={activateMiningDefaults}
            onActivateTrading={(w) => activateTradingDefaults(w)}
            onDetectedProvider={setDetectedProvider}
          />
        )}

        {receiveOpen && selected && (
          <ReceiveModal
            wallet={selected}
            t={t}
            onClose={() => setReceiveOpen(false)}
          />
        )}

        {sendModal.open && selected && (
          <SendSwapModal
            wallet={selected}
            wallets={wallets}
            addressBook={addressBook}
            balance={selBalance}
            initialMode={sendModal.mode}
            initialMint={sendModal.mint}
            initialDecimals={sendModal.decimals}
            busy={busy}
            t={t}
            onClose={() => setSendModal((p) => ({ ...p, open: false }))}
            onCheckAddress={(addr) => checkAddressPoisoning(core, addr)}
            onPrepareSend={async (req) => {
              setBusy(true);
              setError("");
              try {
                const res = await prepareWalletReview(core, selected.id, req);
                await loadActivity(selected.id);
                return res.review;
              } finally {
                setBusy(false);
              }
            }}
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
                const res = await quoteWalletJupiterSwap(core, selected.id, {
                  ...req,
                  prepareReview: true,
                });
                await loadActivity(selected.id);
                return res;
              } finally {
                setBusy(false);
              }
            }}
            onExecuteReview={handleExecuteReview}
          />
        )}

        {exportKeyOpen && selected && rawKeyExportAllowed && (
          <ExportPrivateKeyModal
            wallet={selected}
            revealed={revealedKey}
            busy={busy}
            t={t}
            onRequestReveal={handleRevealPrivateKey}
            onClose={() => {
              setRevealedKey(null);
              setExportKeyOpen(false);
            }}
          />
        )}

        {backupOpen && selected && (
          <BackupModal
            wallet={selected}
            busy={busy}
            result={backupResult}
            t={t}
            onExport={handleExportBackup}
            onClose={() => setBackupOpen(false)}
          />
        )}

        {pendingLoosen && selected && (
          <ConfirmLimitIncreaseModal
            wallet={selected}
            summaryRows={pendingLoosen.summaryRows}
            busy={busy}
            t={t}
            onConfirm={() => void pendingLoosen.run()}
            onClose={() => setPendingLoosen(null)}
          />
        )}

        {addressBookOpen && (
          <AddressBookModal
            core={core}
            entries={addressBook}
            t={t}
            onChanged={setAddressBook}
            onClose={() => setAddressBookOpen(false)}
          />
        )}

        {bridgeModal.open && (
          <HyperliquidBridgeModal
            core={core}
            wallets={wallets}
            defaultAccount={bridgeModal.account}
            t={t}
            onExecuteReview={handleExecuteReview}
            onClose={() => setBridgeModal({ open: false, account: null })}
          />
        )}

        {panicOpen && (
          <EvacuateVaultModal
            wallets={wallets}
            busy={busy}
            t={t}
            onRunPanic={handlePanicEvacuate}
            onClose={() => setPanicOpen(false)}
          />
        )}

        {createClusterOpen && (
          <CreateClusterModal
            busy={busy}
            t={t}
            onCreateCluster={handleCreateCluster}
            onClose={() => setCreateClusterOpen(false)}
          />
        )}

        {batchOpsOpen && (
          <BatchOpsModal
            core={core}
            wallets={wallets}
            clusters={clusters}
            busy={busy}
            t={t}
            onRunDisperse={handleRunBatchDisperse}
            onRunConsolidate={handleRunBatchConsolidate}
            onExecuteReclaimRent={async (req) => {
              let out: RentReclaimResponse | null = null;
              setBusy(true);
              setError("");
              try {
                await runWithStepUp(
                  "execute-batch",
                  "*",
                  async (stepUp) => {
                    out = await scanReclaimRent(
                      core,
                      { ...req, execute: true },
                      stepUp,
                    );
                    await refreshAllBalances();
                  },
                  undefined,
                  undefined,
                  [
                    {
                      label: t("Action"),
                      value: t("Close empty accounts & reclaim SOL"),
                    },
                  ],
                );
                return out;
              } finally {
                setBusy(false);
              }
            }}
            onClose={() => setBatchOpsOpen(false)}
          />
        )}

        <StepUpModal
          mode={stepUpMode}
          summary={stepUpSummary}
          error={stepUpError}
          password={stepUpPassword}
          confirmPassword={stepUpPasswordConfirm}
          securityPosture={securityPosture}
          busy={busy}
          t={t}
          onPasswordChange={(val) => {
            setStepUpPassword(val);
            if (stepUpError) setStepUpError("");
          }}
          onConfirmPasswordChange={(val) => {
            setStepUpPasswordConfirm(val);
            if (stepUpError) setStepUpError("");
          }}
          onSubmit={(e) => void handleSubmitStepUp(e)}
          onSubmitPasskey={() => void handleSubmitPasskeyStepUp()}
          onClose={() => {
            pendingStepUpRef.current = null;
            setStepUpPassword("");
            setStepUpPasswordConfirm("");
            setStepUpSummary([]);
            setStepUpError("");
            setStepUpMode("");
          }}
        />
      </div>
    </div>
  );
}
