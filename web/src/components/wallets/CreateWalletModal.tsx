import { useState, type FormEvent } from "react";
import {
  Bot,
  Check,
  Download,
  Eye,
  Layers,
  LockKeyhole,
  Pickaxe,
  Shield,
  TrendingUp,
} from "../../icons";
import { Dialog } from "../shared";
import type { SolanaWallet, WalletRole, WalletRPCStatus } from "../../wallets";
import { SolanaRpcPicker } from "./SolanaRpcPicker";
import {
  clearRpcSecrets,
  defaultLimitsForRole,
  defaultRpcState,
  resolveRpcUrl,
  rolePlaceholderName,
  rpcProviderLabel,
  shortAddress,
  type RpcClusterChoice,
  type RpcFieldState,
} from "./wallet-helpers";

export type CreateModalTab = "create" | "cluster" | "watch" | "restore";

const PURPOSE_CAPABILITY_SUMMARY: Record<string, string> = {
  mining: "Auto-reveal, auto-claim & optional Vault sweep within round caps",
  trading: "1-click swaps, limit & DCA orders, DeFi, transfers & private send",
  agent: "Autonomous AI & Tasks swaps under caps · External transfers off",
  vault: "Cold storage · Manual owner approval for every withdrawal",
};

const PURPOSE_CARDS: readonly {
  id: WalletRole;
  label: string;
  icon: typeof Pickaxe;
}[] = [
  { id: "mining", label: "WEN Mining", icon: Pickaxe },
  { id: "trading", label: "Trading", icon: TrendingUp },
  { id: "agent", label: "AI & Bots", icon: Bot },
  { id: "vault", label: "Vault", icon: LockKeyhole },
];

