import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import {
  Activity,
  ArrowDownLeft,
  ArrowLeftRight,
  ArrowUpRight,
  Check,
  CircleHelp,
  Copy,
  Download,
  ExternalLink,
  Eye,
  Globe2,
  KeyRound,
  LockKeyhole,
  Pencil,
  Plus,
  RefreshCw,
  Shield,
  ShieldCheck,
  Trash2,
  TrendingUp,
  Wallet,
  X,
  Zap,
} from "../../icons";
import { handoffTaskDraftToTasks } from "../../tasks";
import { CoreError } from "../../core";
import {
  fetchMainnetLiveStatus,
  updateMainnetLiveStatus,
  type AddressBookEntry,
  type CoreRequestOnly,
  type MainnetLiveStatus,
  type SolanaWallet,
} from "../../wallets";
import {
  backupEVMWallet,
  createEVMWallet,
  deleteEVMWallet,
  exportEVMRawKey,
  fetchEVMBalance,
  formatEthFromWei,
  ethToWeiString,
  listEVMLedger,
  quoteEVMPrivateSend,
  renameEVMWallet,
  sendEVMPrivateSend,
  sendEVMTransfer,
  setDefaultEVMRPC,
  setEVMFreeze,
  setEVMWalletRPC,
  updateEVMPolicy,
  type EVMApprovalMode,
  type EVMBalanceResult,
  type EVMLedgerEntry,
  type EVMNearIntentsChain,
  type EVMPrivateSendQuoteResponse,
  type EVMRawKeyExport,
  type EVMRPCStatus,
  type EVMWallet,
} from "../../evm-wallets";
import { Dialog } from "../shared";
import { ServiceQuotasSection } from "../ServiceQuotasSection";
import { EvmBridgeModal } from "./EvmBridgeModal";
import { EvmReceiveModal } from "./EvmReceiveModal";
import { DONUT_PALETTE, WalletDonutChart } from "./WalletDonutChart";
import {
  formatEndpointUrl,
  formatReadableAmount,
  shortAddress,
} from "./wallet-helpers";
import { WalletRoleIcon } from "./WalletRoleIcon";

type StepUpRunner = (
  action: string,
  walletId: string,
  fn: (stepUpToken?: string) => Promise<void>,
  initialToken?: string,
  bindingDigest?: string,
  summary?: { label: string; value: string; mono?: boolean }[],
) => Promise<boolean>;

const PUBLIC_EVM_RPC_PRESETS = [
  {
    chainId: 1,
    label: "Ethereum (L1)",
    nativeSymbol: "ETH",
    url: "https://ethereum-rpc.publicnode.com",
  },
  {
    chainId: 42161,
    label: "Arbitrum One (L2)",
    nativeSymbol: "ETH",
    url: "https://arb1.arbitrum.io/rpc",
  },
  {
    chainId: 8453,
    label: "Base (L2)",
    nativeSymbol: "ETH",
    url: "https://mainnet.base.org",
  },
  {
    chainId: 10,
    label: "Optimism (L2)",
    nativeSymbol: "ETH",
    url: "https://mainnet.optimism.io",
  },
  {
    chainId: 137,
    label: "Polygon (L2)",
    nativeSymbol: "POL",
    url: "https://polygon-bor-rpc.publicnode.com",
  },
] as const;

function evmNativeSymbol(chainId: number): string {
  return chainId === 137 ? "POL" : "ETH";
}

function evmExplorerBaseUrl(chainId: number): string {
  switch (chainId) {
    case 42161:
      return "https://arbiscan.io";
    case 8453:
      return "https://basescan.org";
    case 10:
      return "https://optimistic.etherscan.io";
    case 137:
      return "https://polygonscan.com";
    case 11155111:
      return "https://sepolia.etherscan.io";
    case 421614:
      return "https://sepolia.arbiscan.io";
    case 84532:
      return "https://sepolia.basescan.org";
    default:
      return "https://etherscan.io";
  }
}

function evmExplorerAddressUrl(chainId: number, address: string): string {
  return `${evmExplorerBaseUrl(chainId)}/address/${encodeURIComponent(address)}`;
}

function evmExplorerTokenUrl(chainId: number, contract: string): string {
  return `${evmExplorerBaseUrl(chainId)}/token/${encodeURIComponent(contract)}`;
}

function evmExplorerTxUrl(chainId: number, txHash: string): string {
  return `${evmExplorerBaseUrl(chainId)}/tx/${encodeURIComponent(txHash)}`;
}

function evmWalletStatusBadge(w: EVMWallet): {
  label: string;
  tone: "ok" | "warn" | "danger" | "muted";
  reason?: string;
} {
  if (w.policy.frozen) {
    return {
      label: "Frozen",
      tone: "danger",
      reason: "Frozen by owner policy",
    };
  }
  if (w.custody === "watch_only" || w.role === "watch") {
    return { label: "Watch-only", tone: "muted" };
  }
  if (!w.rpc.configured) {
    return {
      label: "Setup needed",
      tone: "warn",
      reason: "Configure EVM RPC",
    };
  }
  if (w.policy.approvalMode === "manual_review" || w.role === "vault") {
    return { label: "Manual", tone: "muted" };
  }
  return { label: "Active", tone: "ok" };
}

const EVM_CHAIN_TOKENS: Record<
  number,
  { symbol: string; address: string; decimals: number }[]
> = {
  1: [
    {
      symbol: "USDC",
      address: "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48",
      decimals: 6,
    },
    {
      symbol: "WETH",
      address: "0xC02aaA39b223FE8D0A0e5C4F27eAD9083C756Cc2",
      decimals: 18,
    },
  ],
  42161: [
    {
      symbol: "USDC",
      address: "0xaf88d065e77c8cC2239327C5EDb3A432268e5831",
      decimals: 6,
    },
    {
      symbol: "WETH",
      address: "0x82aF49447D8a07e3bd95BD0d56f35241523fBab1",
      decimals: 18,
    },
  ],
  8453: [
    {
      symbol: "USDC",
      address: "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913",
      decimals: 6,
    },
    {
      symbol: "WETH",
      address: "0x4200000000000000000000000000000000000006",
      decimals: 18,
    },
  ],
  10: [
    {
      symbol: "USDC",
      address: "0x0b2C639c533813f4Aa9D7837CAf62653d097Ff85",
      decimals: 6,
    },
    {
      symbol: "WETH",
      address: "0x4200000000000000000000000000000000000006",
      decimals: 18,
    },
  ],
  137: [
    {
      symbol: "USDC",
      address: "0x3c499c542cEF5E3811e1192ce70d8cC03d5c3359",
      decimals: 6,
    },
    {
      symbol: "WETH",
      address: "0x7ceB23fD6bC0adD59E62ac25578270cFf1b9f619",
      decimals: 18,
    },
  ],
  11155111: [
    {
      symbol: "USDC",
      address: "0x1c7D4B196Cb0C7B01d743Fbc6116a902379C7238",
      decimals: 6,
    },
    {
      symbol: "WETH",
      address: "0x7b79995e5f793A07Bc00c21412e50Ecae098E7f9",
      decimals: 18,
    },
  ],
  421614: [
    {
      symbol: "USDC",
      address: "0x75faf114eafb1BDbe2F0316DF893fd58CE46AA4d",
      decimals: 6,
    },
  ],
  84532: [
    {
      symbol: "USDC",
      address: "0x036CbD53842c5426634e7929541eC2318f3dCF7e",
      decimals: 6,
    },
    {
      symbol: "WETH",
      address: "0x4200000000000000000000000000000000000006",
      decimals: 18,
    },
  ],
};

export function EvmDefaultRpcModal({
  defaultRpc,
  busy,
  runWithStepUp,
  core,
  onSaved,
  onClose,
  t,
}: {
  defaultRpc: EVMRPCStatus | null;
  busy: boolean;
  runWithStepUp: StepUpRunner;
  core: CoreRequestOnly;
  onSaved: (rpc: EVMRPCStatus) => Promise<void> | void;
  onClose: () => void;
  t: (key: string) => string;
}) {
  const [primaryUrl, setPrimaryUrl] = useState("");
  const [fallbackUrl, setFallbackUrl] = useState("");
  const [localError, setLocalError] = useState("");
  const [saving, setSaving] = useState(false);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    const clean = primaryUrl.trim();
    if (!clean) {
      setLocalError(t("Enter an RPC URL"));
      return;
    }
    setLocalError("");
    setSaving(true);
    try {
      await runWithStepUp(
        "default-rpc",
        "*",
        async (stepUpToken) => {
          const res = await setDefaultEVMRPC(
            core,
            clean,
            fallbackUrl.trim(),
            stepUpToken,
          );
          await onSaved(res.defaultRpc);
          onClose();
        },
        undefined,
        undefined,
        [{ label: t("Default EVM RPC"), value: clean, mono: true }],
      );
    } catch (err) {
      setLocalError(
        err instanceof Error ? err.message : t("Could not update default RPC"),
      );
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog title={t("Default EVM RPC")} onClose={onClose}>
      <form className="wt-form-stack" onSubmit={(e) => void handleSubmit(e)}>
        {defaultRpc?.configured && (
          <div className="wt-review-box">
            <div className="wt-review-kv">
              <span>{t("Endpoint")}</span>
              <code className="f-mono">
                {formatEndpointUrl(defaultRpc.host)}
              </code>
            </div>
            {defaultRpc.networkName && (
              <div className="wt-review-kv">
                <span>{t("Network")}</span>
                <strong>{`${defaultRpc.networkName} (${defaultRpc.chainId})`}</strong>
              </div>
            )}
            {defaultRpc.latencyMs ? (
              <div className="wt-review-kv">
                <span>{t("Latency")}</span>
                <span className="f-mono">{`${defaultRpc.latencyMs} ms`}</span>
              </div>
            ) : null}
          </div>
        )}

        {localError && (
          <div className="wt-notice-err" role="alert">
            {localError}
          </div>
        )}

        <div className="wt-field">
          <span>{t("Public RPC presets")}</span>
          <div className="wt-preset-chips">
            {PUBLIC_EVM_RPC_PRESETS.map((p) => (
              <button
                key={p.label}
                type="button"
                aria-pressed={primaryUrl === p.url}
                onClick={() => setPrimaryUrl(p.url)}
              >
                {p.label}
              </button>
            ))}
          </div>
        </div>

        <label className="wt-field">
          <span>{t("RPC URL")}</span>
          <input
            type="url"
            value={primaryUrl}
            onChange={(e) => setPrimaryUrl(e.target.value)}
            placeholder="https://..."
            spellCheck={false}
            required
          />
        </label>

        <label className="wt-field">
          <span>{t("Fallback RPC URL (optional)")}</span>
          <input
            type="url"
            value={fallbackUrl}
            onChange={(e) => setFallbackUrl(e.target.value)}
            placeholder="https://..."
            spellCheck={false}
          />
        </label>

        <button type="submit" className="wt-btn-rose" disabled={busy || saving}>
          <Globe2 size={15} aria-hidden="true" />
          <span>{t("Save for all wallets")}</span>
        </button>
      </form>
      <ServiceQuotasSection
        core={core}
        category="data_api"
        serviceIds={["evm_rpc"]}
        compact
        t={t}
      />
    </Dialog>
  );
}

