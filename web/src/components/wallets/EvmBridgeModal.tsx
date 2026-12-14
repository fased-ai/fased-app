import { useMemo, useState, type FormEvent } from "react";
import { ArrowLeftRight } from "../../icons";
import { Dialog } from "../shared";
import {
  quoteEVMBridge,
  sendEVMBridge,
  type EVMBridgeDestChain,
  type EVMBridgeQuoteResponse,
  type EVMLedgerEntry,
  type EVMNearIntentsChain,
  type EVMWallet,
} from "../../evm-wallets";
import type {
  AddressBookEntry,
  CoreRequestOnly,
  SolanaWallet,
} from "../../wallets";
import { shortAddress } from "./wallet-helpers";

type StepUpRunner = (
  action: string,
  walletId: string,
  fn: (stepUpToken?: string) => Promise<void>,
  initialToken?: string,
  bindingDigest?: string,
  summary?: { label: string; value: string; mono?: boolean }[],
) => Promise<boolean>;

const SOURCE_NETWORKS: {
  id: EVMNearIntentsChain;
  label: string;
  chainId: number;
  supportsEth: boolean;
}[] = [
  { id: "arbitrum", label: "Arbitrum", chainId: 42161, supportsEth: true },
  { id: "base", label: "Base", chainId: 8453, supportsEth: true },
  { id: "ethereum", label: "Ethereum", chainId: 1, supportsEth: true },
  { id: "optimism", label: "Optimism", chainId: 10, supportsEth: true },
  { id: "polygon", label: "Polygon", chainId: 137, supportsEth: false },
];

const DEST_OPTIONS: {
  id: string;
  chain: EVMBridgeDestChain;
  asset: "SOL" | "USDC" | "ETH" | "ZEC" | "BTC";
  label: string;
  kind: "solana" | "evm" | "zcash" | "bitcoin";
}[] = [
  {
    id: "solana:SOL",
    chain: "solana",
    asset: "SOL",
    label: "Solana (SOL)",
    kind: "solana",
  },
  {
    id: "solana:USDC",
    chain: "solana",
    asset: "USDC",
    label: "Solana (USDC)",
    kind: "solana",
  },
  {
    id: "zcash:ZEC",
    chain: "zcash",
    asset: "ZEC",
    label: "Zcash (ZEC · Zodl)",
    kind: "zcash",
  },
  {
    id: "bitcoin:BTC",
    chain: "bitcoin",
    asset: "BTC",
    label: "Bitcoin (BTC)",
    kind: "bitcoin",
  },
  {
    id: "hypercore:USDC",
    chain: "hypercore",
    asset: "USDC",
    label: "Hyperliquid Core (USDC)",
    kind: "evm",
  },
  {
    id: "arbitrum:USDC",
    chain: "arbitrum",
    asset: "USDC",
    label: "Arbitrum (USDC)",
    kind: "evm",
  },
  {
    id: "base:USDC",
    chain: "base",
    asset: "USDC",
    label: "Base (USDC)",
    kind: "evm",
  },
  {
    id: "ethereum:USDC",
    chain: "ethereum",
    asset: "USDC",
    label: "Ethereum (USDC)",
    kind: "evm",
  },
  {
    id: "optimism:USDC",
    chain: "optimism",
    asset: "USDC",
    label: "Optimism (USDC)",
    kind: "evm",
  },
  {
    id: "polygon:USDC",
    chain: "polygon",
    asset: "USDC",
    label: "Polygon (USDC)",
    kind: "evm",
  },
];

function initialSourceChainForWallet(chainId: number): EVMNearIntentsChain {
  const match = SOURCE_NETWORKS.find((n) => n.chainId === chainId);
  return match ? match.id : "arbitrum";
}