export function CreateWalletModal({
  initialTab = "create",
  initialRole = "mining",
  initialCluster,
  defaultRpc = null,
  createdWallet = null,
  busy,
  t,
  onClose,
  onCreateNative,
  onAttachExternal,
  onRestoreBackup,
  onActivateMining,
  onActivateTrading,
  onOpenCreateCluster,
  onOpenImportCluster,
}: {
  initialTab?: CreateModalTab;
  initialRole?: WalletRole;
  initialCluster?: RpcClusterChoice;
  defaultRpc?: WalletRPCStatus | null;
  createdWallet?: SolanaWallet | null;
  busy: boolean;
  t: (key: string) => string;
  onClose: () => void;
  onCreateNative: (req: {
    name: string;
    role: WalletRole;
    rpcUrl: string;
    maxPerTxSol?: string;
    maxDailySol?: string;
  }) => Promise<SolanaWallet | null>;
  onAttachExternal: (req: {
    custody: "watch_only";
    name: string;
    role: WalletRole;
    publicKey: string;
    rpcUrl: string;
  }) => Promise<SolanaWallet | null>;
  onRestoreBackup: (req: {
    archive: unknown;
    passphrase: string;
    name: string;
    rpcUrl: string;
  }) => Promise<SolanaWallet | null>;
  onActivateMining: (wallet: SolanaWallet) => Promise<void>;
  onActivateTrading: (wallet: SolanaWallet) => Promise<void>;
  onOpenCreateCluster?: () => void;
  onOpenImportCluster?: () => void;
}) {
  const [tab, setTab] = useState<CreateModalTab>(initialTab);
  const [localError, setLocalError] = useState("");
  const hasGlobalRpc = Boolean(defaultRpc?.configured);

  // Create New state
  const [role, setRole] = useState<WalletRole>(
    initialRole === "watch" ? "mining" : initialRole,
  );
  const [name, setName] = useState("");
  const initLimits = defaultLimitsForRole(
    initialRole === "watch" ? "mining" : initialRole,
  );
  const [maxPerTxSol, setMaxPerTxSol] = useState(initLimits.perTxSol);
  const [maxDailySol, setMaxDailySol] = useState(initLimits.dailySol);
  const defaultCluster: RpcClusterChoice = initialCluster ?? "mainnet-beta";
  const [clusterTouched, setClusterTouched] = useState(Boolean(initialCluster));
  const [useCustomCreateRpc, setUseCustomCreateRpc] = useState(!hasGlobalRpc);
  const [rpcState, setRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState(defaultCluster, hasGlobalRpc ? "custom" : "public"),
  );

  // Watch state
  const [extName, setExtName] = useState("");
  const [extPubKey, setExtPubKey] = useState("");
  const [useCustomExtRpc, setUseCustomExtRpc] = useState(!hasGlobalRpc);
  const [extRpcState, setExtRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState(defaultCluster, hasGlobalRpc ? "custom" : "public"),
  );

  // Restore state
  const [restoreArchiveText, setRestoreArchiveText] = useState("");
  const [restoreName, setRestoreName] = useState("");
  const [restorePassphrase, setRestorePassphrase] = useState("");
  const [useCustomRestoreRpc, setUseCustomRestoreRpc] = useState(!hasGlobalRpc);
  const [restoreRpcState, setRestoreRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState(defaultCluster, "custom"),
  );

  function handleClose() {
    setRpcState((p) => clearRpcSecrets(p));
    setExtRpcState((p) => clearRpcSecrets(p));
    setRestoreRpcState((p) => clearRpcSecrets(p));
    setRestorePassphrase("");
    setRestoreArchiveText("");
    onClose();
  }

  async function handleCreateSubmit(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    const needCustom = useCustomCreateRpc || !hasGlobalRpc;
    const rpcUrl = needCustom ? resolveRpcUrl(rpcState) : "";
    if (needCustom && !rpcUrl) {
      setLocalError(t("Enter an RPC URL"));
      return;
    }
    await onCreateNative({
      name: name.trim() || rolePlaceholderName(role),
      role,
      rpcUrl,
      ...(role !== "vault" && role !== "watch"
        ? {
            maxPerTxSol: maxPerTxSol.trim(),
            maxDailySol: maxDailySol.trim(),
          }
        : {}),
    });
    setRpcState((p) => clearRpcSecrets(p));
  }

  async function handleAttachSubmit(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    const needCustom = useCustomExtRpc || !hasGlobalRpc;
    const rpcUrl = needCustom ? resolveRpcUrl(extRpcState) : "";
    if (needCustom && !rpcUrl) {
      setLocalError(t("Enter an RPC URL"));
      return;
    }
    const attached = await onAttachExternal({
      custody: "watch_only",
      name: extName.trim() || "Watch Wallet",
      role: "watch",
      publicKey: extPubKey.trim(),
      rpcUrl,
    });
    if (attached) {
      handleClose();
    }
  }

  async function handleRestoreSubmit(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    const needCustom = useCustomRestoreRpc || !hasGlobalRpc;
    const rpcUrl = needCustom ? resolveRpcUrl(restoreRpcState) : "";
    if (needCustom && !rpcUrl) {
      setLocalError(t("Enter an RPC URL"));
      return;
    }
    let parsed: unknown;
    try {
      parsed = JSON.parse(restoreArchiveText);
    } catch {
      setLocalError(t("Invalid backup file"));
      return;
    }
    await onRestoreBackup({
      archive: parsed,
      passphrase: restorePassphrase,
      name: restoreName.trim(),
      rpcUrl,
    });
  }

  function renderRpcSection(
    useCustom: boolean,
    setUseCustom: (v: boolean) => void,
    state: RpcFieldState,
    setState: (next: RpcFieldState) => void,
  ) {
    const handleRpcChange = (next: RpcFieldState) => {
      if (next.cluster !== state.cluster) {
        setClusterTouched(true);
      }
      setState(next);
    };
    if (!hasGlobalRpc) {
      return <SolanaRpcPicker state={state} onChange={handleRpcChange} t={t} />;
    }
    return (
      <div className="wt-rpc-inherit-box">
        <div className="wt-rpc-inherit-row">
          <div>
            <span className="wt-wmeta-note">{t("Default RPC")}</span>
            <strong>{rpcProviderLabel(defaultRpc?.host)}</strong>
          </div>
          <button
            type="button"
            className="wt-btn-soft"
            onClick={() => setUseCustom(!useCustom)}
          >
            {useCustom ? t("Use default RPC") : t("Override RPC")}
          </button>
        </div>
        {useCustom && (
          <SolanaRpcPicker state={state} onChange={handleRpcChange} t={t} />
        )}
      </div>
    );
  }

  if (createdWallet) {
    const isMining = createdWallet.role === "mining";
    return (
      <Dialog title={t("Wallet Created")} onClose={handleClose}>
        <div className="wt-form-stack">
          <div className="wt-review-box">
            <div className="wt-review-kv">
              <span>{t("Wallet")}</span>
              <strong>{createdWallet.name}</strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Address")}</span>
              <code className="f-mono">
                {shortAddress(createdWallet.publicKey, 8, 8)}
              </code>
            </div>
            <div className="wt-review-kv">
              <span>{t("RPC endpoint")}</span>
              <code className="f-mono">
                {createdWallet.rpc.host ||
                  rpcProviderLabel(createdWallet.rpc.host)}
              </code>
            </div>
          </div>

          <div className="wt-wcreated-next">
            <strong>
              {isMining
                ? t("Ready for WEN Mining?")
                : createdWallet.role === "agent"
                  ? t("Ready for AI & Bots?")
                  : t("Ready for Trading & Swaps?")}
            </strong>
            <span className="wt-wmeta-note">
              {isMining
                ? "0.5 SOL / round · 5 SOL / day · Auto with limits"
                : createdWallet.role === "agent"
                  ? "0.25 SOL / trade · 1 SOL / day · Swaps & orders only"
                  : "1 SOL / trade · 5 SOL / day · Swaps, DeFi & transfers"}
            </span>
          </div>

          <div className="wt-rail-btns">
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              onClick={handleClose}
            >
              {t("Later")}
            </button>
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={busy}
              onClick={async () => {
                if (isMining) {
                  await onActivateMining(createdWallet);
                } else {
                  await onActivateTrading(createdWallet);
                }
              }}
            >
              <Check size={14} aria-hidden="true" />
              <span>
                {isMining ? t("Activate for Mining") : t("Enable Trading")}
              </span>
            </button>
          </div>
        </div>
      </Dialog>
    );
  }

  return (
    <Dialog title={t("Add Wallet")} onClose={handleClose}>
      <div className="wt-form-stack">
        <div className="wt-tabs-underline" role="tablist">
          {(
            [
              { id: "create", label: "Create New" },
              ...(onOpenCreateCluster || onOpenImportCluster
                ? [{ id: "cluster", label: "Cluster" } as const]
                : []),
              { id: "watch", label: "Watch" },
              { id: "restore", label: "Restore" },
            ] as const
          ).map((item) => (
            <button
              key={item.id}
              type="button"
              role="tab"
              aria-selected={tab === item.id}
              onClick={() => {
                setTab(item.id);
                setLocalError("");
              }}
            >
              {t(item.label)}
            </button>
          ))}
        </div>

        {localError && <div className="wt-notice-err">{localError}</div>}

        {tab === "cluster" ? (
          <div className="wt-form-stack">
            <span className="wt-wmeta-note">
              {t(
                "Create or import a linked wallet fleet derived from a single recovery seed.",
              )}
            </span>
            <div className="wt-rail-btns">
              {onOpenCreateCluster && (
                <button
                  type="button"
                  className="wt-btn-rose-sm"
                  disabled={busy}
                  onClick={() => {
                    handleClose();
                    onOpenCreateCluster();
                  }}
                >
                  <Layers size={14} aria-hidden="true" />
                  <span>{t("Create Wallet Cluster")}</span>
                </button>
              )}
              {onOpenImportCluster && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy}
                  onClick={() => {
                    handleClose();
                    onOpenImportCluster();
                  }}
                >
                  <Download size={14} aria-hidden="true" />
                  <span>{t("Import Cluster")}</span>
                </button>
              )}
            </div>
          </div>
        ) : tab === "create" ? (
          <form
            className="wt-form-stack"
            onSubmit={(e) => void handleCreateSubmit(e)}
          >
            <div className="wt-field">
              <span>{t("Purpose")}</span>
              <div
                className="wt-purpose-grid"
                role="group"
                aria-label={t("Purpose")}
              >
                {PURPOSE_CARDS.map((card) => {
                  const Icon = card.icon;
                  const active = role === card.id;
                  return (
                    <button
                      key={card.id}
                      type="button"
                      className="wt-purpose-card"
                      aria-pressed={active}
                      onClick={() => {
                        setRole(card.id);
                        const nextLimits = defaultLimitsForRole(card.id);
                        setMaxPerTxSol(nextLimits.perTxSol);
                        setMaxDailySol(nextLimits.dailySol);
                        if (!clusterTouched) {
                          setRpcState((prev) => ({
                            ...prev,
                            cluster: "mainnet-beta",
                          }));
                        }
                      }}
                    >
                      <Icon size={15} aria-hidden="true" />
                      <span>{t(card.label)}</span>
                    </button>
                  );
                })}
              </div>
              {PURPOSE_CAPABILITY_SUMMARY[role] && (
                <span className="wt-wmeta-note">
                  {t(PURPOSE_CAPABILITY_SUMMARY[role])}
                </span>
              )}
            </div>

            <label className="wt-field">
              <span>{t("Wallet name")}</span>
              <input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={rolePlaceholderName(role)}
              />
            </label>

            {role !== "vault" && role !== "watch" && (
              <div className="wt-limits-pair">
                <label className="wt-field">
                  <span>
                    {role === "mining"
                      ? t("Max per round (SOL)")
                      : t("Max per trade (SOL)")}
                  </span>
                  <input
                    value={maxPerTxSol}
                    onChange={(e) => setMaxPerTxSol(e.target.value)}
                    placeholder={defaultLimitsForRole(role).perTxSol}
                  />
                </label>
                <label className="wt-field">
                  <span>{t("Daily limit (SOL)")}</span>
                  <input
                    value={maxDailySol}
                    onChange={(e) => setMaxDailySol(e.target.value)}
                    placeholder={defaultLimitsForRole(role).dailySol}
                  />
                </label>
              </div>
            )}

            {renderRpcSection(
              useCustomCreateRpc,
              setUseCustomCreateRpc,
              rpcState,
              setRpcState,
            )}

            <button type="submit" className="wt-btn-rose" disabled={busy}>
              <Shield size={15} aria-hidden="true" />
              <span>{t("Create Wallet")}</span>
            </button>
          </form>
        ) : tab === "watch" ? (
          <form
            className="wt-form-stack"
            onSubmit={(e) => void handleAttachSubmit(e)}
          >
            <label className="wt-field">
              <span>{t("Wallet name")}</span>
              <input
                value={extName}
                onChange={(e) => setExtName(e.target.value)}
                placeholder="Watch Wallet"
              />
            </label>

            <label className="wt-field">
              <span>{t("Solana Address")}</span>
              <input
                value={extPubKey}
                onChange={(e) => setExtPubKey(e.target.value)}
                placeholder={t("Paste Solana address")}
                spellCheck={false}
                required
              />
            </label>

            {renderRpcSection(
              useCustomExtRpc,
              setUseCustomExtRpc,
              extRpcState,
              setExtRpcState,
            )}

            <button type="submit" className="wt-btn-rose" disabled={busy}>
              <Eye size={15} aria-hidden="true" />
              <span>{t("Add Watch Wallet")}</span>
            </button>
          </form>
        ) : (
          <form
            className="wt-form-stack"
            onSubmit={(e) => void handleRestoreSubmit(e)}
          >
            <label className="wt-field">
              <span>{t("Encrypted backup file")}</span>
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
                placeholder={t("Restored Wallet")}
              />
            </label>

            {renderRpcSection(
              useCustomRestoreRpc,
              setUseCustomRestoreRpc,
              restoreRpcState,
              setRestoreRpcState,
            )}

            <label className="wt-field">
              <span>{t("Backup passphrase")}</span>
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
              <span>{t("Restore wallet")}</span>
            </button>
          </form>
        )}
      </div>
    </Dialog>
  );
}
