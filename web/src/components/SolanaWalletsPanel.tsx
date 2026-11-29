import { useCallback, useEffect, useRef, useState } from "react";
import { CoreError, useCore } from "../core";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import {
  Check,
  Copy,
  Download,
  LockKeyhole,
  RefreshCw,
  Shield,
  ShieldCheck,
  Trash2,
  Wallet,
} from "../icons";
import {
  connectWalletStandardAccount,
  discoverSolanaWalletProviders,
  signWalletStandardTransaction,
} from "../wallet-standard";
import {
  attachExternalWallet,
  checkWalletBalanceV2,
  createNativeWallet,
  deleteWalletV2,
  executeNativeWalletReview,
  exportEncryptedBackupV2,
  isWebAuthnAvailable,
  listWalletActivity,
  listWalletsV2,
  prepareWalletReview,
  quoteWalletJupiterSwap,
  reconcileWalletLedger,
  registerOwnerPasskey,
  requestPasskeyStepUpToken,
  requestStepUpToken,
  restoreEncryptedBackupV2,
  setLocalOwnerPassword,
  setWalletFreeze,
  SOLANA_COMMON_TOKENS,
  submitHardwareSignedReview,
  updateWalletConnections,
  updateWalletPolicy,
  updateWalletRPC,
  type ApprovalMode,
  type AuditEntry,
  type JupiterSwapQuoteResponse,
  type LedgerEntry,
  type WalletBalanceResult,
  type WalletConnections,
  type WalletPolicy,
  type WalletReview,
  type WalletRole,
  type WalletSecurityPosture,
  type WalletV2,
} from "../wallets-v2";
import { Dialog } from "./shared";

type CenterTopTab = "policy" | "connections" | "rpc";
type CenterBottomTab = "reviews" | "ledger" | "audit";
type RightTab = "create" | "hardware" | "send";
type RpcClusterChoice = "mainnet-beta" | "devnet";
type RpcProviderChoice = "helius" | "public" | "custom";

interface RpcFieldState {
  cluster: RpcClusterChoice;
  provider: RpcProviderChoice;
  heliusInput: string;
  customUrl: string;
}

function defaultRpcState(
  cluster: RpcClusterChoice = "mainnet-beta",
  provider: RpcProviderChoice = "helius",
): RpcFieldState {
  return { cluster, provider, heliusInput: "", customUrl: "" };
}

function clearRpcSecrets(state: RpcFieldState): RpcFieldState {
  return { ...state, heliusInput: "", customUrl: "" };
}

function resolveRpcUrl(state: RpcFieldState): string {
  if (state.provider === "public") {
    return state.cluster === "devnet"
      ? "https://api.devnet.solana.com"
      : "https://api.mainnet-beta.solana.com";
  }
  if (state.provider === "helius") {
    const raw = state.heliusInput.trim();
    if (!raw) return "";
    if (/^https?:\/\//i.test(raw)) {
      return raw;
    }
    const host =
      state.cluster === "devnet"
        ? "devnet.helius-rpc.com"
        : "mainnet.helius-rpc.com";
    return `https://${host}/?api-key=${encodeURIComponent(raw)}`;
  }
  return state.customUrl.trim();
}

function SolanaRpcField({
  state,
  onChange,
  t,
  urlLabel = "Solana RPC URL",
}: {
  state: RpcFieldState;
  onChange: (next: RpcFieldState) => void;
  t: (key: string) => string;
  urlLabel?: string;
}) {
  const heliusHost =
    state.cluster === "devnet"
      ? "devnet.helius-rpc.com"
      : "mainnet.helius-rpc.com";

  function handleHeliusInput(val: string) {
    let nextCluster = state.cluster;
    const lower = val.trim().toLowerCase();
    if (lower.startsWith("https://devnet.helius-rpc.com")) {
      nextCluster = "devnet";
    } else if (lower.startsWith("https://mainnet.helius-rpc.com")) {
      nextCluster = "mainnet-beta";
    }
    onChange({ ...state, cluster: nextCluster, heliusInput: val });
  }

  return (
    <>
      <div className="wt-seg" role="group" aria-label="Solana network">
        <button
          type="button"
          aria-pressed={state.cluster === "mainnet-beta"}
          onClick={() => onChange({ ...state, cluster: "mainnet-beta" })}
        >
          Mainnet
        </button>
        <button
          type="button"
          aria-pressed={state.cluster === "devnet"}
          onClick={() => onChange({ ...state, cluster: "devnet" })}
        >
          Devnet
        </button>
      </div>

      <div
        className="wt-preset-chips"
        role="group"
        aria-label={t("RPC Provider")}
      >
        <button
          type="button"
          aria-pressed={state.provider === "helius"}
          onClick={() => onChange({ ...state, provider: "helius" })}
        >
          {t("Helius (Preferred)")}
        </button>
        <button
          type="button"
          aria-pressed={state.provider === "public"}
          onClick={() => onChange({ ...state, provider: "public" })}
        >
          {t("Public Solana")}
        </button>
        <button
          type="button"
          aria-pressed={state.provider === "custom"}
          onClick={() => onChange({ ...state, provider: "custom" })}
        >
          {t("Custom URL")}
        </button>
      </div>

      {state.provider === "helius" ? (
        <label className="wt-field">
          <span>{`${t("Helius API Key")} · ${heliusHost}`}</span>
          <input
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={state.heliusInput}
            onChange={(e) => handleHeliusInput(e.target.value)}
            placeholder={`API key or https://${heliusHost}/?api-key=...`}
            required
          />
        </label>
      ) : state.provider === "public" ? (
        <label className="wt-field">
          <span>{urlLabel}</span>
          <input type="text" readOnly value={resolveRpcUrl(state)} />
        </label>
      ) : (
        <label className="wt-field">
          <span>{urlLabel}</span>
          <input
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={state.customUrl}
            onChange={(e) => onChange({ ...state, customUrl: e.target.value })}
            placeholder={`https://${heliusHost}/?api-key=...`}
            required
          />
        </label>
      )}
    </>
  );
}

const SYSTEM_PROG = "11111111111111111111111111111111";
const COMPUTE_PROG = "ComputeBudget111111111111111111111111111111";
const TOKEN_PROG = "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA";
const ATA_PROG = "ATokenGPvbdGVxr1b2hvZbsiqW5xWH25efTNsLJA8knL";
const JUPITER_V6_PROG = "JUP6LkbZbjS1jKKwapdHNy74zcZ3tLUZoi5QNyVTaV4";

function formatSolFromLamports(raw: string): string {
  const n = Number(raw || "0");
  if (!Number.isFinite(n) || n <= 0) return "0";
  return (n / 1e9).toFixed(4).replace(/\.?0+$/, "");
}

function shortAddr(pk: string): string {
  if (!pk || pk.length < 14) return pk;
  return `${pk.slice(0, 6)}...${pk.slice(-6)}`;
}