export function EvmBridgeModal({
  core,
  wallet,
  evmWallets,
  solanaWallets = [],
  addressBook = [],
  runWithStepUp,
  busy,
  setBusy,
  onSuccess,
  t,
  onClose,
}: {
  core: CoreRequestOnly;
  wallet: EVMWallet;
  evmWallets: EVMWallet[];
  solanaWallets?: SolanaWallet[];
  addressBook?: AddressBookEntry[];
  runWithStepUp: StepUpRunner;
  busy: boolean;
  setBusy: (v: boolean) => void;
  onSuccess: (entry: EVMLedgerEntry) => Promise<void>;
  t: (key: string) => string;
  onClose: () => void;
}) {
  const [sourceChain, setSourceChain] = useState<EVMNearIntentsChain>(() =>
    initialSourceChainForWallet(wallet.rpc.chainId),
  );
  const [sourceAsset, setSourceAsset] = useState<"ETH" | "USDC">(() =>
    wallet.rpc.chainId === 137 ? "USDC" : "USDC",
  );
  const [destOptionId, setDestOptionId] = useState<string>("solana:SOL");
  const [amount, setAmount] = useState("25");
  const [destAddr, setDestAddr] = useState(solanaWallets[0]?.publicKey || "");
  const [quote, setQuote] = useState<EVMBridgeQuoteResponse | null>(null);
  const [localError, setLocalError] = useState("");
  const [quoting, setQuoting] = useState(false);

  const sourceNet = useMemo(
    () =>
      SOURCE_NETWORKS.find((n) => n.id === sourceChain) || SOURCE_NETWORKS[0],
    [sourceChain],
  );
  const destOption = useMemo(
    () => DEST_OPTIONS.find((d) => d.id === destOptionId) || DEST_OPTIONS[0],
    [destOptionId],
  );
  const solanaContacts = useMemo(
    () => addressBook.filter((e) => e.chain === "solana"),
    [addressBook],
  );
  const evmContacts = useMemo(
    () => addressBook.filter((e) => e.chain !== "solana"),
    [addressBook],
  );

  async function handleQuoteSubmit(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    const amtClean = amount.trim();
    const destClean = destAddr.trim();
    if (!amtClean || Number(amtClean) <= 0) {
      setLocalError(t("Enter an amount greater than 0"));
      return;
    }
    if (!destClean) {
      setLocalError(
        destOption.kind === "zcash"
          ? t("Enter a valid Zcash address")
          : destOption.kind === "bitcoin"
            ? t("Enter a valid Bitcoin address")
            : destOption.kind === "solana"
              ? t("Enter a valid Solana address")
              : t("Enter a valid 0x destination address"),
      );
      return;
    }
    setQuoting(true);
    try {
      const effAsset: "ETH" | "USDC" = sourceNet.supportsEth
        ? sourceAsset
        : "USDC";
      const q = await quoteEVMBridge(core, {
        sourceWalletId: wallet.id,
        sourceChain,
        sourceAsset: effAsset,
        amountHuman: amtClean,
        destinationChain: destOption.chain,
        destinationAsset: destOption.asset,
        destinationAddress: destClean,
      });
      setQuote(q);
    } catch (err) {
      setLocalError(
        err instanceof Error ? err.message : t("Could not quote bridge"),
      );
    } finally {
      setQuoting(false);
    }
  }

  async function handleExecuteBridge() {
    if (!quote?.depositAddress) return;
    setLocalError("");
    setBusy(true);
    try {
      await runWithStepUp(
        "evm-send",
        wallet.id,
        async (stepUpToken) => {
          const res = await sendEVMBridge(
            core,
            {
              sourceWalletId: wallet.id,
              sourceChain: quote.sourceChain as EVMNearIntentsChain,
              sourceAsset: quote.sourceAsset === "ETH" ? "ETH" : "USDC",
              amountHuman: quote.amountHuman,
              destinationChain: quote.destinationChain as EVMBridgeDestChain,
              destinationAsset: quote.destinationAsset,
              destinationAddress: quote.destinationAddress,
              depositAddress: quote.depositAddress!,
            },
            stepUpToken,
          );
          await onSuccess(res.entry);
          onClose();
        },
        undefined,
        undefined,
        [
          { label: t("From"), value: wallet.name },
          { label: t("Route"), value: quote.routeSummary },
          {
            label: t("Amount"),
            value: `${quote.amountHuman} ${quote.sourceAsset}`,
          },
          {
            label: t("Receive"),
            value: `≈ ${quote.receiveAmount} ${quote.receiveSymbol}`,
          },
        ],
      );
    } catch (err) {
      setLocalError(
        err instanceof Error
          ? err.message
          : t("Could not send bridge transfer"),
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog title={`${t("Bridge")} · ${wallet.name}`} onClose={onClose}>
      <form
        className="wt-form-stack"
        onSubmit={(e) => void handleQuoteSubmit(e)}
      >
        {localError && (
          <div className="wt-notice-err" role="alert">
            {localError}
          </div>
        )}

        <div className="wt-wform-row2">
          <label className="wt-field">
            <span>{t("Source Network")}</span>
            <select
              value={sourceChain}
              onChange={(e) => {
                const next = e.target.value as EVMNearIntentsChain;
                setSourceChain(next);
                if (next === "polygon") setSourceAsset("USDC");
                setQuote(null);
              }}
            >
              {SOURCE_NETWORKS.map((n) => (
                <option key={n.id} value={n.id}>
                  {n.label}
                </option>
              ))}
            </select>
          </label>

          <label className="wt-field">
            <span>{t("Source Asset")}</span>
            <div className="f-seg" role="group" aria-label={t("Source Asset")}>
              <button
                type="button"
                aria-pressed={sourceAsset === "USDC"}
                onClick={() => {
                  setSourceAsset("USDC");
                  setAmount("25");
                  setQuote(null);
                }}
              >
                USDC
              </button>
              <button
                type="button"
                aria-pressed={sourceAsset === "ETH"}
                disabled={!sourceNet.supportsEth}
                onClick={() => {
                  setSourceAsset("ETH");
                  setAmount("0.05");
                  setQuote(null);
                }}
              >
                ETH
              </button>
            </div>
          </label>
        </div>

        <div className="wt-wform-row2">
          <label className="wt-field">
            <span>{t("Destination Chain")}</span>
            <select
              value={destOptionId}
              onChange={(e) => {
                const nextId = e.target.value;
                const nextOpt =
                  DEST_OPTIONS.find((d) => d.id === nextId) || DEST_OPTIONS[0];
                setDestOptionId(nextId);
                setQuote(null);
                if (nextOpt.kind === "solana") {
                  setDestAddr(solanaWallets[0]?.publicKey || "");
                } else if (nextOpt.kind === "evm") {
                  setDestAddr(wallet.address);
                } else {
                  setDestAddr("");
                }
              }}
            >
              {DEST_OPTIONS.map((d) => (
                <option key={d.id} value={d.id}>
                  {d.label}
                </option>
              ))}
            </select>
          </label>

          <label className="wt-field">
            <span>{t("Amount")}</span>
            <input
              value={amount}
              onChange={(e) => {
                setAmount(e.target.value);
                setQuote(null);
              }}
              placeholder={sourceAsset === "ETH" ? "0.05" : "25"}
              inputMode="decimal"
              required
            />
          </label>
        </div>

        <label className="wt-field">
          <span>
            {destOption.kind === "zcash"
              ? t("Zcash Destination Address")
              : destOption.kind === "bitcoin"
                ? t("Bitcoin Destination Address")
                : destOption.kind === "solana"
                  ? t("Solana Destination Address")
                  : t("Destination 0x Address")}
          </span>
          <input
            value={destAddr}
            onChange={(e) => {
              setDestAddr(e.target.value);
              setQuote(null);
            }}
            placeholder={
              destOption.kind === "zcash"
                ? "t1... or u1..."
                : destOption.kind === "bitcoin"
                  ? "bc1..."
                  : destOption.kind === "solana"
                    ? t("Paste Solana address or choose a wallet")
                    : "0x..."
            }
            spellCheck={false}
            required
          />
        </label>

        {destOption.kind === "solana" &&
          (solanaWallets.length > 0 || solanaContacts.length > 0) && (
            <select
              className="wt-wallet-select"
              aria-label={t("Choose saved recipient")}
              value={destAddr}
              onChange={(e) => {
                if (!e.target.value) return;
                setDestAddr(e.target.value);
                setQuote(null);
              }}
            >
              <option value="">{t("Choose wallet or contact…")}</option>
              {solanaWallets.length > 0 && (
                <optgroup label={t("My Solana Wallets")}>
                  {solanaWallets.map((w) => (
                    <option key={w.id} value={w.publicKey}>
                      {`${w.name} (${shortAddress(w.publicKey)})`}
                    </option>
                  ))}
                </optgroup>
              )}
              {solanaContacts.length > 0 && (
                <optgroup label={t("Address Book")}>
                  {solanaContacts.map((c) => (
                    <option key={c.id} value={c.address}>
                      {`${c.label} (${shortAddress(c.address)})`}
                    </option>
                  ))}
                </optgroup>
              )}
            </select>
          )}

        {destOption.kind === "evm" &&
          (evmWallets.length > 0 || evmContacts.length > 0) && (
            <select
              className="wt-wallet-select"
              aria-label={t("Choose saved EVM destination")}
              value={destAddr}
              onChange={(e) => {
                if (!e.target.value) return;
                setDestAddr(e.target.value);
                setQuote(null);
              }}
            >
              <option value="">{t("Choose wallet or contact…")}</option>
              <optgroup label={t("My EVM Wallets")}>
                {evmWallets.map((w) => (
                  <option key={w.id} value={w.address}>
                    {`${w.name} (${shortAddress(w.address, 6, 4)})`}
                  </option>
                ))}
              </optgroup>
              {evmContacts.length > 0 && (
                <optgroup label={t("Address Book")}>
                  {evmContacts.map((c) => (
                    <option key={c.id} value={c.address}>
                      {`${c.label} (${shortAddress(c.address, 6, 4)})`}
                    </option>
                  ))}
                </optgroup>
              )}
            </select>
          )}

        <button
          type="submit"
          className="wt-btn-rose"
          disabled={busy || quoting}
        >
          <ArrowLeftRight size={14} aria-hidden="true" />
          <span>{t("Get Bridge Quote")}</span>
        </button>

        {quote && (
          <div className="wt-review-box">
            <div className="wt-review-kv">
              <span>{t("Route")}</span>
              <span className="f-mono">{quote.routeSummary}</span>
            </div>
            <div className="wt-review-kv">
              <span>{t("Receive")}</span>
              <strong className="f-mono">
                {`${quote.receiveAmount} ${quote.receiveSymbol}`}
              </strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Bridge + gas fee")}</span>
              <span className="f-mono">
                {`$${(quote.bridgeFeeUsd + quote.gasFeeUsd).toFixed(2)} · ${quote.platformFeePct} Fased · ~${quote.etaSeconds}s`}
              </span>
            </div>
            {quote.privacyDisclosure && (
              <div className="wt-wmeta-note">{quote.privacyDisclosure}</div>
            )}
            {quote.warning && (
              <div className="wt-wmeta-note">{quote.warning}</div>
            )}
            {quote.depositReady && quote.depositAddress && (
              <button
                type="button"
                className="wt-btn-rose"
                disabled={busy}
                onClick={() => void handleExecuteBridge()}
              >
                {t("Sign & Bridge")}
              </button>
            )}
          </div>
        )}
      </form>
    </Dialog>
  );
}