export function EvmWalletsPanel({
  core,
  wallets,
  solanaWallets = [],
  defaultRpc,
  rawKeyExportAllowed,
  addressBook,
  runWithStepUp,
  busy,
  setBusy,
  setError,
  setNotice,
  onReload,
  onOpenDefaultRpc,
  t,
}: {
  core: CoreRequestOnly;
  wallets: EVMWallet[];
  solanaWallets?: SolanaWallet[];
  defaultRpc: EVMRPCStatus | null;
  rawKeyExportAllowed: boolean;
  addressBook: AddressBookEntry[];
  runWithStepUp: StepUpRunner;
  busy: boolean;
  setBusy: (v: boolean) => void;
  setError: (v: string) => void;
  setNotice: (v: string) => void;
  onReload: () => Promise<void>;
  onOpenDefaultRpc: () => void;
  t: (key: string) => string;
}) {
  const inspectorRef = useRef<HTMLElement>(null);
  const [selectedId, setSelectedId] = useState("");
  const [detailTab, setDetailTab] = useState<
    "assets" | "portfolio" | "activity" | "safety"
  >("assets");
  const [isWideDesktop, setIsWideDesktop] = useState(() =>
    typeof window !== "undefined" && typeof window.matchMedia === "function"
      ? window.matchMedia("(min-width: 1200px)").matches
      : true,
  );
  const [balances, setBalances] = useState<Record<string, EVMBalanceResult>>(
    {},
  );
  const [ledger, setLedger] = useState<EVMLedgerEntry[]>([]);
  const [tokenContracts, setTokenContracts] = useState<
    Record<string, string[]>
  >({});
  const [newTokenAddr, setNewTokenAddr] = useState("");
  const [copiedAddr, setCopiedAddr] = useState(false);
  const [copiedKey, setCopiedKey] = useState("");
  const [editingName, setEditingName] = useState(false);
  const [nameDraft, setNameDraft] = useState("");
  const [renaming, setRenaming] = useState(false);

  // Modals
  const [createOpen, setCreateOpen] = useState(false);
  const [createTab, setCreateTab] = useState<"create" | "watch" | "restore">(
    "create",
  );
  const [createRole, setCreateRole] = useState<"trading" | "vault">("trading");
  const [createName, setCreateName] = useState("");
  const [createAllowAgents, setCreateAllowAgents] = useState(false);
  const [createRpcUrl, setCreateRpcUrl] = useState("");
  const [watchName, setWatchName] = useState("");
  const [watchAddress, setWatchAddress] = useState("");
  const [restoreText, setRestoreText] = useState("");
  const [restoreName, setRestoreName] = useState("");
  const [restorePass, setRestorePass] = useState("");

  const [receiveOpen, setReceiveOpen] = useState(false);
  const [bridgeOpen, setBridgeOpen] = useState(false);
  const [sendOpen, setSendOpen] = useState(false);
  const [sendChainId, setSendChainId] = useState(1);
  const [sendTo, setSendTo] = useState("");
  const [sendAmount, setSendAmount] = useState("");
  const [sendTokenContract, setSendTokenContract] = useState("");
  const [sendTokenSymbol, setSendTokenSymbol] = useState("ETH");
  const [sendDecimals, setSendDecimals] = useState("18");
  const [sendPrivate, setSendPrivate] = useState(false);
  const [sendPrivateQuote, setSendPrivateQuote] =
    useState<EVMPrivateSendQuoteResponse | null>(null);

  const [backupOpen, setBackupOpen] = useState(false);
  const [backupPass, setBackupPass] = useState("");
  const [backupFp, setBackupFp] = useState("");

  const [exportOpen, setExportOpen] = useState(false);
  const [exportAck, setExportAck] = useState(false);
  const [revealedKey, setRevealedKey] = useState<EVMRawKeyExport | null>(null);

  const [confirmRemove, setConfirmRemove] = useState(false);
  const [mainnetLive, setMainnetLive] = useState<MainnetLiveStatus | null>(
    null,
  );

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

  // Policy draft
  const selected = useMemo(
    () => wallets.find((w) => w.id === selectedId) ?? wallets[0] ?? null,
    [wallets, selectedId],
  );
  const [maxPerTxEth, setMaxPerTxEth] = useState("0.1");
  const [maxDailyEth, setMaxDailyEth] = useState("1");
  const [minReserveEth, setMinReserveEth] = useState("0.005");
  const [allowAgents, setAllowAgents] = useState(false);
  const [recipientsText, setRecipientsText] = useState("");
  const [sweepDest, setSweepDest] = useState("");
  const [rpcOverrideUrl, setRpcOverrideUrl] = useState("");
  const [rpcFallbackUrl, setRpcFallbackUrl] = useState("");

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
    if (wallets.length > 0 && !wallets.some((w) => w.id === selectedId)) {
      setSelectedId(wallets[0].id);
    }
  }, [wallets, selectedId]);

  useEffect(() => {
    if (!selected) return;
    setMaxPerTxEth(formatEthFromWei(selected.policy.maxPerTxWei));
    setMaxDailyEth(formatEthFromWei(selected.policy.maxDailyWei));
    setMinReserveEth(formatEthFromWei(selected.policy.minReserveWei));
    setAllowAgents(Boolean(selected.policy.allowAgents));
    setRecipientsText((selected.policy.allowedRecipients ?? []).join("\n"));
    setSweepDest(selected.policy.sweepDestination ?? "");
    setRpcOverrideUrl("");
    setRpcFallbackUrl("");
    setConfirmRemove(false);
  }, [selected?.id, selected?.updatedAt]);

  async function refreshBalance(w: EVMWallet) {
    if (!w.rpc.configured) return;
    try {
      const tokens = tokenContracts[w.id] ?? [];
      const res = await fetchEVMBalance(core, w.id, tokens);
      setBalances((prev) => ({ ...prev, [w.id]: res }));
    } catch {
      // Non-fatal in background balance fetch
    }
  }

  async function refreshAllBalances() {
    setBusy(true);
    setError("");
    try {
      await onReload();
      for (const w of wallets) {
        if (w.rpc.configured) {
          await refreshBalance(w);
        }
      }
      if (selected) {
        const res = await listEVMLedger(core, selected.id).catch(() => ({
          entries: [],
        }));
        setLedger(res.entries ?? []);
      }
    } finally {
      setBusy(false);
    }
  }

  useEffect(() => {
    if (!selected) {
      setLedger([]);
      return;
    }
    if (selected.rpc.configured && !balances[selected.id]) {
      void refreshBalance(selected);
    }
    if (detailTab === "activity") {
      void listEVMLedger(core, selected.id)
        .then((res) => setLedger(res.entries ?? []))
        .catch(() => setLedger([]));
    }
  }, [selected?.id, detailTab]);

  const evmAddressBook = useMemo(
    () => addressBook.filter((e) => e.chain === "evm"),
    [addressBook],
  );
  const selBalance = selected ? balances[selected.id] : undefined;
  const otherWallets = useMemo(
    () => (selected ? wallets.filter((w) => w.id !== selected.id) : []),
    [wallets, selected],
  );

  async function handleCopy(text: string, tag = "") {
    try {
      await navigator.clipboard.writeText(text);
      if (tag) {
        setCopiedKey(tag);
        window.setTimeout(() => setCopiedKey(""), 1400);
      } else {
        setCopiedAddr(true);
        window.setTimeout(() => setCopiedAddr(false), 1500);
      }
    } catch {
      // ignore clipboard errors
    }
  }

  function focusInspectorOrSafety() {
    if (isWideDesktop) {
      inspectorRef.current?.scrollIntoView({
        behavior: "smooth",
        block: "start",
      });
      return;
    }
    setDetailTab("safety");
  }

  async function handleCreateSubmit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      let created: EVMWallet;
      if (createTab === "watch") {
        const res = await createEVMWallet(core, {
          mode: "watch",
          name: watchName.trim() || "EVM Watch",
          address: watchAddress.trim(),
          primaryRpcUrl: createRpcUrl.trim() || undefined,
        });
        created = res.wallet;
      } else if (createTab === "restore") {
        let parsed: unknown;
        try {
          parsed = JSON.parse(restoreText);
        } catch {
          setError(t("Invalid backup file"));
          setBusy(false);
          return;
        }
        let restored: EVMWallet | null = null;
        const ok = await runWithStepUp("restore", "*", async (tok) => {
          const res = await createEVMWallet(
            core,
            {
              mode: "restore",
              name: restoreName.trim() || undefined,
              archive: parsed,
              passphrase: restorePass,
              primaryRpcUrl: createRpcUrl.trim() || undefined,
            },
            tok,
          );
          restored = res.wallet;
        });
        if (!ok || !restored) {
          setBusy(false);
          return;
        }
        created = restored;
      } else {
        const res = await createEVMWallet(core, {
          mode: "create",
          name:
            createName.trim() ||
            (createRole === "vault" ? "EVM Vault" : "EVM Trading"),
          role: createRole,
          allowAgents: createRole === "trading" ? createAllowAgents : false,
          primaryRpcUrl: createRpcUrl.trim() || undefined,
        });
        created = res.wallet;
      }
      await onReload();
      setSelectedId(created.id);
      setCreateOpen(false);
      setCreateName("");
      setCreateRpcUrl("");
      setWatchName("");
      setWatchAddress("");
      setRestoreText("");
      setRestoreName("");
      setRestorePass("");
      setNotice(`${created.name} · ${created.handle}`);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not create EVM wallet"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleSavePolicy() {
    if (!selected) return;
    setBusy(true);
    setError("");
    try {
      const nextPolicy = {
        ...selected.policy,
        approvalMode: (selected.role === "trading"
          ? "bounded_auto"
          : "manual_review") as EVMApprovalMode,
        maxPerTxWei: ethToWeiString(maxPerTxEth),
        maxDailyWei: ethToWeiString(maxDailyEth),
        minReserveWei: ethToWeiString(minReserveEth),
        allowAgents: selected.role === "trading" ? allowAgents : false,
        allowedRecipients: recipientsText
          .split(/[\n,]+/)
          .map((s) => s.trim())
          .filter(Boolean),
        sweepDestination: sweepDest.trim() || undefined,
      };
      await runWithStepUp(
        "policy",
        selected.id,
        async (stepUpToken) => {
          await updateEVMPolicy(
            core,
            selected.id,
            nextPolicy,
            Boolean(stepUpToken),
            stepUpToken,
          );
          await onReload();
          setNotice(t("Limits saved"));
        },
        undefined,
        undefined,
        [{ label: t("Wallet"), value: selected.name }],
      );
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not update EVM policy"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleFreeze() {
    if (!selected) return;
    const targetFrozen = !selected.policy.frozen;
    setBusy(true);
    setError("");
    try {
      await runWithStepUp(
        "unfreeze",
        selected.id,
        async (stepUpToken) => {
          await setEVMFreeze(
            core,
            selected.id,
            targetFrozen,
            targetFrozen ? undefined : stepUpToken,
          );
          await onReload();
          setNotice(targetFrozen ? t("Wallet frozen") : t("Wallet unfrozen"));
        },
        targetFrozen ? "no-step-up-needed" : undefined,
      );
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not update state"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveWalletRpc(useDefault: boolean) {
    if (!selected) return;
    setBusy(true);
    setError("");
    try {
      await runWithStepUp("rpc", selected.id, async (stepUpToken) => {
        await setEVMWalletRPC(
          core,
          selected.id,
          useDefault ? "" : rpcOverrideUrl.trim(),
          useDefault ? "" : rpcFallbackUrl.trim(),
          stepUpToken,
        );
        await onReload();
        setRpcOverrideUrl("");
        setRpcFallbackUrl("");
        setNotice(
          useDefault ? t("Using default RPC") : t("RPC endpoint updated"),
        );
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Could not update RPC"));
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveRename() {
    if (!selected) {
      setEditingName(false);
      return;
    }
    const clean = nameDraft.trim();
    if (!clean || clean === selected.name) {
      setNameDraft(selected.name);
      setEditingName(false);
      return;
    }
    setRenaming(true);
    setError("");
    try {
      await renameEVMWallet(core, selected.id, clean);
      await onReload();
      setEditingName(false);
      setNotice(t("Wallet renamed"));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to rename wallet"),
      );
    } finally {
      setRenaming(false);
    }
  }

  function privateSendChainForId(cid: number): EVMNearIntentsChain | null {
    switch (cid) {
      case 1:
        return "ethereum";
      case 42161:
        return "arbitrum";
      case 8453:
        return "base";
      case 10:
        return "optimism";
      case 137:
        return "polygon";
      default:
        return null;
    }
  }

  function privateSendAssetForSelection(): "ETH" | "USDC" | null {
    const chain = privateSendChainForId(sendChainId);
    if (!chain) return null;
    const tc = sendTokenContract.trim().toLowerCase();
    if (!tc) {
      return chain === "polygon" ? null : "ETH";
    }
    const chainToks = EVM_CHAIN_TOKENS[sendChainId] ?? [];
    const usdc = chainToks.find(
      (tk) => tk.symbol === "USDC" && tk.address.toLowerCase() === tc,
    );
    return usdc ? "USDC" : null;
  }

  const canEvmPrivateSend =
    selected !== null &&
    selected.role !== "vault" &&
    privateSendAssetForSelection() !== null;

  async function handleSendSubmit(e: FormEvent) {
    e.preventDefault();
    if (!selected) return;
    setBusy(true);
    setError("");
    try {
      if (sendPrivate && canEvmPrivateSend) {
        const chain = privateSendChainForId(sendChainId);
        const asset = privateSendAssetForSelection();
        if (!chain || !asset) {
          setError(t("Could not quote Private Send"));
          return;
        }
        const q = await quoteEVMPrivateSend(core, {
          sourceWalletId: selected.id,
          chain,
          asset,
          amountHuman: sendAmount.trim(),
          recipientAddress: sendTo.trim(),
        });
        setSendPrivateQuote(q);
        return;
      }
      await runWithStepUp(
        "evm-send",
        selected.id,
        async (stepUpToken) => {
          const isToken = Boolean(sendTokenContract.trim());
          const nativeSym = evmNativeSymbol(sendChainId);
          const res = await sendEVMTransfer(
            core,
            selected.id,
            {
              chainId: sendChainId,
              to: sendTo.trim(),
              amountEth: sendAmount.trim(),
              tokenContract: isToken ? sendTokenContract.trim() : undefined,
              tokenSymbol: isToken
                ? sendTokenSymbol.trim() || "ERC20"
                : nativeSym,
              decimals: isToken ? Number(sendDecimals) || 18 : 18,
            },
            stepUpToken,
          );
          await onReload();
          await refreshBalance(selected);
          setLedger((prev) => [res.entry, ...prev]);
          setSendOpen(false);
          setSendTo("");
          setSendAmount("");
          setSendPrivate(false);
          setSendPrivateQuote(null);
          setNotice(
            `${t("Transaction submitted")} · ${shortAddress(res.entry.txHash, 8, 6)}`,
          );
        },
        undefined,
        undefined,
        [
          { label: t("From"), value: selected.name },
          {
            label: t("Network"),
            value:
              PUBLIC_EVM_RPC_PRESETS.find((c) => c.chainId === sendChainId)
                ?.label || `Chain ${sendChainId}`,
          },
          { label: t("To"), value: sendTo.trim(), mono: true },
          {
            label: t("Amount"),
            value: `${sendAmount.trim()} ${sendTokenContract.trim() ? sendTokenSymbol : evmNativeSymbol(sendChainId)}`,
          },
        ],
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Transfer failed"));
    } finally {
      setBusy(false);
    }
  }

  async function handleExecuteEvmPrivateSend() {
    if (!selected || !sendPrivateQuote?.depositAddress) return;
    setBusy(true);
    setError("");
    try {
      await runWithStepUp(
        "evm-send",
        selected.id,
        async (stepUpToken) => {
          const res = await sendEVMPrivateSend(
            core,
            {
              sourceWalletId: selected.id,
              chain: sendPrivateQuote.chain as EVMNearIntentsChain,
              asset: sendPrivateQuote.asset === "USDC" ? "USDC" : "ETH",
              amountHuman: sendPrivateQuote.amountHuman,
              recipientAddress: sendPrivateQuote.recipientAddress,
              depositAddress: sendPrivateQuote.depositAddress!,
            },
            stepUpToken,
          );
          await onReload();
          await refreshBalance(selected);
          setLedger((prev) => [res.entry, ...prev]);
          setSendOpen(false);
          setSendTo("");
          setSendAmount("");
          setSendPrivate(false);
          setSendPrivateQuote(null);
          setNotice(
            `${t("Transaction submitted")} · ${shortAddress(res.entry.txHash, 8, 6)}`,
          );
        },
        undefined,
        undefined,
        [
          { label: t("From"), value: selected.name },
          { label: t("Route"), value: sendPrivateQuote.routeSummary },
          {
            label: t("Amount"),
            value: `${sendPrivateQuote.amountHuman} ${sendPrivateQuote.asset}`,
          },
          {
            label: t("Recipient"),
            value: sendPrivateQuote.recipientAddress,
            mono: true,
          },
        ],
      );
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("Could not execute Private Send"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleBackupSubmit(e: FormEvent) {
    e.preventDefault();
    if (!selected) return;
    setBusy(true);
    setError("");
    try {
      await runWithStepUp("backup", selected.id, async (stepUpToken) => {
        const res = await backupEVMWallet(
          core,
          selected.id,
          backupPass,
          stepUpToken,
        );
        setBackupFp(res.fingerprint);
        const blob = new Blob([JSON.stringify(res.archive, null, 2)], {
          type: "application/json",
        });
        const url = URL.createObjectURL(blob);
        const a = document.createElement("a");
        a.href = url;
        a.download = res.filename || `${selected.id}.fased-evm-recovery.json`;
        a.click();
        URL.revokeObjectURL(url);
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Backup failed"));
    } finally {
      setBusy(false);
    }
  }

  async function handleExportRawKey(e: FormEvent) {
    e.preventDefault();
    if (!selected || !exportAck) return;
    setBusy(true);
    setError("");
    try {
      await runWithStepUp(
        "export-raw-key",
        selected.id,
        async (stepUpToken) => {
          const res = await exportEVMRawKey(
            core,
            selected.id,
            true,
            stepUpToken,
          );
          setRevealedKey(res);
        },
      );
    } catch (err) {
      setError(
        err instanceof CoreError ? err.message : t("Could not export key"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleDeleteWallet() {
    if (!selected) return;
    setBusy(true);
    setError("");
    try {
      await runWithStepUp("delete", selected.id, async (stepUpToken) => {
        await deleteEVMWallet(core, selected.id, stepUpToken);
        setSelectedId("");
        await onReload();
        setNotice(t("Wallet removed"));
      });
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not remove wallet"),
      );
    } finally {
      setBusy(false);
    }
  }

  const selStatus = selected ? evmWalletStatusBadge(selected) : null;
  const dailyUsedEth = selected
    ? Number(formatEthFromWei(selected.dailySpentWei || "0")) || 0
    : 0;
  const dailyCapEth = selected
    ? Number(formatEthFromWei(selected.policy.maxDailyWei || "0")) || 0
    : 0;
  const dailyPct =
    dailyCapEth > 0 ? Math.min(100, (dailyUsedEth / dailyCapEth) * 100) : 0;
  const selLatency = selBalance?.latencyMs ?? selected?.rpc.latencyMs;
  const rpcHoverTitle = selected
    ? `${selected.rpc.configured ? formatEndpointUrl(selected.rpc.host) : t("Not configured")}${selected.rpc.networkName ? ` · ${selected.rpc.networkName}` : ""}${selLatency ? ` · ${selLatency}ms` : ""}`
    : "";

  const assetSlices = useMemo(() => {
    if (!selBalance) return [];
    const ethVal = Math.max(0, Number(selBalance.balanceEth) || 0);
    const tokItems = selBalance.tokens
      .map((tok) => ({
        label: tok.symbol,
        qty: Math.max(0, Number(tok.ui) || 0),
        ui: tok.ui,
      }))
      .filter((x) => x.qty > 0);
    const totalUnits = ethVal + tokItems.reduce((acc, x) => acc + x.qty, 0);
    if (totalUnits <= 0) return [];
    return [
      ...(ethVal > 0
        ? [
            {
              label: "ETH",
              pct: (ethVal / totalUnits) * 100,
              display: `${formatReadableAmount(selBalance.balanceEth)} ETH`,
              color: DONUT_PALETTE[0],
            },
          ]
        : []),
      ...tokItems.slice(0, 4).map((x, idx) => ({
        label: x.label,
        pct: (x.qty / totalUnits) * 100,
        display: `${formatReadableAmount(x.ui)} ${x.label}`,
        color: DONUT_PALETTE[(idx + 1) % DONUT_PALETTE.length],
      })),
    ];
  }, [selBalance]);

  const limitsElement = selected ? (
    <div className="wt-wtab-stack">
      {selected.custody === "native_signer" && selected.role !== "watch" && (
        <section
          className="wt-wcard"
          aria-label={t("Mainnet Signing (Global)")}
          data-testid="evm-live-trading-card"
        >
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <Zap size={15} aria-hidden="true" />
              <h3>{t("Mainnet Signing (Global)")}</h3>
            </div>
            <span
              className={`f-pill ${!mainnetLive?.mainnetLiveForbidden && mainnetLive?.mainnetLiveEnabled ? "is-ok" : ""}`}
            >
              {mainnetLive?.mainnetLiveForbidden
                ? t("Locked by CLI")
                : mainnetLive?.mainnetLiveEnabled
                  ? t("Live")
                  : t("Locked")}
            </span>
          </div>
          {!mainnetLive?.mainnetLiveForbidden &&
            !mainnetLive?.mainnetLiveEnabled && (
              <>
                <span className="wt-wmeta-note">
                  {t(
                    "Unlocks real Mainnet signing for all Solana, EVM & API wallets.",
                  )}
                </span>
                <button
                  type="button"
                  className="wt-btn-rose-sm"
                  disabled={busy}
                  data-testid="evm-live-trading-enable-btn"
                  onClick={() => {
                    setError("");
                    setNotice("");
                    void runWithStepUp(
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
                    ).catch((err) =>
                      setError(
                        err instanceof Error ? err.message : t("Update failed"),
                      ),
                    );
                  }}
                >
                  {t("Enable Live")}
                </button>
              </>
            )}
        </section>
      )}
      <section className="wt-wcard" aria-label={t("Spending limits")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <ShieldCheck size={15} aria-hidden="true" />
            <h3>{t("Approval & Limits")}</h3>
          </div>
          {selected.role === "trading" ? (
            <span
              className="wt-exec-badge"
              aria-label={t("Automatic (Policy-Capped)")}
              data-tooltip={`${t("Execution")}: ${t("Automatic (Policy-Capped)")}`}
              data-tooltip-align="right"
            >
              <Zap size={13} aria-hidden="true" />
            </span>
          ) : (
            <span className="f-pill f-mono">{t("Manual")}</span>
          )}
        </div>

        <div className="wt-form-stack">
          <div className="wt-policy-grid">
            {selected.role !== "vault" && selected.role !== "watch" && (
              <label className="wt-field">
                <span>{t("Max per trade (ETH)")}</span>
                <input
                  value={maxPerTxEth}
                  onChange={(e) => setMaxPerTxEth(e.target.value)}
                />
              </label>
            )}
            <label className="wt-field">
              <span>{t("Daily limit (ETH)")}</span>
              <input
                value={maxDailyEth}
                disabled={selected.role === "watch"}
                onChange={(e) => setMaxDailyEth(e.target.value)}
              />
            </label>
            <label className="wt-field">
              <span>{t("Min gas reserve (ETH)")}</span>
              <input
                value={minReserveEth}
                disabled={selected.role === "watch"}
                onChange={(e) => setMinReserveEth(e.target.value)}
              />
            </label>
          </div>

          {selected.role === "trading" && (
            <>
              <label className="wt-toggle-row">
                <span>{t("Allow AI & Bots automation")}</span>
                <input
                  type="checkbox"
                  checked={allowAgents}
                  onChange={(e) => setAllowAgents(e.target.checked)}
                />
              </label>

              <details className="wt-wadv">
                <summary>{t("Allowed recipients")}</summary>
                <div className="wt-form-stack wt-wadv-body">
                  <label className="wt-field">
                    <span>{t("Allowed recipients")}</span>
                    <textarea
                      rows={2}
                      value={recipientsText}
                      onChange={(e) => setRecipientsText(e.target.value)}
                      placeholder={t("Paste @wallet:handle or 0x address")}
                    />
                  </label>
                  {otherWallets.length > 0 && (
                    <div className="wt-preset-chips">
                      {otherWallets.map((w) => (
                        <button
                          key={w.id}
                          type="button"
                          onClick={() =>
                            setRecipientsText((prev) =>
                              prev.includes(w.handle)
                                ? prev
                                : [prev, w.handle].filter(Boolean).join("\n"),
                            )
                          }
                        >
                          {`+ ${w.handle}`}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
              </details>
            </>
          )}

          <div className="wt-wcard-foot">
            <span
              className="wt-help-icon"
              role="img"
              aria-label={t("Increasing limits asks for owner confirmation")}
              data-tooltip={t("Increasing limits asks for owner confirmation")}
            >
              <CircleHelp size={14} aria-hidden="true" />
            </span>
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={busy || selected.role === "watch"}
              onClick={() => void handleSavePolicy()}
            >
              {t("Save limits")}
            </button>
          </div>
        </div>
      </section>

      {selected.custody === "native_signer" && selected.role !== "watch" && (
        <section className="wt-wcard" aria-label={t("Auto-Sweep")}>
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <ShieldCheck size={15} aria-hidden="true" />
              <h3>{t("Auto-Sweep to Vault")}</h3>
            </div>
          </div>
          <div className="wt-form-stack">
            {(otherWallets.length > 0 || evmAddressBook.length > 0) && (
              <label className="wt-field">
                <span>{t("Saved destination")}</span>
                <select
                  className="wt-wallet-select"
                  value={sweepDest}
                  onChange={(e) => {
                    if (e.target.value) setSweepDest(e.target.value);
                  }}
                >
                  <option value="">{t("Choose destination...")}</option>
                  {otherWallets.map((w) => (
                    <option key={w.id} value={w.handle}>
                      {`${w.name} (${shortAddress(w.address, 6, 4)})`}
                    </option>
                  ))}
                  {evmAddressBook.map((ab) => (
                    <option key={ab.id} value={ab.address}>
                      {`${ab.label} (${shortAddress(ab.address, 6, 4)})`}
                    </option>
                  ))}
                </select>
              </label>
            )}
            <label className="wt-field">
              <span>{t("Auto-sweep destination")}</span>
              <input
                value={sweepDest}
                onChange={(e) => setSweepDest(e.target.value)}
                placeholder="@wallet:evm-vault or 0x..."
                spellCheck={false}
              />
            </label>
            <div className="wt-wcard-foot">
              <span
                className="wt-help-icon"
                role="img"
                aria-label={t("Destination changes require owner confirmation")}
                data-tooltip={t(
                  "Destination changes require owner confirmation",
                )}
              >
                <CircleHelp size={14} aria-hidden="true" />
              </span>
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                onClick={() => void handleSavePolicy()}
              >
                {t("Save")}
              </button>
            </div>
          </div>
        </section>
      )}

      <section className="wt-wcard" aria-label={t("Active RPC connection")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <Globe2 size={15} aria-hidden="true" />
            <h3>{t("RPC")}</h3>
            <span
              className={`f-pill ${selected.rpc.configured ? "is-ok" : "is-warn"}`}
            >
              {selected.rpc.usingDefaultRpc
                ? t("Default")
                : selected.rpc.configured
                  ? t("Custom")
                  : t("Not set")}
            </span>
          </div>
          <div className="wt-wcard-actions">
            {!selected.rpc.usingDefaultRpc && defaultRpc?.configured && (
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                onClick={() => void handleSaveWalletRpc(true)}
              >
                {t("Use default RPC")}
              </button>
            )}
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy || !selected.rpc.configured}
              onClick={() => void refreshBalance(selected)}
            >
              <RefreshCw size={12} aria-hidden="true" />
              <span>{t("Test connection")}</span>
            </button>
          </div>
        </div>

        <div className="wt-hairline-table">
          <div className="wt-hairline-row">
            <span className="wt-wmeta-note">{t("Endpoint")}</span>
            <code className="f-mono">
              {selected.rpc.configured
                ? formatEndpointUrl(selected.rpc.host)
                : t("Not configured")}
            </code>
          </div>
          {selected.rpc.networkName && (
            <div className="wt-hairline-row">
              <span className="wt-wmeta-note">{t("Network")}</span>
              <strong>{`${selected.rpc.networkName} (${selected.rpc.chainId})`}</strong>
            </div>
          )}
          {selLatency ? (
            <div className="wt-hairline-row">
              <span className="wt-wmeta-note">{t("Latency")}</span>
              <span className="f-mono">{`${selLatency} ms`}</span>
            </div>
          ) : null}
        </div>

        <details className="wt-wadv">
          <summary>{t("Override RPC")}</summary>
          <div className="wt-form-stack wt-wadv-body">
            <div className="wt-preset-chips">
              {PUBLIC_EVM_RPC_PRESETS.map((p) => (
                <button
                  key={p.label}
                  type="button"
                  aria-pressed={rpcOverrideUrl === p.url}
                  onClick={() => setRpcOverrideUrl(p.url)}
                >
                  {p.label}
                </button>
              ))}
            </div>
            <label className="wt-field">
              <span>{t("Custom RPC URL")}</span>
              <input
                type="url"
                value={rpcOverrideUrl}
                onChange={(e) => setRpcOverrideUrl(e.target.value)}
                placeholder="https://..."
                spellCheck={false}
              />
            </label>
            <label className="wt-field">
              <span>{t("Fallback RPC URL (optional)")}</span>
              <input
                type="url"
                value={rpcFallbackUrl}
                onChange={(e) => setRpcFallbackUrl(e.target.value)}
                placeholder="https://..."
                spellCheck={false}
              />
            </label>
            <div className="wt-wcard-foot">
              <span />
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy || !rpcOverrideUrl.trim()}
                onClick={() => void handleSaveWalletRpc(false)}
              >
                {t("Save RPC")}
              </button>
            </div>
          </div>
        </details>
      </section>

      <section className="wt-wcard" aria-label={t("Wallet Safety")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <LockKeyhole size={15} aria-hidden="true" />
            <h3>{t("Security & Lifecycle")}</h3>
          </div>
        </div>
        <div className="wt-wsafety-actions">
          {selected.custody === "native_signer" && (
            <button
              type="button"
              className="wt-btn-soft"
              title={t("Encrypted backup")}
              disabled={busy}
              onClick={() => {
                setBackupFp("");
                setBackupPass("");
                setBackupOpen(true);
              }}
            >
              <Download size={13} aria-hidden="true" />
              <span>{t("Backup")}</span>
            </button>
          )}
          {rawKeyExportAllowed && selected.custody === "native_signer" && (
            <button
              type="button"
              className="wt-btn-soft"
              title={t("Export Private Key")}
              disabled={busy}
              onClick={() => {
                setRevealedKey(null);
                setExportAck(false);
                setExportOpen(true);
              }}
            >
              <KeyRound size={13} aria-hidden="true" />
              <span>{t("Export")}</span>
            </button>
          )}
          <button
            type="button"
            className="wt-btn-soft"
            title={t(
              selected.policy.frozen ? "Unfreeze wallet" : "Freeze wallet",
            )}
            disabled={busy}
            onClick={() => void handleToggleFreeze()}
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
                onClick={() => void handleDeleteWallet()}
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
        className={`wt-wlayout${selected && isWideDesktop ? " is-3col" : ""}`}
      >
        <aside className="wt-wsiderail" aria-label={t("EVM Wallets")}>
          <div className="wt-wsiderail-head">
            <h2>{t("EVM Wallets")}</h2>
            <div className="wt-wsiderail-tools">
              <button
                type="button"
                className="f-icon-btn"
                data-tooltip={t("Refresh balances")}
                aria-label={t("Refresh balances")}
                disabled={busy}
                onClick={() => void refreshAllBalances()}
              >
                <RefreshCw size={13} aria-hidden="true" />
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy}
                onClick={() => setCreateOpen(true)}
              >
                <Plus size={13} aria-hidden="true" />
                <span>{t("New")}</span>
              </button>
            </div>
          </div>

          {wallets.length === 0 ? (
            <div className="wt-wlist-empty">
              <span>{t("No EVM wallets yet")}</span>
            </div>
          ) : (
            <div className="wt-wlist">
              {wallets.map((w) => {
                const isSel = selected?.id === w.id;
                const bal = balances[w.id];
                const st = evmWalletStatusBadge(w);
                return (
                  <button
                    key={w.id}
                    type="button"
                    className={`wt-wrow${isSel ? " is-selected" : ""}`}
                    onClick={() => {
                      setSelectedId(w.id);
                      setEditingName(false);
                    }}
                  >
                    <div className="wt-wrow-top">
                      <span className="wt-wrow-name">
                        <span
                          className={`wt-dot is-${st.tone}`}
                          aria-hidden="true"
                        />
                        <span className="wt-wrow-name-label">{w.name}</span>
                      </span>
                      <span className="wt-wrow-right">
                        <WalletRoleIcon
                          role={w.role}
                          custody={w.custody}
                          size={11}
                          compact
                          tooltipAlign="right"
                          t={t}
                        />
                        <span
                          className="wt-wrow-bal f-mono"
                          data-tooltip={
                            bal ? `${bal.balanceEth} ETH` : undefined
                          }
                          data-tooltip-align="right"
                        >
                          {bal
                            ? `${formatReadableAmount(bal.balanceEth)} ETH`
                            : "—"}
                        </span>
                      </span>
                    </div>
                    <div className="wt-wrow-bot">
                      <span className="f-mono wt-wmeta-note">
                        {shortAddress(w.address, 6, 4)}
                      </span>
                      <span className={`wt-wstatus-pill is-${st.tone}`}>
                        {t(st.label)}
                      </span>
                    </div>
                  </button>
                );
              })}
            </div>
          )}
        </aside>

        {!selected ? (
          <section className="wt-wmain" aria-label={t("EVM Wallets")}>
            <div className="wt-wpanel wt-wempty-hero">
              <Wallet size={28} aria-hidden="true" />
              <h2>{t("Create your first EVM wallet")}</h2>
              <div className="wt-wempty-actions">
                <button
                  type="button"
                  className="wt-btn-rose-sm"
                  onClick={() => {
                    setCreateTab("create");
                    setCreateOpen(true);
                  }}
                >
                  <Plus size={14} aria-hidden="true" />
                  <span>{t("Create EVM Wallet")}</span>
                </button>
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => {
                    setCreateTab("watch");
                    setCreateOpen(true);
                  }}
                >
                  {t("Watch Address")}
                </button>
                {!defaultRpc?.configured && (
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={onOpenDefaultRpc}
                  >
                    <Globe2 size={13} aria-hidden="true" />
                    <span>{t("Default RPC")}</span>
                  </button>
                )}
              </div>
            </div>
          </section>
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
                    <WalletRoleIcon
                      role={selected.role}
                      custody={selected.custody}
                      t={t}
                    />
                    {selStatus && (
                      <span
                        className={`wt-wstatus-pill is-${selStatus.tone}`}
                        data-tooltip={
                          selStatus.reason ? t(selStatus.reason) : undefined
                        }
                      >
                        {t(selStatus.label)}
                      </span>
                    )}
                  </div>

                  <div className="wt-whero-actions">
                    <button
                      type="button"
                      className="f-icon-btn wt-rpc-icon-btn"
                      aria-label={`${t("RPC")}: ${selected.rpc.configured ? formatEndpointUrl(selected.rpc.host) : t("Not configured")}`}
                      data-tooltip={rpcHoverTitle}
                      onClick={focusInspectorOrSafety}
                    >
                      <Globe2 size={14} aria-hidden="true" />
                      <span
                        className={`wt-rpc-dot ${selected.rpc.configured ? "is-ok" : "is-danger"}`}
                        aria-hidden="true"
                      />
                    </button>
                    <button
                      type="button"
                      className="f-icon-btn"
                      data-tooltip={t("Refresh balance")}
                      aria-label={t("Refresh balance")}
                      disabled={busy || !selected.rpc.configured}
                      onClick={() => void refreshBalance(selected)}
                    >
                      <RefreshCw size={14} aria-hidden="true" />
                    </button>
                    {selected.role !== "watch" && !selected.policy.frozen && (
                      <button
                        type="button"
                        className="f-icon-btn"
                        data-tooltip={t("Automate in Tasks")}
                        aria-label={t("Automate in Tasks")}
                        onClick={() =>
                          handoffTaskDraftToTasks({
                            name: `${selected.name} ${t("EVM Task")}`,
                            goalDomain:
                              selected.role === "vault"
                                ? "portfolio"
                                : "trading",
                            goalObjective: `Monitor and execute policy-capped EVM actions on ${selected.name}`,
                            scheduleKind: "interval",
                            intervalSec: 60,
                            walletHandle: `@evm:${selected.id}`,
                          })
                        }
                      >
                        <Zap size={14} aria-hidden="true" />
                      </button>
                    )}
                    {selected.custody === "native_signer" && (
                      <button
                        type="button"
                        className="f-icon-btn"
                        data-tooltip={t("Encrypted backup")}
                        aria-label={t("Encrypted backup")}
                        disabled={busy}
                        onClick={() => {
                          setBackupFp("");
                          setBackupPass("");
                          setBackupOpen(true);
                        }}
                      >
                        <Download size={14} aria-hidden="true" />
                      </button>
                    )}
                    {rawKeyExportAllowed &&
                      selected.custody === "native_signer" && (
                        <button
                          type="button"
                          className="f-icon-btn"
                          data-tooltip={t("Export Private Key")}
                          aria-label={t("Export Private Key")}
                          disabled={busy}
                          onClick={() => {
                            setRevealedKey(null);
                            setExportAck(false);
                            setExportOpen(true);
                          }}
                        >
                          <KeyRound size={14} aria-hidden="true" />
                        </button>
                      )}
                    <button
                      type="button"
                      className="f-icon-btn"
                      data-tooltip={t(
                        selected.policy.frozen
                          ? "Unfreeze wallet"
                          : "Freeze wallet",
                      )}
                      data-tooltip-align="right"
                      aria-label={t(
                        selected.policy.frozen
                          ? "Unfreeze wallet"
                          : "Freeze wallet",
                      )}
                      disabled={busy}
                      onClick={() => void handleToggleFreeze()}
                    >
                      <LockKeyhole size={14} aria-hidden="true" />
                    </button>
                  </div>
                </div>

                <div className="wt-whero-mid">
                  <div className="wt-whero-bal">
                    <div className="wt-whero-bal-line">
                      <strong
                        className="f-mono"
                        data-tooltip={
                          selBalance
                            ? `${selBalance.balanceEth} ETH`
                            : undefined
                        }
                      >
                        {selBalance
                          ? `${formatReadableAmount(selBalance.balanceEth)} ETH`
                          : "— ETH"}
                      </strong>
                    </div>
                    <div className="wt-whero-addr-row">
                      <button
                        type="button"
                        className="wt-waddr-btn f-mono"
                        data-tooltip={selected.address}
                        onClick={() => void handleCopy(selected.address)}
                      >
                        <span>{shortAddress(selected.address, 8, 6)}</span>
                        {copiedAddr ? (
                          <Check size={12} aria-hidden="true" />
                        ) : (
                          <Copy size={12} aria-hidden="true" />
                        )}
                      </button>
                      <button
                        type="button"
                        className="wt-waddr-btn f-mono"
                        data-tooltip={t("Copy wallet handle")}
                        onClick={() =>
                          void handleCopy(selected.handle, "handle")
                        }
                      >
                        <span>{selected.handle}</span>
                        {copiedKey === "handle" ? (
                          <Check size={11} aria-hidden="true" />
                        ) : (
                          <Copy size={11} aria-hidden="true" />
                        )}
                      </button>
                      <a
                        className="wt-tok-ext-link"
                        href={evmExplorerAddressUrl(
                          selected.rpc.chainId,
                          selected.address,
                        )}
                        target="_blank"
                        rel="noopener noreferrer"
                        data-tooltip={t("View on Explorer")}
                        aria-label={t("View on Explorer")}
                      >
                        <ExternalLink size={12} aria-hidden="true" />
                      </a>
                    </div>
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
                    {selected.custody === "native_signer" &&
                      !selected.policy.frozen && (
                        <>
                          <button
                            type="button"
                            className="wt-btn-soft"
                            disabled={!selected.rpc.configured}
                            onClick={() => {
                              const cid = selected.rpc.chainId || 1;
                              setSendChainId(cid);
                              setSendTokenContract("");
                              setSendTokenSymbol(evmNativeSymbol(cid));
                              setSendDecimals("18");
                              setSendPrivate(false);
                              setSendPrivateQuote(null);
                              setSendOpen(true);
                            }}
                          >
                            <ArrowUpRight size={14} aria-hidden="true" />
                            <span>{t("Send")}</span>
                          </button>
                          {selected.role !== "vault" && (
                            <button
                              type="button"
                              className="wt-btn-soft"
                              disabled={!selected.rpc.configured}
                              onClick={() => setBridgeOpen(true)}
                            >
                              <ArrowLeftRight size={14} aria-hidden="true" />
                              <span>{t("Bridge")}</span>
                            </button>
                          )}
                        </>
                      )}
                  </div>
                </div>

                {dailyCapEth > 0 && (
                  <div className="wt-wusage">
                    <div className="wt-wusage-labels">
                      <span>{t("Daily usage")}</span>
                      <span className="f-mono">
                        {`${formatReadableAmount(String(dailyUsedEth))} / ${formatReadableAmount(String(dailyCapEth))} ETH`}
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

                <div className="wt-tabs-underline wt-whero-tabs" role="tablist">
                  {(
                    [
                      { id: "assets", label: t("Assets") },
                      { id: "portfolio", label: t("Portfolio") },
                      {
                        id: "activity",
                        label:
                          ledger.length > 0
                            ? `${t("Activity")} (${ledger.length})`
                            : t("Activity"),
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
                        isWideDesktop && detailTab === "safety"
                          ? item.id === "assets"
                          : detailTab === item.id
                      }
                      onClick={() => setDetailTab(item.id)}
                    >
                      {item.label}
                    </button>
                  ))}
                </div>
              </div>

              {!isWideDesktop && detailTab === "safety" ? (
                limitsElement
              ) : detailTab === "portfolio" ? (
                <div className="wt-wtab-stack">
                  <section className="wt-wcard" aria-label={t("Portfolio")}>
                    <div className="wt-wcard-head">
                      <div className="wt-wcard-title">
                        <Activity size={15} aria-hidden="true" />
                        <h3>{t("Portfolio")}</h3>
                      </div>
                      {selected.rpc.networkName && (
                        <span className="f-pill">
                          {selected.rpc.networkName}
                        </span>
                      )}
                    </div>
                    <div className="wt-wkpibar">
                      <div className="wt-wkpi">
                        <span>{t("ETH Balance")}</span>
                        <strong
                          className="f-mono"
                          data-tooltip={
                            selBalance
                              ? `${selBalance.balanceEth} ETH`
                              : undefined
                          }
                        >
                          {selBalance
                            ? `${formatReadableAmount(selBalance.balanceEth)} ETH`
                            : "—"}
                        </strong>
                      </div>
                      <div className="wt-wkpi">
                        <span>{t("Tracked Tokens")}</span>
                        <strong className="f-mono">
                          {String(selBalance?.tokens.length ?? 0)}
                        </strong>
                      </div>
                      <div className="wt-wkpi">
                        <span>{t("Transactions")}</span>
                        <strong className="f-mono">
                          {String(ledger.length)}
                        </strong>
                      </div>
                      <div className="wt-wkpi">
                        <span>{t("Spent Today")}</span>
                        <strong
                          className="f-mono"
                          data-tooltip={`${formatEthFromWei(selected.dailySpentWei)} ETH`}
                        >
                          {`${formatReadableAmount(formatEthFromWei(selected.dailySpentWei))} ETH`}
                        </strong>
                      </div>
                    </div>

                    {assetSlices.length > 0 && (
                      <WalletDonutChart
                        slices={assetSlices}
                        centerTop={
                          selBalance
                            ? `${formatReadableAmount(selBalance.balanceEth)} ETH`
                            : "—"
                        }
                        centerSub={selBalance?.networkName || "EVM"}
                      />
                    )}
                  </section>
                </div>
              ) : detailTab === "activity" ? (
                <div className="wt-wtab-stack">
                  <section className="wt-wcard">
                    <div className="wt-wcard-head">
                      <div className="wt-wcard-title">
                        <Activity size={15} aria-hidden="true" />
                        <h3>{t("Activity")}</h3>
                      </div>
                    </div>
                    {ledger.length === 0 ? (
                      <div className="wt-wempty-inline">
                        {t("No EVM transactions recorded yet")}
                      </div>
                    ) : (
                      <div className="wt-act-table-scroll">
                        <table className="wt-act-table">
                          <thead>
                            <tr>
                              <th>{t("Asset")}</th>
                              <th>{t("To")}</th>
                              <th>{t("Hash")}</th>
                              <th>{t("Status")}</th>
                            </tr>
                          </thead>
                          <tbody>
                            {ledger.map((tx) => (
                              <tr key={tx.id}>
                                <th scope="row" className="f-mono">
                                  {`${tx.kind === "native_transfer" ? formatReadableAmount(formatEthFromWei(tx.amountRaw)) : formatReadableAmount(tx.amountRaw)} ${tx.assetSymbol}`}
                                </th>
                                <td className="f-mono">
                                  {shortAddress(tx.toAddress, 6, 4)}
                                </td>
                                <td className="f-mono">
                                  <a
                                    className="wt-tok-ext-link"
                                    href={evmExplorerTxUrl(
                                      selected.rpc.chainId,
                                      tx.txHash,
                                    )}
                                    target="_blank"
                                    rel="noopener noreferrer"
                                    data-tooltip={tx.txHash}
                                  >
                                    {shortAddress(tx.txHash, 8, 6)}
                                  </a>
                                </td>
                                <td>
                                  <span
                                    className={`f-pill${tx.state === "broadcast" ? " is-ok" : " is-danger"}`}
                                  >
                                    {tx.state}
                                  </span>
                                </td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                    )}
                  </section>
                </div>
              ) : (
                <div className="wt-wtab-stack">
                  <section className="wt-wcard" aria-label={t("Balances")}>
                    <div className="wt-wcard-head">
                      <div className="wt-wcard-title">
                        <h3>{t("Tokens")}</h3>
                        <span className="f-pill f-mono">
                          {1 + (selBalance?.tokens.length ?? 0)}
                        </span>
                      </div>
                      {selLatency ? (
                        <span className="wt-wmeta-note f-mono">
                          {`${selLatency} ms`}
                        </span>
                      ) : null}
                    </div>

                    <div className="wt-wkpibar">
                      <div className="wt-wkpi">
                        <span>{t("ETH Balance")}</span>
                        <strong
                          className="f-mono"
                          data-tooltip={
                            selBalance
                              ? `${selBalance.balanceEth} ETH`
                              : undefined
                          }
                        >
                          {selBalance
                            ? `${formatReadableAmount(selBalance.balanceEth)} ETH`
                            : "—"}
                        </strong>
                      </div>
                      <div className="wt-wkpi">
                        <span>{t("Network")}</span>
                        <strong>
                          {selected.rpc.configured
                            ? selected.rpc.networkName ||
                              `Chain ${selected.rpc.chainId}`
                            : t("Not configured")}
                        </strong>
                      </div>
                      <div className="wt-wkpi">
                        <span>{t("Spent Today")}</span>
                        <strong
                          className="f-mono"
                          data-tooltip={`${formatEthFromWei(selected.dailySpentWei)} ETH`}
                        >
                          {`${formatReadableAmount(formatEthFromWei(selected.dailySpentWei))} ETH`}
                        </strong>
                      </div>
                    </div>

                    {assetSlices.length > 0 && selBalance && (
                      <WalletDonutChart
                        slices={assetSlices}
                        centerTop={`${formatReadableAmount(selBalance.balanceEth)} ETH`}
                        centerSub={selBalance.networkName || "EVM"}
                      />
                    )}

                    <div className="wt-hairline-table">
                      <div className="wt-hairline-row wt-tok-row">
                        <div className="wt-tok-left">
                          <span className="wt-role-icon f-mono">E</span>
                          <div className="wt-tok-meta">
                            <div className="wt-tok-title">
                              <strong>ETH</strong>
                              <span className="wt-wmeta-note">
                                {selected.rpc.networkName || "Ethereum"}
                              </span>
                            </div>
                          </div>
                        </div>
                        <div className="wt-tok-right">
                          <div className="wt-tok-val f-mono">
                            <strong
                              data-tooltip={
                                selBalance
                                  ? `${selBalance.balanceEth} ETH`
                                  : undefined
                              }
                            >
                              {selBalance
                                ? `${formatReadableAmount(selBalance.balanceEth)} ETH`
                                : "— ETH"}
                            </strong>
                          </div>
                          {selected.custody === "native_signer" &&
                            !selected.policy.frozen && (
                              <button
                                type="button"
                                className="f-icon-btn"
                                disabled={!selected.rpc.configured}
                                data-tooltip={t("Send ETH")}
                                data-tooltip-align="right"
                                aria-label={t("Send ETH")}
                                onClick={() => {
                                  const cid = selected.rpc.chainId || 1;
                                  setSendChainId(cid);
                                  setSendTokenContract("");
                                  setSendTokenSymbol(evmNativeSymbol(cid));
                                  setSendDecimals("18");
                                  setSendOpen(true);
                                }}
                              >
                                <ArrowUpRight size={13} aria-hidden="true" />
                              </button>
                            )}
                        </div>
                      </div>

                      {(selBalance?.tokens ?? []).map((tok) => (
                        <div
                          key={tok.contract}
                          className="wt-hairline-row wt-tok-row"
                        >
                          <div className="wt-tok-left">
                            <span className="wt-role-icon f-mono">
                              {tok.symbol.slice(0, 1)}
                            </span>
                            <div className="wt-tok-meta">
                              <div className="wt-tok-title">
                                <strong>{tok.symbol}</strong>
                              </div>
                              <div className="wt-tok-mint-row">
                                <button
                                  type="button"
                                  className="wt-tok-mint-btn"
                                  data-tooltip={tok.contract}
                                  onClick={() =>
                                    void handleCopy(tok.contract, tok.contract)
                                  }
                                >
                                  <span>
                                    {shortAddress(tok.contract, 6, 4)}
                                  </span>
                                  {copiedKey === tok.contract ? (
                                    <Check size={10} aria-hidden="true" />
                                  ) : (
                                    <Copy size={10} aria-hidden="true" />
                                  )}
                                </button>
                                <a
                                  className="wt-tok-ext-link"
                                  href={evmExplorerTokenUrl(
                                    selected.rpc.chainId,
                                    tok.contract,
                                  )}
                                  target="_blank"
                                  rel="noopener noreferrer"
                                  data-tooltip={t("View on Explorer")}
                                  aria-label={t("View on Explorer")}
                                >
                                  <ExternalLink size={10} aria-hidden="true" />
                                </a>
                              </div>
                            </div>
                          </div>
                          <div className="wt-tok-right">
                            <div className="wt-tok-val f-mono">
                              <strong data-tooltip={`${tok.ui} ${tok.symbol}`}>
                                {`${formatReadableAmount(tok.ui)} ${tok.symbol}`}
                              </strong>
                            </div>
                            {selected.custody === "native_signer" &&
                              !selected.policy.frozen && (
                                <button
                                  type="button"
                                  className="f-icon-btn"
                                  data-tooltip={`${t("Send")} ${tok.symbol}`}
                                  data-tooltip-align="right"
                                  aria-label={`${t("Send")} ${tok.symbol}`}
                                  onClick={() => {
                                    setSendChainId(selected.rpc.chainId || 1);
                                    setSendTokenContract(tok.contract);
                                    setSendTokenSymbol(tok.symbol);
                                    setSendDecimals(String(tok.decimals));
                                    setSendOpen(true);
                                  }}
                                >
                                  <ArrowUpRight size={13} aria-hidden="true" />
                                </button>
                              )}
                          </div>
                        </div>
                      ))}
                    </div>

                    {(() => {
                      const presets =
                        EVM_CHAIN_TOKENS[selected.rpc.chainId] ?? [];
                      if (presets.length === 0) return null;
                      return (
                        <div className="wt-preset-chips">
                          {presets.map((tok) => (
                            <button
                              key={tok.address}
                              type="button"
                              onClick={() => {
                                const prev = tokenContracts[selected.id] ?? [];
                                const next = Array.from(
                                  new Set([...prev, tok.address]),
                                );
                                setTokenContracts((p) => ({
                                  ...p,
                                  [selected.id]: next,
                                }));
                                void fetchEVMBalance(core, selected.id, next)
                                  .then((res) =>
                                    setBalances((b) => ({
                                      ...b,
                                      [selected.id]: res,
                                    })),
                                  )
                                  .catch(() => {});
                              }}
                            >
                              {`+ ${tok.symbol}`}
                            </button>
                          ))}
                        </div>
                      );
                    })()}
                    <form
                      className="wt-wform-row2"
                      onSubmit={(e) => {
                        e.preventDefault();
                        const clean = newTokenAddr.trim();
                        if (!/^0x[0-9a-fA-F]{40}$/.test(clean)) return;
                        const prev = tokenContracts[selected.id] ?? [];
                        const next = Array.from(new Set([...prev, clean]));
                        setTokenContracts((p) => ({
                          ...p,
                          [selected.id]: next,
                        }));
                        setNewTokenAddr("");
                        void fetchEVMBalance(core, selected.id, next)
                          .then((res) =>
                            setBalances((b) => ({ ...b, [selected.id]: res })),
                          )
                          .catch(() => {});
                      }}
                    >
                      <input
                        value={newTokenAddr}
                        onChange={(e) => setNewTokenAddr(e.target.value)}
                        placeholder={t("Paste ERC-20 0x contract address")}
                        spellCheck={false}
                      />
                      <button type="submit" className="wt-btn-soft">
                        <Plus size={13} aria-hidden="true" />
                        <span>{t("Check token")}</span>
                      </button>
                    </form>
                  </section>
                </div>
              )}
            </section>

            {isWideDesktop && (
              <aside
                ref={inspectorRef}
                className="wt-winspector"
                aria-label={t("Wallet Controls")}
              >
                {limitsElement}
              </aside>
            )}
          </>
        )}
      </div>

      {createOpen && (
        <Dialog
          title={t("Add EVM Wallet")}
          onClose={() => setCreateOpen(false)}
        >
          <div className="wt-form-stack">
            <div className="wt-tabs-underline" role="tablist">
              {(
                [
                  { id: "create", label: "Create New" },
                  { id: "watch", label: "Watch" },
                  { id: "restore", label: "Restore" },
                ] as const
              ).map((item) => (
                <button
                  key={item.id}
                  type="button"
                  role="tab"
                  aria-selected={createTab === item.id}
                  onClick={() => setCreateTab(item.id)}
                >
                  {t(item.label)}
                </button>
              ))}
            </div>

            <form
              className="wt-form-stack"
              onSubmit={(e) => void handleCreateSubmit(e)}
            >
              {createTab === "create" ? (
                <>
                  <div className="wt-field">
                    <span>{t("Purpose")}</span>
                    <div className="wt-purpose-grid" role="group">
                      {(
                        [
                          { id: "trading", label: "Trading", icon: TrendingUp },
                          { id: "vault", label: "Vault", icon: LockKeyhole },
                        ] as const
                      ).map((card) => {
                        const Icon = card.icon;
                        return (
                          <button
                            key={card.id}
                            type="button"
                            className="wt-purpose-card"
                            aria-pressed={createRole === card.id}
                            onClick={() => setCreateRole(card.id)}
                          >
                            <Icon size={15} aria-hidden="true" />
                            <span>{t(card.label)}</span>
                          </button>
                        );
                      })}
                    </div>
                  </div>
                  <label className="wt-field">
                    <span>{t("Wallet name")}</span>
                    <input
                      value={createName}
                      onChange={(e) => setCreateName(e.target.value)}
                      placeholder={
                        createRole === "vault" ? "EVM Vault" : "EVM Trading"
                      }
                    />
                  </label>
                  {createRole === "trading" && (
                    <label className="wt-toggle-row">
                      <span>{t("Allow AI & Bots automation")}</span>
                      <input
                        type="checkbox"
                        checked={createAllowAgents}
                        onChange={(e) => setCreateAllowAgents(e.target.checked)}
                      />
                    </label>
                  )}
                </>
              ) : createTab === "watch" ? (
                <>
                  <label className="wt-field">
                    <span>{t("Wallet name")}</span>
                    <input
                      value={watchName}
                      onChange={(e) => setWatchName(e.target.value)}
                      placeholder="EVM Watch"
                    />
                  </label>
                  <label className="wt-field">
                    <span>{t("EVM 0x address")}</span>
                    <input
                      value={watchAddress}
                      onChange={(e) => setWatchAddress(e.target.value)}
                      placeholder="0x..."
                      spellCheck={false}
                      required
                    />
                  </label>
                </>
              ) : (
                <>
                  <label className="wt-field">
                    <span>{t("Encrypted backup file")}</span>
                    <input
                      type="file"
                      accept=".json,application/json"
                      onChange={async (e) => {
                        const f = e.target.files?.[0];
                        if (f) setRestoreText(await f.text());
                      }}
                    />
                  </label>
                  <label className="wt-field">
                    <span>{t("Wallet name")}</span>
                    <input
                      value={restoreName}
                      onChange={(e) => setRestoreName(e.target.value)}
                      placeholder={t("Restored Wallet")}
                    />
                  </label>
                  <label className="wt-field">
                    <span>{t("Backup passphrase")}</span>
                    <input
                      type="password"
                      minLength={12}
                      value={restorePass}
                      onChange={(e) => setRestorePass(e.target.value)}
                      required
                    />
                  </label>
                </>
              )}

              <label className="wt-field">
                <span>
                  {defaultRpc?.configured
                    ? `${t("Custom RPC URL (optional · inherits")} ${formatEndpointUrl(defaultRpc.host)})`
                    : t("RPC URL (optional)")}
                </span>
                <input
                  type="url"
                  value={createRpcUrl}
                  onChange={(e) => setCreateRpcUrl(e.target.value)}
                  placeholder="https://..."
                  spellCheck={false}
                />
              </label>

              <button type="submit" className="wt-btn-rose" disabled={busy}>
                {createTab === "watch" ? (
                  <Eye size={15} aria-hidden="true" />
                ) : (
                  <Shield size={15} aria-hidden="true" />
                )}
                <span>
                  {createTab === "watch"
                    ? t("Add Watch Wallet")
                    : createTab === "restore"
                      ? t("Restore wallet")
                      : t("Create EVM Wallet")}
                </span>
              </button>
            </form>
          </div>
        </Dialog>
      )}

      {receiveOpen && selected && (
        <EvmReceiveModal
          core={core}
          wallet={selected}
          solanaWallets={solanaWallets}
          t={t}
          onClose={() => setReceiveOpen(false)}
        />
      )}

      {bridgeOpen && selected && (
        <EvmBridgeModal
          core={core}
          wallet={selected}
          evmWallets={wallets}
          solanaWallets={solanaWallets}
          addressBook={addressBook}
          runWithStepUp={runWithStepUp}
          busy={busy}
          setBusy={setBusy}
          onSuccess={async (entry) => {
            await onReload();
            await refreshBalance(selected);
            setLedger((prev) => [entry, ...prev]);
            setNotice(
              `${t("Transaction submitted")} · ${shortAddress(entry.txHash, 8, 6)}`,
            );
          }}
          t={t}
          onClose={() => setBridgeOpen(false)}
        />
      )}

      {sendOpen && selected && (
        <Dialog
          title={`${t("Send")} · ${selected.name}`}
          onClose={() => setSendOpen(false)}
        >
          <form
            className="wt-form-stack"
            onSubmit={(e) => void handleSendSubmit(e)}
          >
            <div className="wt-field">
              <div className="wt-field-help-head">
                <label htmlFor="evm-send-chain">{t("Network")}</label>
                <span
                  className="wt-help-tip"
                  data-tooltip={t(
                    "Same 0x wallet address works on Ethereum L1 and L2 rollups (Arbitrum, Base, Optimism, Polygon). Balances and ERC-20 contracts are specific to the selected network.",
                  )}
                >
                  <CircleHelp size={13} aria-hidden="true" />
                </span>
              </div>
              <select
                id="evm-send-chain"
                className="wt-wallet-select"
                aria-label={t("Network")}
                value={String(sendChainId)}
                onChange={(e) => {
                  const nextCid = Number(e.target.value) || 1;
                  setSendChainId(nextCid);
                  setSendTokenContract("");
                  setSendTokenSymbol(evmNativeSymbol(nextCid));
                  setSendDecimals("18");
                  setSendPrivateQuote(null);
                  if (nextCid === 137) setSendPrivate(false);
                }}
              >
                {PUBLIC_EVM_RPC_PRESETS.map((c) => (
                  <option key={c.chainId} value={String(c.chainId)}>
                    {c.label}
                  </option>
                ))}
              </select>
            </div>

            <div className="wt-preset-chips">
              <button
                type="button"
                aria-pressed={!sendTokenContract.trim()}
                onClick={() => {
                  setSendTokenContract("");
                  setSendTokenSymbol(evmNativeSymbol(sendChainId));
                  setSendDecimals("18");
                  setSendPrivateQuote(null);
                  if (sendChainId === 137) setSendPrivate(false);
                }}
              >
                {evmNativeSymbol(sendChainId)}
              </button>
              {(EVM_CHAIN_TOKENS[sendChainId] ?? []).map((tok) => (
                <button
                  key={`${sendChainId}-${tok.address}`}
                  type="button"
                  aria-pressed={
                    sendTokenContract.trim().toLowerCase() ===
                    tok.address.toLowerCase()
                  }
                  onClick={() => {
                    setSendTokenContract(tok.address);
                    setSendTokenSymbol(tok.symbol);
                    setSendDecimals(String(tok.decimals));
                    setSendPrivateQuote(null);
                    if (tok.symbol !== "USDC") setSendPrivate(false);
                  }}
                >
                  {tok.symbol}
                </button>
              ))}
            </div>
            <label className="wt-field">
              <span>{t("To (@wallet:handle or 0x address)")}</span>
              <input
                value={sendTo}
                onChange={(e) => {
                  setSendTo(e.target.value);
                  setSendPrivateQuote(null);
                }}
                placeholder="@wallet:evm-vault or 0x..."
                spellCheck={false}
                required
              />
            </label>
            {(otherWallets.length > 0 || evmAddressBook.length > 0) && (
              <label className="wt-field">
                <span>{t("Saved recipient")}</span>
                <select
                  className="wt-wallet-select"
                  value={sendTo}
                  onChange={(e) => {
                    if (e.target.value) {
                      setSendTo(e.target.value);
                      setSendPrivateQuote(null);
                    }
                  }}
                >
                  <option value="">
                    {t("Select saved wallet or contact…")}
                  </option>
                  {otherWallets.map((w) => (
                    <option key={w.id} value={w.handle}>
                      {`${w.name} (${shortAddress(w.address, 6, 4)})`}
                    </option>
                  ))}
                  {evmAddressBook.map((ab) => (
                    <option key={ab.id} value={ab.address}>
                      {`${ab.label} (${shortAddress(ab.address, 6, 4)})`}
                    </option>
                  ))}
                </select>
              </label>
            )}

            <label className="wt-field">
              <span>{t("Amount")}</span>
              <input
                value={sendAmount}
                onChange={(e) => {
                  setSendAmount(e.target.value);
                  setSendPrivateQuote(null);
                }}
                placeholder="0.05"
                inputMode="decimal"
                required
              />
            </label>

            {canEvmPrivateSend && (
              <div className="wt-pal-box">
                <label className="wt-toggle-row">
                  <span className="wt-pal-label">
                    <Shield size={13} aria-hidden="true" />
                    <strong>{t("Private Send")}</strong>
                  </span>
                  <input
                    type="checkbox"
                    checked={sendPrivate}
                    onChange={(e) => {
                      setSendPrivate(e.target.checked);
                      setSendPrivateQuote(null);
                    }}
                  />
                </label>
                {sendPrivate && (
                  <span className="wt-wmeta-note">
                    {t(
                      "Solver-routed via NEAR Intents to break the direct explorer link. For zero-knowledge privacy, bridge to Zcash (Zodl/Zashi).",
                    )}
                  </span>
                )}
              </div>
            )}

            {!sendPrivate && (
              <details
                className="wt-wadv"
                open={sendTokenContract ? true : undefined}
              >
                <summary>{t("ERC-20 token (optional)")}</summary>
                <div className="wt-form-stack wt-wadv-body">
                  <label className="wt-field">
                    <span>{t("Token contract (0x...)")}</span>
                    <input
                      value={sendTokenContract}
                      onChange={(e) => setSendTokenContract(e.target.value)}
                      placeholder="0x..."
                      spellCheck={false}
                    />
                  </label>
                  <div className="wt-wform-row2">
                    <label className="wt-field">
                      <span>{t("Symbol")}</span>
                      <input
                        value={sendTokenSymbol}
                        onChange={(e) => setSendTokenSymbol(e.target.value)}
                        placeholder="USDC"
                      />
                    </label>
                    <label className="wt-field">
                      <span>{t("Decimals")}</span>
                      <input
                        type="number"
                        min="0"
                        max="18"
                        value={sendDecimals}
                        onChange={(e) => setSendDecimals(e.target.value)}
                      />
                    </label>
                  </div>
                </div>
              </details>
            )}

            <button type="submit" className="wt-btn-rose" disabled={busy}>
              <ArrowUpRight size={14} aria-hidden="true" />
              <span>
                {sendPrivate && canEvmPrivateSend
                  ? t("Get Private Quote")
                  : t("Sign & Broadcast")}
              </span>
            </button>

            {sendPrivate && canEvmPrivateSend && sendPrivateQuote && (
              <div className="wt-review-box">
                <div className="wt-review-kv">
                  <span>{t("Route")}</span>
                  <span className="f-mono">
                    {sendPrivateQuote.routeSummary}
                  </span>
                </div>
                <div className="wt-review-kv">
                  <span>{t("Receive")}</span>
                  <strong className="f-mono">
                    {`${sendPrivateQuote.receiveAmount} ${sendPrivateQuote.asset}`}
                  </strong>
                </div>
                <div className="wt-review-kv">
                  <span>{t("Provider + Network fee")}</span>
                  <span className="f-mono">
                    {`$${(sendPrivateQuote.providerFeeUsd + sendPrivateQuote.networkFeeUsd).toFixed(2)} · ~${Math.round(sendPrivateQuote.etaSeconds)}s`}
                  </span>
                </div>
                {sendPrivateQuote.warning && (
                  <div className="wt-wmeta-note">
                    {sendPrivateQuote.warning}
                  </div>
                )}
                {sendPrivateQuote.depositReady &&
                  sendPrivateQuote.depositAddress && (
                    <button
                      type="button"
                      className="wt-btn-rose"
                      disabled={busy}
                      onClick={() => void handleExecuteEvmPrivateSend()}
                    >
                      {t("Sign & Private Send")}
                    </button>
                  )}
              </div>
            )}
          </form>
        </Dialog>
      )}

      {backupOpen && selected && (
        <Dialog
          title={`${t("Encrypted backup")} · ${selected.name}`}
          onClose={() => setBackupOpen(false)}
        >
          <form
            className="wt-form-stack"
            onSubmit={(e) => void handleBackupSubmit(e)}
          >
            <label className="wt-field">
              <span>{t("Backup passphrase (min 12 chars)")}</span>
              <input
                type="password"
                minLength={12}
                value={backupPass}
                onChange={(e) => setBackupPass(e.target.value)}
                required
              />
            </label>
            {backupFp && (
              <div className="wt-notice-ok f-mono">{`SHA-256: ${backupFp.slice(0, 20)}…`}</div>
            )}
            <button type="submit" className="wt-btn-rose" disabled={busy}>
              <Download size={14} aria-hidden="true" />
              <span>{t("Download Encrypted Backup")}</span>
            </button>
          </form>
        </Dialog>
      )}

      {exportOpen && selected && (
        <Dialog
          title={`${t("Export Private Key")} · ${selected.name}`}
          onClose={() => {
            setRevealedKey(null);
            setExportOpen(false);
          }}
        >
          <div className="wt-form-stack">
            {revealedKey ? (
              <div className="wt-review-box">
                <div className="wt-review-kv">
                  <span>{t("Private Key")}</span>
                  <code className="f-mono">{revealedKey.privateKeyHex}</code>
                </div>
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => void handleCopy(revealedKey.privateKeyHex)}
                >
                  <Copy size={13} aria-hidden="true" />
                  <span>{t(copiedAddr ? "Copied" : "Copy key")}</span>
                </button>
              </div>
            ) : (
              <form
                className="wt-form-stack"
                onSubmit={(e) => void handleExportRawKey(e)}
              >
                <label className="wt-toggle-row">
                  <span>
                    {t(
                      "I understand exporting the raw key reduces signer custody protection.",
                    )}
                  </span>
                  <input
                    type="checkbox"
                    checked={exportAck}
                    onChange={(e) => setExportAck(e.target.checked)}
                    required
                  />
                </label>
                <button
                  type="submit"
                  className="wt-btn-rose"
                  disabled={busy || !exportAck}
                >
                  <KeyRound size={14} aria-hidden="true" />
                  <span>{t("Reveal Private Key")}</span>
                </button>
              </form>
            )}
          </div>
        </Dialog>
      )}
    </>
  );
}