export function SolanaWalletsPanel() {
  const { t } = useUI();
  const core = useCore();
  const { agents } = useWorkspace();

  const [wallets, setWallets] = useState<WalletV2[]>([]);
  const [selectedId, setSelectedId] = useState("");
  const [balances, setBalances] = useState<Record<string, WalletBalanceResult>>(
    {},
  );
  const [centerTopTab, setCenterTopTab] = useState<CenterTopTab>("policy");
  const [centerBottomTab, setCenterBottomTab] =
    useState<CenterBottomTab>("reviews");
  const [rightTab, setRightTab] = useState<RightTab>("create");

  const [reviews, setReviews] = useState<WalletReview[]>([]);
  const [ledger, setLedger] = useState<LedgerEntry[]>([]);
  const [audit, setAudit] = useState<AuditEntry[]>([]);

  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [copiedId, setCopiedId] = useState("");

  // Create form state (Native Signer)
  const [createRole, setCreateRole] = useState<WalletRole>(() => {
    try {
      const preset = sessionStorage.getItem("fased:wallets:presetRole");
      if (preset) sessionStorage.removeItem("fased:wallets:presetRole");
      if (
        preset === "mining" ||
        preset === "trading" ||
        preset === "vault" ||
        preset === "agent"
      ) {
        return preset;
      }
    } catch {
      // ignore storage errors
    }
    return "agent";
  });
  const [createName, setCreateName] = useState("");
  const [createRpcState, setCreateRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState(
      createRole === "mining" ? "devnet" : "mainnet-beta",
      "helius",
    ),
  );

  // Hardware / Watch attach state (external custody is restricted to Vault or Watch Only)
  const [hwCustody, setHwCustody] = useState<
    "hardware_standard" | "watch_only"
  >("hardware_standard");
  const [hwName, setHwName] = useState("");
  const [hwPubKey, setHwPubKey] = useState("");
  const [hwRpcState, setHwRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState("mainnet-beta", "helius"),
  );
  const [detectedProvider, setDetectedProvider] = useState("");

  // Send / Swap / Review state
  const [sendAssetMode, setSendAssetMode] = useState<"sol" | "spl" | "swap">(
    "sol",
  );
  const [sendMint, setSendMint] = useState("");
  const [sendDecimals, setSendDecimals] = useState("6");
  const [sendCreateAta, setSendCreateAta] = useState(true);
  const [sendDest, setSendDest] = useState("");
  const [sendAmount, setSendAmount] = useState("0.1");
  const [swapInputMint, setSwapInputMint] = useState(
    SOLANA_COMMON_TOKENS[0].mint,
  );
  const [swapOutputMint, setSwapOutputMint] = useState(
    SOLANA_COMMON_TOKENS[1].mint,
  );
  const [swapSlippageBps, setSwapSlippageBps] = useState("50");
  const [swapQuote, setSwapQuote] = useState<JupiterSwapQuoteResponse | null>(
    null,
  );
  const [activeReview, setActiveReview] = useState<WalletReview | null>(null);

  // Security posture & step-up authorization state
  const [securityPosture, setSecurityPosture] =
    useState<WalletSecurityPosture | null>(null);
  const [ownerPasswordSet, setOwnerPasswordSet] = useState(true);
  const [stepUpModalMode, setStepUpModalMode] = useState<
    "" | "password_setup" | "step_up" | "passkey_register"
  >("");
  const [stepUpPassword, setStepUpPassword] = useState("");
  const [stepUpPasswordConfirm, setStepUpPasswordConfirm] = useState("");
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

  // Policy draft state
  const [polDraft, setPolDraft] = useState<WalletPolicy | null>(null);
  const [solMaxPerTx, setSolMaxPerTx] = useState("0");
  const [solMaxDaily, setSolMaxDaily] = useState("0");
  const [destText, setDestText] = useState("");
  const [progText, setProgText] = useState("");
  const [confirmLoosenModal, setConfirmLoosenModal] = useState(false);

  // Connections draft state
  const [connDraft, setConnDraft] = useState<WalletConnections | null>(null);

  // RPC edit state
  const [editRpcState, setEditRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState("mainnet-beta", "helius"),
  );
  const [editFallbackRpc, setEditFallbackRpc] = useState("");

  // Encrypted Backup / Restore modal state
  const [backupOpen, setBackupOpen] = useState(false);
  const [restoreOpen, setRestoreOpen] = useState(false);
  const [backupPassphrase, setBackupPassphrase] = useState("");
  const [restorePassphrase, setRestorePassphrase] = useState("");
  const [backupResult, setBackupResult] = useState<{
    fingerprint: string;
    filename: string;
  } | null>(null);
  const [restoreArchiveText, setRestoreArchiveText] = useState("");
  const [restoreName, setRestoreName] = useState("");
  const [restoreRpcState, setRestoreRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState("mainnet-beta", "helius"),
  );

  const selected =
    wallets.find((w) => w.id === selectedId) ?? wallets[0] ?? null;

  const loadWallets = useCallback(async () => {
    if (core.mode !== "ready") return;
    try {
      const res = await listWalletsV2(core);
      const list = res.wallets ?? [];
      setWallets(list);
      if (res.security) setSecurityPosture(res.security);
      if (typeof res.ownerPasswordSet === "boolean") {
        setOwnerPasswordSet(res.ownerPasswordSet);
      }
      if (list.length > 0) {
        setSelectedId((prev) =>
          list.some((w) => w.id === prev) ? prev : list[0].id,
        );
      } else {
        setSelectedId("");
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load wallets");
    }
  }, [core.mode, core.request]);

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

  useEffect(() => {
    void loadWallets();
  }, [loadWallets]);

  useEffect(() => {
    if (!selected) {
      setPolDraft(null);
      setConnDraft(null);
      return;
    }
    setPolDraft(selected.policy);
    setSolMaxPerTx(formatSolFromLamports(selected.policy.solCap.maxPerTxRaw));
    setSolMaxDaily(formatSolFromLamports(selected.policy.solCap.maxDailyRaw));
    setDestText((selected.policy.destinations ?? []).join("\n"));
    setProgText((selected.policy.programs ?? []).join("\n"));
    setConnDraft(selected.connections);
    setEditRpcState(
      defaultRpcState(
        selected.rpc.cluster === "devnet" ? "devnet" : "mainnet-beta",
        "helius",
      ),
    );
    setEditFallbackRpc("");
    setActiveReview(null);
    void loadActivity(selected.id);
  }, [
    selected?.id,
    selected?.policy.policyHash,
    selected?.updatedAt,
    loadActivity,
  ]);

  async function refreshBalance(w: WalletV2) {
    setBusy(true);
    setError("");
    try {
      const bal = await checkWalletBalanceV2(core, w.id);
      setBalances((prev) => ({ ...prev, [w.id]: bal }));
    } catch (e) {
      setError(e instanceof Error ? e.message : "Balance query failed");
    } finally {
      setBusy(false);
    }
  }

  async function copyText(id: string, val: string) {
    try {
      await navigator.clipboard.writeText(val);
      setCopiedId(id);
      window.setTimeout(() => setCopiedId(""), 1400);
    } catch {
      setError(t("Copy failed"));
    }
  }

  async function onCreateNative(e: React.FormEvent) {
    e.preventDefault();
    const rpcUrl = resolveRpcUrl(createRpcState);
    if (!rpcUrl) {
      setError("Solana RPC URL or Helius API key required");
      return;
    }
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await createNativeWallet(core, {
        name: createName.trim() || `${createRole} wallet`,
        role: createRole,
        rpcUrl,
      });
      setCreateName("");
      setCreateRpcState((prev) => clearRpcSecrets(prev));
      setSelectedId(res.wallet.id);
      setNotice(
        `${res.wallet.handle} (${res.wallet.rpc.cluster}) created inside signer`,
      );
      await loadWallets();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Create failed");
    } finally {
      setBusy(false);
    }
  }

  async function onConnectWalletStandard() {
    setError("");
    try {
      const available = discoverSolanaWalletProviders();
      const { provider, account } = await connectWalletStandardAccount(
        available[0]?.name,
      );
      setDetectedProvider(provider.name);
      setHwPubKey(account.address);
      if (!hwName.trim()) {
        setHwName(`${provider.name} Vault`);
      }
      setNotice(`Connected ${provider.name} (${shortAddr(account.address)})`);
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : "Wallet Standard connection failed",
      );
    }
  }

  async function onAttachExternal(e: React.FormEvent) {
    e.preventDefault();
    const rpcUrl = resolveRpcUrl(hwRpcState);
    if (!rpcUrl) {
      setError("Solana RPC URL or Helius API key required");
      return;
    }
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await attachExternalWallet(core, {
        custody: hwCustody,
        name:
          hwName.trim() ||
          (hwCustody === "watch_only" ? "Watch Wallet" : "Hardware Vault"),
        role: hwCustody === "watch_only" ? "watch" : "vault",
        publicKey: hwPubKey.trim(),
        rpcUrl,
      });
      setHwName("");
      setHwPubKey("");
      setHwRpcState((prev) => clearRpcSecrets(prev));
      setSelectedId(res.wallet.id);
      setNotice(`${res.wallet.handle} attached`);
      await loadWallets();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Attach failed");
    } finally {
      setBusy(false);
    }
  }

  function buildEditedPolicy(): WalletPolicy | null {
    if (!polDraft) return null;
    const perTxLamports = Math.max(
      0,
      Math.round((Number(solMaxPerTx) || 0) * 1e9),
    );
    const dailyLamports = Math.max(
      0,
      Math.round((Number(solMaxDaily) || 0) * 1e9),
    );
    return {
      ...polDraft,
      solCap: {
        ...polDraft.solCap,
        maxPerTxRaw: String(perTxLamports),
        maxDailyRaw: String(dailyLamports),
      },
      destinations: destText
        .split(/[\n,]+/)
        .map((s) => s.trim())
        .filter(Boolean),
      programs: progText
        .split(/[\n,]+/)
        .map((s) => s.trim())
        .filter(Boolean),
    };
  }

  async function runWithStepUp(
    action: string,
    walletId: string,
    fn: (stepUpToken?: string) => Promise<void>,
    initialToken?: string,
    bindingDigest?: string,
    summary?: { label: string; value: string; mono?: boolean }[],
  ): Promise<void> {
    try {
      await fn(initialToken || undefined);
    } catch (err) {
      if (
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
          rows.push({ label: "Digest", value: effectiveDigest, mono: true });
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
        setStepUpSummary(rows);
        setStepUpModalMode(
          err.code === "owner_password_required" ? "password_setup" : "step_up",
        );
        return;
      }
      throw err;
    }
  }

  async function onSubmitPasskeyStepUp() {
    const pending = pendingStepUpRef.current;
    if (!pending) return;
    setBusy(true);
    setError("");
    try {
      const res = await requestPasskeyStepUpToken(
        core,
        pending.action,
        pending.walletId,
        pending.bindingDigest ?? "",
      );
      pendingStepUpRef.current = null;
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setStepUpSummary([]);
      setStepUpModalMode("");
      await runWithStepUp(
        pending.action,
        pending.walletId,
        pending.fn,
        res.stepUpToken,
        pending.bindingDigest,
        pending.summary,
      );
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Passkey authorization failed",
      );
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
      setNotice(`Passkey registered (${res.passkey.label})`);
      await loadWallets();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Passkey registration failed",
      );
    } finally {
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setBusy(false);
    }
  }

  async function onRegisterPasskey() {
    if (!isWebAuthnAvailable()) {
      setError("Passkeys require localhost or HTTPS");
      return;
    }
    if (ownerPasswordSet) {
      pendingStepUpRef.current = null;
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setStepUpSummary([{ label: "Action", value: "Register FIDO2 Passkey" }]);
      setStepUpModalMode("passkey_register");
      return;
    }
    await completePasskeyRegistration();
  }

  async function onSubmitStepUp(e: React.FormEvent) {
    e.preventDefault();
    const pw = stepUpPassword;
    const mode = stepUpModalMode;
    if (mode === "password_setup" && pw !== stepUpPasswordConfirm) {
      setError("Passwords do not match");
      return;
    }
    if (mode === "passkey_register") {
      setStepUpPassword("");
      setStepUpModalMode("");
      setStepUpSummary([]);
      await completePasskeyRegistration(pw);
      return;
    }
    setBusy(true);
    setError("");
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
      pendingStepUpRef.current = null;
      setStepUpModalMode("");
      setStepUpSummary([]);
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
        setNotice("Owner authorization configured");
        await loadWallets();
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Authorization failed");
    } finally {
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setBusy(false);
    }
  }

  async function submitPolicySave(confirmLoosen: boolean) {
    if (!selected) return;
    const nextPol = buildEditedPolicy();
    if (!nextPol) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await runWithStepUp("policy", selected.id, async (stepUp) => {
        await updateWalletPolicy(
          core,
          selected.id,
          {
            policy: nextPol,
            confirmLoosen,
            expectedPolicyHash: selected.policy.policyHash,
          },
          stepUp,
        );
        setConfirmLoosenModal(false);
        setNotice("Wallet policy updated");
        await loadWallets();
      });
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Policy update failed";
      if (!confirmLoosen && msg.toLowerCase().includes("confirmation")) {
        setConfirmLoosenModal(true);
      } else {
        setError(msg);
      }
    } finally {
      setBusy(false);
    }
  }

  async function onSaveConnections() {
    if (!selected || !connDraft) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await runWithStepUp("connections", selected.id, async (stepUp) => {
        await updateWalletConnections(core, selected.id, connDraft, stepUp);
        setNotice("Wallet module connections saved");
        await loadWallets();
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Connections failed");
    } finally {
      setBusy(false);
    }
  }

  async function onSaveRPC(e: React.FormEvent) {
    e.preventDefault();
    if (!selected) return;
    const primaryUrl = resolveRpcUrl(editRpcState);
    if (!primaryUrl) {
      setError("Primary Solana RPC URL or Helius API key required");
      return;
    }
    const fallbackUrl = editFallbackRpc.trim();
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await runWithStepUp("rpc", selected.id, async (stepUp) => {
        const res = await updateWalletRPC(
          core,
          selected.id,
          primaryUrl,
          fallbackUrl,
          stepUp,
        );
        setEditRpcState((prev) => clearRpcSecrets(prev));
        setEditFallbackRpc("");
        setNotice(
          `RPC verified (${res.wallet.rpc.cluster} · ${res.wallet.rpc.host})`,
        );
        await loadWallets();
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : "RPC verification failed");
    } finally {
      setBusy(false);
    }
  }

  async function onPrepareSend(e: React.FormEvent) {
    e.preventDefault();
    if (!selected) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      if (sendAssetMode === "swap") {
        const res = await quoteWalletJupiterSwap(core, selected.id, {
          inputMint: swapInputMint.trim(),
          outputMint: swapOutputMint.trim(),
          amountHuman: sendAmount.trim(),
          slippageBps: Number(swapSlippageBps || "50"),
          prepareReview: true,
        });
        setSwapQuote(res);
        if (res.review) {
          setActiveReview(res.review);
        }
        await loadActivity(selected.id);
      } else {
        const res = await prepareWalletReview(core, selected.id, {
          operation:
            sendAssetMode === "spl"
              ? "solana.splTransferChecked"
              : "solana.nativeTransfer",
          destination: sendDest.trim(),
          amountHuman: sendAmount.trim(),
          mint: sendAssetMode === "spl" ? sendMint.trim() : undefined,
          decimals:
            sendAssetMode === "spl" ? Number(sendDecimals || "6") : undefined,
          createDestAta: sendAssetMode === "spl" ? sendCreateAta : undefined,
        });
        setActiveReview(res.review);
        await loadActivity(selected.id);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Review failed");
    } finally {
      setBusy(false);
    }
  }

  async function onFetchSwapQuote() {
    if (!selected) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await quoteWalletJupiterSwap(core, selected.id, {
        inputMint: swapInputMint.trim(),
        outputMint: swapOutputMint.trim(),
        amountHuman: sendAmount.trim(),
        slippageBps: Number(swapSlippageBps || "50"),
        prepareReview: false,
      });
      setSwapQuote(res);
    } catch (err) {
      setSwapQuote(null);
      setError(err instanceof Error ? err.message : "Jupiter quote failed");
    } finally {
      setBusy(false);
    }
  }

  async function onExecuteReview(rev: WalletReview) {
    if (!selected) return;
    if (!rev.simulationOk) {
      setError(rev.simulationError || "Simulation failed; execution blocked");
      return;
    }
    setBusy(true);
    setError("");
    setNotice("");
    const summary: { label: string; value: string; mono?: boolean }[] = [
      {
        label: "Wallet",
        value: `${selected.handle} (${selected.publicKey})`,
        mono: true,
      },
      { label: "Operation", value: rev.operation, mono: true },
      { label: "Destination", value: rev.destination, mono: true },
      {
        label: "Amount",
        value: `${rev.amountHuman} ${rev.symbol || "SOL"} (${rev.amountRaw} atomic)`,
        mono: true,
      },
      {
        label: "Est. Fee",
        value: `${rev.estimatedFeeLamports} lamports`,
        mono: true,
      },
      ...(rev.mint ? [{ label: "Mint", value: rev.mint, mono: true }] : []),
      { label: "Programs", value: (rev.programs ?? []).join(", "), mono: true },
      { label: "Tx Digest", value: rev.txDigest, mono: true },
      {
        label: "Expires",
        value: new Date(rev.expiresAt * 1000).toLocaleTimeString(),
      },
    ];
    try {
      if (rev.custody === "hardware_standard") {
        const signedB64 = await signWalletStandardTransaction({
          unsignedTxBase64: rev.unsignedTxBase64,
          expectedAddress: selected.publicKey,
          cluster: selected.rpc.cluster,
          preferredWalletName: detectedProvider || undefined,
        });
        const out = await submitHardwareSignedReview(
          core,
          selected.id,
          rev.id,
          signedB64,
        );
        setNotice(
          `Broadcast ${out.entry.state} · sig=${out.entry.txSignature ?? ""}`,
        );
        setActiveReview(null);
        await Promise.all([loadWallets(), loadActivity(selected.id)]);
      } else {
        await runWithStepUp(
          "execute",
          selected.id,
          async (stepUp) => {
            const out = await executeNativeWalletReview(
              core,
              selected.id,
              rev.id,
              stepUp,
            );
            setNotice(
              `Signer executed (${out.entry.state}) · sig=${out.entry.txSignature ?? ""}`,
            );
            setActiveReview(null);
            await Promise.all([loadWallets(), loadActivity(selected.id)]);
          },
          undefined,
          rev.txDigest,
          summary,
        );
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Execution failed");
      await loadActivity(selected.id);
    } finally {
      setBusy(false);
    }
  }

  async function onReconcile(entry: LedgerEntry) {
    if (!selected) return;
    setBusy(true);
    setError("");
    try {
      const out = await reconcileWalletLedger(core, selected.id, entry.id);
      setNotice(`Reconciled ${out.entry.id} -> ${out.entry.state}`);
      await Promise.all([loadWallets(), loadActivity(selected.id)]);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Reconcile failed");
    } finally {
      setBusy(false);
    }
  }

  async function onToggleFreeze() {
    if (!selected) return;
    setBusy(true);
    setError("");
    const willFreeze = !selected.policy.frozen;
    try {
      if (willFreeze) {
        await setWalletFreeze(core, selected.id, true, "Owner freeze");
        await loadWallets();
      } else {
        await runWithStepUp("unfreeze", selected.id, async (stepUp) => {
          await setWalletFreeze(core, selected.id, false, "", stepUp);
          await loadWallets();
        });
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Freeze update failed");
    } finally {
      setBusy(false);
    }
  }

  async function onExportBackup(e: React.FormEvent) {
    e.preventDefault();
    if (!selected) return;
    const pw = backupPassphrase;
    setBusy(true);
    setError("");
    try {
      await runWithStepUp("backup", selected.id, async (stepUp) => {
        const res = await exportEncryptedBackupV2(
          core,
          selected.id,
          pw,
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
      setBackupPassphrase("");
      setBusy(false);
    }
  }

  async function onRestoreBackup(e: React.FormEvent) {
    e.preventDefault();
    const rpcUrl = resolveRpcUrl(restoreRpcState);
    if (!rpcUrl) {
      setError("Solana RPC URL or Helius API key required");
      return;
    }
    const pw = restorePassphrase;
    const rawArchive = restoreArchiveText;
    setBusy(true);
    setError("");
    try {
      const parsed = JSON.parse(rawArchive);
      await runWithStepUp("restore", "*", async (stepUp) => {
        const res = await restoreEncryptedBackupV2(
          core,
          {
            archive: parsed,
            passphrase: pw,
            name: restoreName.trim(),
            rpcUrl,
          },
          stepUp,
        );
        setRestoreRpcState((prev) => clearRpcSecrets(prev));
        setRestoreOpen(false);
        setSelectedId(res.wallet.id);
        setNotice(`Restored ${res.wallet.handle}`);
        await loadWallets();
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Restore failed");
    } finally {
      setRestorePassphrase("");
      setRestoreArchiveText("");
      setBusy(false);
    }
  }

  const selBalance = selected ? balances[selected.id] : undefined;
  const vaultLocked = selected?.role === "vault" || selected?.role === "watch";

  return (
    <div className="wt-wallets-shell">
      {error && <div className="wt-notice-err">{error}</div>}
      {notice && <div className="wt-notice-ok">{notice}</div>}

      <div className="wt-wallets-grid">
        {/* LEFT RAIL (232px) — Switcher, Identity, 2x2 KPIs, Backup/Freeze */}
        <aside className="wt-wpanel" aria-label={t("Wallets")}>
          <div className="wt-whead">
            <h1>{t("Wallets")}</h1>
            <button
              type="button"
              className="wt-btn-soft"
              onClick={() => {
                setRestoreOpen(true);
                setError("");
              }}
            >
              {t("Restore Backup")}
            </button>
          </div>

          {(securityPosture?.passkeyEnabled ||
            isWebAuthnAvailable() ||
            !ownerPasswordSet) && (
            <div className="wt-posture-row">
              {securityPosture?.passkeyEnabled ? (
                <span className="wt-posture-pill is-ok">
                  {`Passkey (${securityPosture.passkeyCount ?? 1})`}
                </span>
              ) : (
                isWebAuthnAvailable() && (
                  <button
                    type="button"
                    className="wt-btn-soft"
                    disabled={busy}
                    onClick={() => void onRegisterPasskey()}
                  >
                    {t("Passkey")}
                  </button>
                )
              )}
              {!ownerPasswordSet && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => {
                    pendingStepUpRef.current = null;
                    setStepUpPassword("");
                    setStepUpModalMode("password_setup");
                  }}
                >
                  {t("Set Owner Password")}
                </button>
              )}
            </div>
          )}

          <div className="wt-wallet-list">
            {wallets.length === 0 ? (
              <div className="wt-cluster-line">
                <span className="wt-dot is-off" />
                <span>{t("No wallets")}</span>
              </div>
            ) : (
              wallets.map((w) => (
                <button
                  key={w.id}
                  type="button"
                  className={`wt-wallet-item${selected?.id === w.id ? " is-selected" : ""}`}
                  onClick={() => setSelectedId(w.id)}
                >
                  <span className="wt-wallet-item-name">
                    <Wallet size={14} aria-hidden="true" />
                    <span>{w.name}</span>
                  </span>
                  <span
                    className={`wt-role-pill${w.policy.frozen ? " is-frozen" : w.role === "vault" ? " is-vault" : w.role === "agent" ? " is-agent" : w.role === "mining" ? " is-mining" : ""}`}
                  >
                    {w.policy.frozen ? "FROZEN" : w.role}
                  </span>
                </button>
              ))
            )}
          </div>

          {selected && (
            <>
              <div className="wt-cluster-line">
                <span
                  className={`wt-dot${selected.policy.frozen ? " is-danger" : ""}`}
                />
                <span>
                  {selected.rpc.cluster || "unverified"} ·{" "}
                  {selected.custody === "hardware_standard"
                    ? "Hardware"
                    : selected.custody === "watch_only"
                      ? "Watch Only"
                      : "Fased Wallet"}
                </span>
              </div>

              <div className="wt-addr-row">
                <code title={selected.publicKey}>
                  {shortAddr(selected.publicKey)}
                </code>
                <button
                  type="button"
                  className="wt-btn-soft"
                  aria-label={t("Copy")}
                  onClick={() => copyText(selected.id, selected.publicKey)}
                >
                  {copiedId === selected.id ? (
                    <Check size={12} aria-hidden="true" />
                  ) : (
                    <Copy size={12} aria-hidden="true" />
                  )}
                </button>
              </div>

              <div className="wt-kpi-grid">
                <div className="wt-kpi-box">
                  <span>SOL</span>
                  <strong>{selBalance ? selBalance.sol : "—"}</strong>
                </div>
                <div className="wt-kpi-box">
                  <span>Daily Used</span>
                  <strong>
                    {formatSolFromLamports(selected.dailySpentLamports)}
                  </strong>
                </div>
                <div className="wt-kpi-box">
                  <span>Daily Cap</span>
                  <strong>
                    {formatSolFromLamports(selected.policy.solCap.maxDailyRaw)}
                  </strong>
                </div>
                <div className="wt-kpi-box">
                  <span>Policy</span>
                  <strong>{`v${selected.policy.version}`}</strong>
                </div>
              </div>

              {(selBalance?.tokens ?? []).length > 0 && (
                <div className="wt-preset-chips">
                  {(selBalance?.tokens ?? []).map((tb) => {
                    const known = SOLANA_COMMON_TOKENS.find(
                      (k) => k.mint === tb.mint,
                    );
                    const lbl = known?.symbol ?? shortAddr(tb.mint);
                    return (
                      <button
                        key={tb.mint}
                        type="button"
                        title={tb.mint}
                        onClick={() => {
                          setRightTab("send");
                          setSendAssetMode("spl");
                          setSendMint(tb.mint);
                          setSendDecimals(String(tb.decimals));
                          setSwapInputMint(tb.mint);
                        }}
                      >
                        {`${lbl} ${tb.amountHuman}`}
                      </button>
                    );
                  })}
                </div>
              )}

              <div className="wt-rail-btns">
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy}
                  onClick={() => refreshBalance(selected)}
                >
                  <RefreshCw size={12} aria-hidden="true" />
                  <span>{t("Balance")}</span>
                </button>
                <button
                  type="button"
                  className={`wt-btn-soft${selected.policy.frozen ? "" : " is-danger"}`}
                  disabled={busy}
                  onClick={onToggleFreeze}
                >
                  <LockKeyhole size={12} aria-hidden="true" />
                  <span>
                    {t(selected.policy.frozen ? "Unfreeze" : "Freeze")}
                  </span>
                </button>
                {selected.custody === "native_signer" && (
                  <button
                    type="button"
                    className="wt-btn-soft is-span2"
                    disabled={busy}
                    onClick={() => {
                      setBackupResult(null);
                      setBackupOpen(true);
                    }}
                  >
                    <Download size={12} aria-hidden="true" />
                    <span>{t("Encrypted Backup")}</span>
                  </button>
                )}
                <button
                  type="button"
                  className="wt-btn-soft is-danger is-span2"
                  disabled={busy}
                  onClick={async () => {
                    try {
                      await runWithStepUp(
                        "delete",
                        selected.id,
                        async (stepUp) => {
                          await deleteWalletV2(core, selected.id, stepUp);
                          await loadWallets();
                        },
                      );
                    } catch (e) {
                      setError(
                        e instanceof Error ? e.message : "Delete failed",
                      );
                    }
                  }}
                >
                  <Trash2 size={12} aria-hidden="true" />
                  <span>{t("Remove")}</span>
                </button>
              </div>
            </>
          )}
        </aside>

        {/* CENTER COLUMN (1fr) — Top Policy/Connections/RPC + Bottom Reviews/Ledger/Audit */}
        <section className="wt-wcenter">
          <div className="wt-wpanel">
            <div className="wt-wtabs" role="tablist">
              {(
                [
                  { id: "policy", label: "Policy & Caps" },
                  { id: "connections", label: "Connections" },
                  { id: "rpc", label: "RPC & Network" },
                ] as const
              ).map((tb) => (
                <button
                  key={tb.id}
                  type="button"
                  role="tab"
                  aria-selected={centerTopTab === tb.id}
                  onClick={() => setCenterTopTab(tb.id)}
                >
                  {t(tb.label)}
                </button>
              ))}
            </div>

            {!selected || !polDraft || !connDraft ? (
              <div className="wt-cluster-line">
                {t(
                  "Create a wallet in the right panel to configure policy & RPC.",
                )}
              </div>
            ) : centerTopTab === "policy" ? (
              <div className="wt-form-stack">
                <div className="wt-preset-chips">
                  {(selected.role === "mining"
                    ? [
                        { id: "mining.wen.commit", label: "Mine" },
                        { id: "mining.wen.reveal", label: "Reveal" },
                        { id: "mining.wen.claim", label: "Claim SOL" },
                        { id: "mining.wen.claim_sat", label: "Claim SAT" },
                        { id: "mining.wen.claim_btc", label: "Claim BTC" },
                        { id: "mining.wen.session", label: "Auto Sessions" },
                        { id: "mining.wen.stake", label: "Stake" },
                        {
                          id: "mining.wen.activate_stake",
                          label: "Activate Stake",
                        },
                        { id: "mining.wen.unstake", label: "Unstake" },
                        {
                          id: "mining.wen.claim_staking",
                          label: "Claim Staking",
                        },
                      ]
                    : [
                        { id: "solana.nativeTransfer", label: "Send SOL" },
                        {
                          id: "solana.splTransferChecked",
                          label: "Send Tokens",
                        },
                        { id: "jupiter.swap", label: "Swap" },
                        { id: "jupiter.trigger", label: "Limit Orders" },
                        { id: "trade.order", label: "Trade" },
                      ]
                  ).map(({ id: op, label }) => {
                    const on = polDraft.operations.includes(op);
                    return (
                      <button
                        key={op}
                        type="button"
                        aria-pressed={on}
                        disabled={vaultLocked && op === "trade.order"}
                        onClick={() =>
                          setPolDraft({
                            ...polDraft,
                            operations: on
                              ? polDraft.operations.filter((x) => x !== op)
                              : [...polDraft.operations, op],
                          })
                        }
                      >
                        {label}
                      </button>
                    );
                  })}
                </div>

                <div className="wt-tile-grid">
                  {(
                    [
                      { id: "manual_review", label: "Manual Review" },
                      { id: "semi_auto", label: "Semi-Auto" },
                      { id: "bounded_auto", label: "Bounded Auto" },
                    ] as const
                  ).map((m) => (
                    <button
                      key={m.id}
                      type="button"
                      aria-pressed={polDraft.approvalMode === m.id}
                      disabled={vaultLocked && m.id !== "manual_review"}
                      onClick={() =>
                        setPolDraft({
                          ...polDraft,
                          approvalMode: m.id as ApprovalMode,
                        })
                      }
                    >
                      {t(m.label)}
                    </button>
                  ))}
                </div>

                <div className="wt-policy-grid">
                  <label className="wt-field">
                    <span>SOL Max / Tx</span>
                    <input
                      value={solMaxPerTx}
                      onChange={(e) => setSolMaxPerTx(e.target.value)}
                    />
                  </label>
                  <label className="wt-field">
                    <span>SOL Daily Cap</span>
                    <input
                      value={solMaxDaily}
                      onChange={(e) => setSolMaxDaily(e.target.value)}
                    />
                  </label>
                </div>

                <div className="wt-policy-grid">
                  <label className="wt-field">
                    <span>Allowed Destinations (@wallet:id or Base58)</span>
                    <textarea
                      rows={2}
                      value={destText}
                      onChange={(e) => setDestText(e.target.value)}
                      placeholder="@wallet:vault or Base58"
                    />
                  </label>
                  <label className="wt-field">
                    <span>Allowed Program IDs</span>
                    <textarea
                      rows={2}
                      value={progText}
                      onChange={(e) => setProgText(e.target.value)}
                      placeholder={`${SYSTEM_PROG}`}
                    />
                  </label>
                </div>

                <div className="wt-preset-chips">
                  <button
                    type="button"
                    onClick={() =>
                      setProgText(
                        [SYSTEM_PROG, COMPUTE_PROG, TOKEN_PROG, ATA_PROG].join(
                          "\n",
                        ),
                      )
                    }
                  >
                    + Core Solana Programs
                  </button>
                  <button
                    type="button"
                    onClick={() =>
                      setProgText((prev) =>
                        prev.includes(JUPITER_V6_PROG)
                          ? prev
                          : [
                              prev ||
                                [
                                  SYSTEM_PROG,
                                  COMPUTE_PROG,
                                  TOKEN_PROG,
                                  ATA_PROG,
                                ].join("\n"),
                              JUPITER_V6_PROG,
                            ]
                              .filter(Boolean)
                              .join("\n"),
                      )
                    }
                  >
                    + Jupiter v6
                  </button>
                  {wallets
                    .filter((w) => w.id !== selected.id)
                    .map((w) => (
                      <button
                        key={w.id}
                        type="button"
                        onClick={() =>
                          setDestText((prev) =>
                            prev ? `${prev}\n${w.handle}` : w.handle,
                          )
                        }
                      >
                        + {w.handle}
                      </button>
                    ))}
                </div>

                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy}
                  onClick={() => submitPolicySave(false)}
                >
                  <ShieldCheck size={14} aria-hidden="true" />
                  <span>{`Apply Policy (hash ${selected.policy.policyHash.slice(0, 8)})`}</span>
                </button>
              </div>
            ) : centerTopTab === "connections" ? (
              <div className="wt-form-stack">
                <div className="wt-toggle-list">
                  <label className="wt-toggle-row">
                    <span>#trade Manual Orders</span>
                    <input
                      type="checkbox"
                      checked={connDraft.allowTradeManual}
                      disabled={selected.role === "watch"}
                      onChange={(e) =>
                        setConnDraft({
                          ...connDraft,
                          allowTradeManual: e.target.checked,
                        })
                      }
                    />
                  </label>
                  <label className="wt-toggle-row">
                    <span>Automated Bots & Tasks (Agentic Auto)</span>
                    <input
                      type="checkbox"
                      checked={connDraft.allowTradeBots}
                      disabled={vaultLocked}
                      onChange={(e) =>
                        setConnDraft({
                          ...connDraft,
                          allowTradeBots: e.target.checked,
                        })
                      }
                    />
                  </label>
                  <label className="wt-toggle-row">
                    <span>Default Agent Wallet</span>
                    <input
                      type="checkbox"
                      checked={connDraft.defaultAgentWallet}
                      disabled={vaultLocked}
                      onChange={(e) =>
                        setConnDraft({
                          ...connDraft,
                          defaultAgentWallet: e.target.checked,
                        })
                      }
                    />
                  </label>
                </div>

                <div className="wt-field">
                  <span>Assigned Agents</span>
                  <div className="wt-preset-chips">
                    {(agents.view?.profiles ?? []).map((ag) => {
                      const on = connDraft.agentIds.includes(ag.id);
                      return (
                        <button
                          key={ag.id}
                          type="button"
                          aria-pressed={on}
                          disabled={vaultLocked}
                          onClick={() =>
                            setConnDraft({
                              ...connDraft,
                              agentIds: on
                                ? connDraft.agentIds.filter((x) => x !== ag.id)
                                : [...connDraft.agentIds, ag.id],
                            })
                          }
                        >
                          {ag.name}
                        </button>
                      );
                    })}
                  </div>
                </div>

                <div className="wt-field">
                  <span>Allowed Trading Venues</span>
                  <div className="wt-preset-chips">
                    {[
                      "solana",
                      "hyperliquid",
                      "lighter",
                      "polymarket",
                      "kalshi",
                    ].map((v) => {
                      const on = connDraft.allowedVenues.includes(v);
                      return (
                        <button
                          key={v}
                          type="button"
                          aria-pressed={on}
                          disabled={selected.role === "watch"}
                          onClick={() =>
                            setConnDraft({
                              ...connDraft,
                              allowedVenues: on
                                ? connDraft.allowedVenues.filter((x) => x !== v)
                                : [...connDraft.allowedVenues, v],
                            })
                          }
                        >
                          {v}
                        </button>
                      );
                    })}
                  </div>
                </div>

                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy}
                  onClick={onSaveConnections}
                >
                  {t("Save")}
                </button>
              </div>
            ) : (
              <form className="wt-form-stack" onSubmit={onSaveRPC}>
                <div className="wt-kpi-grid">
                  <div className="wt-kpi-box">
                    <span>Active Execution Host</span>
                    <strong>{selected.rpc.host || "—"}</strong>
                  </div>
                  <div className="wt-kpi-box">
                    <span>Pinned Genesis / Witness</span>
                    <strong>{`${selected.rpc.cluster} (${selected.rpc.witnessStatus})`}</strong>
                  </div>
                </div>

                <SolanaRpcField
                  state={editRpcState}
                  onChange={setEditRpcState}
                  t={t}
                  urlLabel="Primary Execution Solana RPC"
                />

                <label className="wt-field">
                  <span>Optional Distinct Fallback RPC</span>
                  <input
                    type="password"
                    autoComplete="off"
                    spellCheck={false}
                    value={editFallbackRpc}
                    onChange={(e) => setEditFallbackRpc(e.target.value)}
                    placeholder="https://..."
                  />
                </label>

                <button type="submit" className="wt-btn-soft" disabled={busy}>
                  {t("Verify Genesis & Save")}
                </button>
              </form>
            )}
          </div>

          <div className="wt-wpanel">
            <div className="wt-wtabs" role="tablist">
              {(
                [
                  { id: "reviews", label: "Pending Reviews" },
                  { id: "ledger", label: "Transactions" },
                  { id: "audit", label: "Audit Log" },
                ] as const
              ).map((tb) => (
                <button
                  key={tb.id}
                  type="button"
                  role="tab"
                  aria-selected={centerBottomTab === tb.id}
                  onClick={() => setCenterBottomTab(tb.id)}
                >
                  {t(tb.label)}
                </button>
              ))}
            </div>

            <div className="wt-table-scroll">
              {centerBottomTab === "reviews" ? (
                <table className="wt-table">
                  <thead>
                    <tr>
                      <th>Time</th>
                      <th>Destination</th>
                      <th>Amount</th>
                      <th>Status</th>
                      <th>Action</th>
                    </tr>
                  </thead>
                  <tbody>
                    {reviews.length === 0 ? (
                      <tr>
                        <td colSpan={5}>{t("None")}</td>
                      </tr>
                    ) : (
                      reviews.map((rv) => (
                        <tr key={rv.id}>
                          <td>
                            {new Date(rv.createdAt * 1000).toLocaleTimeString()}
                          </td>
                          <td title={rv.destination}>
                            <code className="mono">{rv.destination}</code>
                          </td>
                          <td>{`${rv.amountHuman} ${rv.symbol || "SOL"}`}</td>
                          <td>{rv.simulationOk ? rv.status : "sim_failed"}</td>
                          <td>
                            {rv.status === "prepared" && (
                              <button
                                type="button"
                                className="wt-btn-soft"
                                disabled={busy || !rv.simulationOk}
                                onClick={() => onExecuteReview(rv)}
                              >
                                {t(
                                  rv.custody === "hardware_standard"
                                    ? "Sign on Hardware"
                                    : "Approve & Execute",
                                )}
                              </button>
                            )}
                          </td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              ) : centerBottomTab === "ledger" ? (
                <table className="wt-table">
                  <thead>
                    <tr>
                      <th>Time</th>
                      <th>Destination</th>
                      <th>State</th>
                      <th>Signature / Action</th>
                    </tr>
                  </thead>
                  <tbody>
                    {ledger.length === 0 ? (
                      <tr>
                        <td colSpan={4}>{t("None")}</td>
                      </tr>
                    ) : (
                      ledger.map((le) => (
                        <tr key={le.id}>
                          <td>
                            {new Date(le.createdAt * 1000).toLocaleTimeString()}
                          </td>
                          <td>{shortAddr(le.destination)}</td>
                          <td>{le.state}</td>
                          <td>
                            {le.state === "broadcast" ||
                            le.state === "unknown" ? (
                              <button
                                type="button"
                                className="wt-btn-soft"
                                disabled={busy}
                                onClick={() => onReconcile(le)}
                              >
                                {t("Reconcile")}
                              </button>
                            ) : (
                              shortAddr(le.txSignature || le.id)
                            )}
                          </td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              ) : (
                <table className="wt-table">
                  <thead>
                    <tr>
                      <th>Time</th>
                      <th>Action</th>
                      <th>Summary</th>
                    </tr>
                  </thead>
                  <tbody>
                    {audit.length === 0 ? (
                      <tr>
                        <td colSpan={3}>{t("None")}</td>
                      </tr>
                    ) : (
                      audit.map((a) => (
                        <tr key={a.id}>
                          <td>
                            {new Date(a.timestamp * 1000).toLocaleTimeString()}
                          </td>
                          <td>{a.action}</td>
                          <td>{a.summary}</td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              )}
            </div>
          </div>
        </section>

        {/* RIGHT RAIL (334px) — WEN Action Composer (Create / External Vault / Send & Review) */}
        <aside className="wt-wpanel">
          <div className="wt-wtabs" role="tablist">
            {(
              [
                { id: "create", label: "Create" },
                { id: "hardware", label: "External Vault" },
                { id: "send", label: "Send" },
              ] as const
            ).map((tb) => (
              <button
                key={tb.id}
                type="button"
                role="tab"
                aria-selected={rightTab === tb.id}
                onClick={() => setRightTab(tb.id)}
              >
                {t(tb.label)}
              </button>
            ))}
          </div>

          {rightTab === "create" ? (
            <form className="wt-form-stack" onSubmit={onCreateNative}>
              <div className="wt-tile-grid">
                {(
                  [
                    { id: "agent", label: "Agentic Auto" },
                    { id: "trading", label: "Trading" },
                    { id: "mining", label: "Mining" },
                    { id: "vault", label: "Vault" },
                  ] as const
                ).map((r) => (
                  <button
                    key={r.id}
                    type="button"
                    aria-pressed={createRole === r.id}
                    onClick={() => {
                      setCreateRole(r.id);
                      if (r.id === "mining") {
                        setCreateRpcState((prev) => ({
                          ...prev,
                          cluster: "devnet",
                        }));
                      }
                    }}
                  >
                    {t(r.label)}
                  </button>
                ))}
              </div>

              <label className="wt-field">
                <span>{t("Wallet name")}</span>
                <input
                  value={createName}
                  onChange={(e) => setCreateName(e.target.value)}
                  placeholder="Solana Bot 1"
                />
              </label>

              <SolanaRpcField
                state={createRpcState}
                onChange={setCreateRpcState}
                t={t}
              />

              <button type="submit" className="wt-btn-rose" disabled={busy}>
                <Shield size={15} aria-hidden="true" />
                <span>{`${t("Create Wallet")} →`}</span>
              </button>
            </form>
          ) : rightTab === "hardware" ? (
            <form className="wt-form-stack" onSubmit={onAttachExternal}>
              <div className="wt-tile-grid">
                <button
                  type="button"
                  aria-pressed={hwCustody === "hardware_standard"}
                  onClick={() => setHwCustody("hardware_standard")}
                >
                  {t("Hardware Vault")}
                </button>
                <button
                  type="button"
                  aria-pressed={hwCustody === "watch_only"}
                  onClick={() => setHwCustody("watch_only")}
                >
                  {t("Watch Only")}
                </button>
                <button type="button" onClick={onConnectWalletStandard}>
                  Detect
                </button>
              </div>

              <label className="wt-field">
                <span>{t("Wallet name")}</span>
                <input
                  value={hwName}
                  onChange={(e) => setHwName(e.target.value)}
                  placeholder="Ledger Vault"
                />
              </label>

              <label className="wt-field">
                <span>Solana Public Address</span>
                <input
                  value={hwPubKey}
                  onChange={(e) => setHwPubKey(e.target.value)}
                  placeholder="Base58 address..."
                  required
                />
              </label>

              <SolanaRpcField
                state={hwRpcState}
                onChange={setHwRpcState}
                t={t}
              />

              <button type="submit" className="wt-btn-rose" disabled={busy}>
                <span>{`${t("Attach Wallet")} →`}</span>
              </button>
            </form>
          ) : (
            <div className="wt-form-stack">
              <div className="wt-seg">
                <button
                  type="button"
                  aria-pressed={sendAssetMode === "sol"}
                  onClick={() => setSendAssetMode("sol")}
                >
                  SOL
                </button>
                <button
                  type="button"
                  aria-pressed={sendAssetMode === "spl"}
                  onClick={() => setSendAssetMode("spl")}
                >
                  SPL
                </button>
                <button
                  type="button"
                  aria-pressed={sendAssetMode === "swap"}
                  onClick={() => {
                    setSendAssetMode("swap");
                    setSwapQuote(null);
                  }}
                >
                  Swap
                </button>
              </div>
              <form className="wt-form-stack" onSubmit={onPrepareSend}>
                {sendAssetMode === "swap" ? (
                  <>
                    <label className="wt-field">
                      <span>Input Mint</span>
                      <input
                        value={swapInputMint}
                        onChange={(e) => {
                          setSwapInputMint(e.target.value);
                          setSwapQuote(null);
                        }}
                        required
                      />
                    </label>
                    <div className="wt-preset-chips">
                      {SOLANA_COMMON_TOKENS.map((tok) => (
                        <button
                          key={`in-${tok.mint}`}
                          type="button"
                          aria-pressed={swapInputMint === tok.mint}
                          onClick={() => {
                            setSwapInputMint(tok.mint);
                            setSwapQuote(null);
                          }}
                        >
                          {tok.symbol}
                        </button>
                      ))}
                      <button
                        type="button"
                        onClick={() => {
                          setSwapInputMint(swapOutputMint);
                          setSwapOutputMint(swapInputMint);
                          setSwapQuote(null);
                        }}
                      >
                        ⇅
                      </button>
                    </div>

                    <label className="wt-field">
                      <span>Output Mint</span>
                      <input
                        value={swapOutputMint}
                        onChange={(e) => {
                          setSwapOutputMint(e.target.value);
                          setSwapQuote(null);
                        }}
                        required
                      />
                    </label>
                    <div className="wt-preset-chips">
                      {SOLANA_COMMON_TOKENS.map((tok) => (
                        <button
                          key={`out-${tok.mint}`}
                          type="button"
                          aria-pressed={swapOutputMint === tok.mint}
                          onClick={() => {
                            setSwapOutputMint(tok.mint);
                            setSwapQuote(null);
                          }}
                        >
                          {tok.symbol}
                        </button>
                      ))}
                    </div>

                    <label className="wt-field">
                      <span>{t("Amount")}</span>
                      <div className="wt-amount-wrap">
                        <input
                          value={sendAmount}
                          onChange={(e) => {
                            setSendAmount(e.target.value);
                            setSwapQuote(null);
                          }}
                          required
                        />
                        <span className="wt-amount-suffix">
                          {SOLANA_COMMON_TOKENS.find(
                            (x) => x.mint === swapInputMint,
                          )?.symbol ?? "SPL"}
                        </span>
                      </div>
                    </label>

                    <div className="wt-preset-chips">
                      {["10", "50", "100"].map((bps) => (
                        <button
                          key={bps}
                          type="button"
                          aria-pressed={swapSlippageBps === bps}
                          onClick={() => {
                            setSwapSlippageBps(bps);
                            setSwapQuote(null);
                          }}
                        >
                          {`${Number(bps) / 100}%`}
                        </button>
                      ))}
                    </div>

                    {swapQuote && (
                      <div className="wt-review-box">
                        <div className="wt-review-kv">
                          <span>Out</span>
                          <strong>{`${swapQuote.outAmountHuman} ${swapQuote.outputSymbol}`}</strong>
                        </div>
                        <div className="wt-review-kv">
                          <span>Min Out</span>
                          <code>{`${swapQuote.minOutAmountHuman} ${swapQuote.outputSymbol}`}</code>
                        </div>
                        <div className="wt-review-kv">
                          <span>Impact</span>
                          <code>{`${swapQuote.priceImpactPct}%`}</code>
                        </div>
                        {swapQuote.routeHops.length > 0 && (
                          <div className="wt-review-kv">
                            <span>Route</span>
                            <code>{swapQuote.routeHops.join(" → ")}</code>
                          </div>
                        )}
                      </div>
                    )}

                    <div className="wt-rail-btns">
                      <button
                        type="button"
                        className="wt-btn-soft"
                        disabled={busy || !selected}
                        onClick={() => void onFetchSwapQuote()}
                      >
                        Quote
                      </button>
                      <button
                        type="submit"
                        className="wt-btn-rose"
                        disabled={busy || !selected}
                      >
                        <span>{`${t("Prepare Review")} →`}</span>
                      </button>
                    </div>
                  </>
                ) : (
                  <>
                    {sendAssetMode === "spl" && (
                      <>
                        <label className="wt-field">
                          <span>SPL Mint</span>
                          <input
                            value={sendMint}
                            onChange={(e) => setSendMint(e.target.value)}
                            placeholder="EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
                            required
                          />
                        </label>
                        {(selected?.policy.tokenCaps ?? []).length > 0 && (
                          <div className="wt-preset-chips">
                            {(selected?.policy.tokenCaps ?? []).map((tc) => (
                              <button
                                key={tc.mint || tc.asset}
                                type="button"
                                onClick={() => {
                                  if (tc.mint) setSendMint(tc.mint);
                                  if (tc.decimals)
                                    setSendDecimals(String(tc.decimals));
                                }}
                              >
                                {tc.symbol || shortAddr(tc.mint || "")}
                              </button>
                            ))}
                          </div>
                        )}
                        <label className="wt-field">
                          <span>Decimals</span>
                          <input
                            type="number"
                            min={0}
                            max={18}
                            value={sendDecimals}
                            onChange={(e) => setSendDecimals(e.target.value)}
                            required
                          />
                        </label>
                        <label className="wt-toggle-row">
                          <span>Create Destination ATA</span>
                          <input
                            type="checkbox"
                            checked={sendCreateAta}
                            onChange={(e) => setSendCreateAta(e.target.checked)}
                          />
                        </label>
                      </>
                    )}

                    <label className="wt-field">
                      <span>{t("Amount")}</span>
                      <div className="wt-amount-wrap">
                        <input
                          value={sendAmount}
                          onChange={(e) => setSendAmount(e.target.value)}
                          required
                        />
                        <span className="wt-amount-suffix">
                          {sendAssetMode === "spl" ? "SPL" : "SOL"}
                        </span>
                      </div>
                    </label>

                    <label className="wt-field">
                      <span>Destination (@wallet:id or Base58)</span>
                      <input
                        value={sendDest}
                        onChange={(e) => setSendDest(e.target.value)}
                        placeholder="@wallet:vault"
                        required
                      />
                    </label>

                    <div className="wt-preset-chips">
                      {wallets
                        .filter((w) => !selected || w.id !== selected.id)
                        .map((w) => (
                          <button
                            key={w.id}
                            type="button"
                            onClick={() => setSendDest(w.handle)}
                          >
                            {w.handle}
                          </button>
                        ))}
                    </div>

                    <button
                      type="submit"
                      className="wt-btn-rose"
                      disabled={busy || !selected}
                    >
                      <span>{`${t("Prepare Review")} →`}</span>
                    </button>
                  </>
                )}
              </form>

              {activeReview && (
                <div className="wt-review-box">
                  <div className="wt-review-kv">
                    <span>Operation</span>
                    <code>{activeReview.operation}</code>
                  </div>
                  <div className="wt-review-kv">
                    <span>Wallet</span>
                    <code style={{ wordBreak: "break-all" }}>
                      {selected
                        ? `${selected.handle} · ${selected.publicKey}`
                        : activeReview.walletId}
                    </code>
                  </div>
                  <div className="wt-review-kv">
                    <span>Destination</span>
                    <code style={{ wordBreak: "break-all" }}>
                      {activeReview.destination}
                    </code>
                  </div>
                  <div className="wt-review-kv">
                    <span>Amount</span>
                    <strong>{`${activeReview.amountHuman} ${activeReview.symbol || "SOL"} (${activeReview.amountRaw})`}</strong>
                  </div>
                  {activeReview.mint && (
                    <div className="wt-review-kv">
                      <span>Mint</span>
                      <code style={{ wordBreak: "break-all" }}>
                        {activeReview.mint}
                      </code>
                    </div>
                  )}
                  <div className="wt-review-kv">
                    <span>Fee</span>
                    <code>{`${activeReview.estimatedFeeLamports} lamports`}</code>
                  </div>
                  <div className="wt-review-kv">
                    <span>Programs</span>
                    <code style={{ wordBreak: "break-all" }}>
                      {(activeReview.programs ?? []).join(", ")}
                    </code>
                  </div>
                  <div className="wt-review-kv">
                    <span>Tx Digest</span>
                    <code style={{ wordBreak: "break-all" }}>
                      {activeReview.txDigest}
                    </code>
                  </div>
                  <div className="wt-review-kv">
                    <span>Policy Hash</span>
                    <code>{activeReview.policyHash.slice(0, 16)}</code>
                  </div>
                  <div className="wt-review-kv">
                    <span>Expires</span>
                    <code>
                      {new Date(
                        activeReview.expiresAt * 1000,
                      ).toLocaleTimeString()}
                    </code>
                  </div>
                  <div className="wt-review-kv">
                    <span>Simulation</span>
                    <strong>
                      {activeReview.simulationOk
                        ? "PASS"
                        : activeReview.simulationError || "FAIL"}
                    </strong>
                  </div>
                  <button
                    type="button"
                    className="wt-btn-rose"
                    disabled={busy || !activeReview.simulationOk}
                    onClick={() => onExecuteReview(activeReview)}
                  >
                    <span>
                      {`${t(
                        activeReview.custody === "hardware_standard"
                          ? "Sign on Hardware"
                          : "Approve & Execute",
                      )} →`}
                    </span>
                  </button>
                </div>
              )}
            </div>
          )}
        </aside>
      </div>

      {/* Confirm Policy Expansion Modal */}
      {confirmLoosenModal && selected && (
        <Dialog
          title="Confirm Policy Expansion"
          onClose={() => setConfirmLoosenModal(false)}
        >
          <div className="wt-form-stack">
            <div className="wt-review-box">
              <div className="wt-review-kv">
                <span>Wallet</span>
                <strong>{selected.handle}</strong>
              </div>
              <div className="wt-review-kv">
                <span>Current Policy Hash</span>
                <code>{selected.policy.policyHash.slice(0, 16)}</code>
              </div>
              <div className="wt-review-kv">
                <span>New SOL Cap / Daily</span>
                <strong>{`${solMaxPerTx} / ${solMaxDaily} SOL`}</strong>
              </div>
            </div>
            <button
              type="button"
              className="wt-btn-rose"
              disabled={busy}
              onClick={() => submitPolicySave(true)}
            >
              Confirm Authority Expansion →
            </button>
          </div>
        </Dialog>
      )}

      {/* Encrypted Backup Dialog */}
      {backupOpen && selected && (
        <Dialog
          title={t("Encrypted Backup")}
          onClose={() => {
            setBackupPassphrase("");
            setBackupOpen(false);
          }}
        >
          <form className="wt-form-stack" onSubmit={onExportBackup}>
            <label className="wt-field">
              <span>{t("Passphrase")}</span>
              <input
                type="password"
                minLength={12}
                autoComplete="new-password"
                value={backupPassphrase}
                onChange={(e) => setBackupPassphrase(e.target.value)}
                required
              />
            </label>
            <button type="submit" className="wt-btn-rose" disabled={busy}>
              Download Argon2id Backup (.fased-recovery.json) →
            </button>
            {backupResult && (
              <div className="wt-review-box">
                <div className="wt-review-kv">
                  <span>File</span>
                  <code>{backupResult.filename}</code>
                </div>
                <div className="wt-review-kv">
                  <span>SHA-256</span>
                  <code>{backupResult.fingerprint.slice(0, 20)}...</code>
                </div>
              </div>
            )}
            <div className="wt-cluster-line">
              <code>
                {`fased-app wallet recovery export-raw --wallet-id ${selected.id} --output /abs/key.json --acknowledge-custody-reduction`}
              </code>
            </div>
          </form>
        </Dialog>
      )}

      {/* Restore Encrypted Backup Dialog */}
      {restoreOpen && (
        <Dialog
          title={t("Restore Backup")}
          onClose={() => {
            setRestorePassphrase("");
            setRestoreArchiveText("");
            setRestoreRpcState((prev) => clearRpcSecrets(prev));
            setRestoreOpen(false);
          }}
        >
          <form className="wt-form-stack" onSubmit={onRestoreBackup}>
            <label className="wt-field">
              <span>Encrypted Backup File (.fased-recovery.json)</span>
              <input
                type="file"
                accept=".json,application/json"
                onChange={async (e) => {
                  const file = e.target.files?.[0];
                  if (!file) return;
                  setRestoreArchiveText(await file.text());
                }}
              />
            </label>
            <label className="wt-field">
              <span>{t("Wallet name")}</span>
              <input
                value={restoreName}
                onChange={(e) => setRestoreName(e.target.value)}
                placeholder="Restored Wallet"
              />
            </label>
            <SolanaRpcField
              state={restoreRpcState}
              onChange={setRestoreRpcState}
              t={t}
            />
            <label className="wt-field">
              <span>{t("Passphrase")}</span>
              <input
                type="password"
                minLength={12}
                autoComplete="current-password"
                value={restorePassphrase}
                onChange={(e) => setRestorePassphrase(e.target.value)}
                required
              />
            </label>
            <button
              type="submit"
              className="wt-btn-rose"
              disabled={busy || !restoreArchiveText}
            >
              {`${t("Restore Backup")} →`}
            </button>
          </form>
        </Dialog>
      )}

      {/* Owner Password Setup / Passkey Register / Step-Up Confirmation Dialog */}
      {stepUpModalMode !== "" && (
        <Dialog
          title={t(
            stepUpModalMode === "password_setup"
              ? "Set Owner Password"
              : stepUpModalMode === "passkey_register"
                ? "Register Passkey"
                : "Authorization",
          )}
          onClose={() => {
            pendingStepUpRef.current = null;
            setStepUpPassword("");
            setStepUpPasswordConfirm("");
            setStepUpSummary([]);
            setStepUpModalMode("");
          }}
        >
          <form className="wt-form-stack" onSubmit={onSubmitStepUp}>
            {stepUpSummary.length > 0 && (
              <div className="wt-review-box">
                {stepUpSummary.map((row) => (
                  <div key={row.label} className="wt-review-kv">
                    <span>{row.label}</span>
                    {row.mono ? (
                      <code style={{ wordBreak: "break-all" }}>
                        {row.value}
                      </code>
                    ) : (
                      <strong>{row.value}</strong>
                    )}
                  </div>
                ))}
              </div>
            )}
            <label className="wt-field">
              <span>
                {t(
                  stepUpModalMode === "password_setup"
                    ? "Set Owner Password"
                    : "Confirm Owner Password",
                )}
              </span>
              <input
                type="password"
                minLength={12}
                autoComplete={
                  stepUpModalMode === "password_setup"
                    ? "new-password"
                    : "current-password"
                }
                value={stepUpPassword}
                onChange={(e) => setStepUpPassword(e.target.value)}
                required
              />
            </label>
            {stepUpModalMode === "password_setup" && (
              <label className="wt-field">
                <span>{t("Confirm Owner Password")}</span>
                <input
                  type="password"
                  minLength={12}
                  autoComplete="new-password"
                  value={stepUpPasswordConfirm}
                  onChange={(e) => setStepUpPasswordConfirm(e.target.value)}
                  required
                />
              </label>
            )}
            <button type="submit" className="wt-btn-rose" disabled={busy}>
              {`${t(stepUpModalMode === "password_setup" ? "Save" : stepUpModalMode === "passkey_register" ? "Continue" : "Approve & Execute")} →`}
            </button>
            {stepUpModalMode === "step_up" &&
              securityPosture?.passkeyEnabled &&
              isWebAuthnAvailable() && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy}
                  onClick={() => void onSubmitPasskeyStepUp()}
                >
                  {`${t("Confirm with Passkey")} →`}
                </button>
              )}
          </form>
        </Dialog>
      )}
    </div>
  );
}
