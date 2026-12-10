import { useEffect, useMemo, useState, type FormEvent } from "react";
import { useCore } from "../../core";
import {
  ChevronDown,
  ExternalLink,
  Search,
  Shield,
  ShieldCheck,
} from "../../icons";
import { Dialog } from "../shared";
import type { EVMWallet } from "../../evm-wallets";
import {
  fetchPrivateSendConfig,
  savePrivateSendConfig,
  type AddressBookEntry,
  type AddressPoisoningCheck,
  type JupiterSwapQuoteResponse,
  type PrivateSendConfig,
  type PrivateSendQuoteResponse,
  type SolanaBridgeChain,
  type SolanaBridgeQuoteResponse,
  type SolanaWallet,
  type WalletBalanceResult,
  type WalletReview,
} from "../../wallets";
import { SolanaSwapComposer } from "./SolanaSwapComposer";
import { SimulationDiffCard } from "./SimulationDiffCard";
import { TokenAvatar } from "./TokenAvatar";
import {
  formatSolFromLamports,
  formatUsdValue,
  operationLabel,
  resolveRecipientLabel,
  shortAddress,
} from "./wallet-helpers";

export type SendSwapMode = "send" | "bridge" | "swap";

const NATIVE_SOL_MINT = "So11111111111111111111111111111111111111112";
const USDC_MAINNET_MINT = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v";
const SOL_FEE_RESERVE_SOL = 0.002;

const BRIDGE_CHAINS: { id: SolanaBridgeChain; label: string }[] = [
  { id: "arbitrum", label: "Arbitrum" },
  { id: "base", label: "Base" },
  { id: "ethereum", label: "Ethereum" },
  { id: "optimism", label: "Optimism" },
  { id: "polygon", label: "Polygon" },
  { id: "hypercore", label: "Hyperliquid Core" },
  { id: "hyperevm", label: "HyperEVM" },
];

interface HeldAssetOption {
  kind: "sol" | "spl";
  mint: string;
  symbol: string;
  name: string;
  decimals: number;
  logoUri: string;
  balanceHuman: string;
  balanceNum: number;
  priceUsd: number;
  valueUsd: number;
  tokenProgram?: string;
}

export function SendSwapModal({
  wallet,
  wallets,
  evmWallets = [],
  addressBook = [],
  balance,
  initialMode = "send",
  initialMint = "",
  initialDecimals = "6",
  busy,
  t,
  onClose,
  onCheckAddress,
  onPrepareSend,
  onQuotePrivateSend,
  onPreparePrivateSend,
  onQuoteBridge,
  onPrepareBridge,
  onFetchSwapQuote,
  onPrepareSwap,
  onSaveRocketXKey,
  onExecuteReview,
}: {
  wallet: SolanaWallet;
  wallets: SolanaWallet[];
  evmWallets?: EVMWallet[];
  addressBook?: AddressBookEntry[];
  balance?: WalletBalanceResult;
  initialMode?: SendSwapMode;
  initialMint?: string;
  initialDecimals?: string;
  busy: boolean;
  t: (key: string) => string;
  onClose: () => void;
  onCheckAddress?: (addr: string) => Promise<AddressPoisoningCheck | null>;
  onPrepareSend: (req: {
    operation: string;
    destination: string;
    amountHuman: string;
    mint?: string;
    tokenProgram?: string;
    decimals?: number;
    createDestAta?: boolean;
  }) => Promise<WalletReview | null>;
  onQuotePrivateSend?: (req: {
    asset: "SOL" | "USDC";
    amountHuman: string;
    recipientAddress: string;
    provider: "rocketx" | "houdini";
  }) => Promise<PrivateSendQuoteResponse | null>;
  onPreparePrivateSend?: (req: {
    asset: "SOL" | "USDC";
    amountHuman: string;
    recipientAddress: string;
    depositAddress: string;
    provider: string;
  }) => Promise<WalletReview | null>;
  onQuoteBridge?: (req: {
    sourceAsset: "SOL" | "USDC";
    amountHuman: string;
    destinationChain: SolanaBridgeChain;
    destinationAddress: string;
    provider: "relay" | "lifi";
  }) => Promise<SolanaBridgeQuoteResponse | null>;
  onPrepareBridge?: (req: {
    sourceAsset: "SOL" | "USDC";
    amountHuman: string;
    destinationChain: SolanaBridgeChain;
    destinationAddress: string;
    depositAddress: string;
    provider: "relay" | "lifi";
  }) => Promise<WalletReview | null>;
  onFetchSwapQuote: (req: {
    inputMint: string;
    outputMint: string;
    amountHuman: string;
    slippageBps: number;
    dynamicSlippage?: boolean;
    mevProtectMode?: "standard" | "jito_turbo" | "helius_sender";
    mevTipLamports?: number;
    maxPriorityFeeLamports?: string;
    fastSwap?: boolean;
    inputDecimals?: number;
    outputDecimals?: number;
  }) => Promise<JupiterSwapQuoteResponse | null>;
  onPrepareSwap: (req: {
    inputMint: string;
    outputMint: string;
    amountHuman: string;
    slippageBps: number;
    dynamicSlippage?: boolean;
    mevProtectMode?: "standard" | "jito_turbo" | "helius_sender";
    mevTipLamports?: number;
    maxPriorityFeeLamports?: string;
    fastSwap?: boolean;
    inputDecimals?: number;
    outputDecimals?: number;
  }) => Promise<JupiterSwapQuoteResponse | null>;
  onSaveRocketXKey?: (apiKey: string) => Promise<PrivateSendConfig | null>;
  onExecuteReview: (rev: WalletReview) => Promise<boolean>;
}) {
  const mode = initialMode;
  const oneClickSwap =
    wallet.custody === "native_signer" &&
    wallet.policy.approvalMode !== "manual_review";

  const heldAssets = useMemo<HeldAssetOption[]>(() => {
    const solNum = Number(balance?.sol || "0");
    const list: HeldAssetOption[] = [
      {
        kind: "sol",
        mint: NATIVE_SOL_MINT,
        symbol: "SOL",
        name: "Solana",
        decimals: 9,
        logoUri: "/wen/sol-icon.svg",
        balanceHuman: balance?.sol || "0",
        balanceNum: Number.isFinite(solNum) ? solNum : 0,
        priceUsd: balance?.solPriceUsd || 0,
        valueUsd: balance?.solValueUsd || 0,
      },
    ];
    for (const tok of balance?.tokens ?? []) {
      const num = Number(tok.amountHuman || "0");
      list.push({
        kind: "spl",
        mint: tok.mint,
        symbol: tok.symbol || shortAddress(tok.mint, 4, 4),
        name: tok.name || shortAddress(tok.mint, 4, 4),
        decimals: tok.decimals,
        logoUri: tok.logoUri || "",
        balanceHuman: tok.amountHuman,
        balanceNum: Number.isFinite(num) ? num : 0,
        priceUsd: tok.priceUsd || 0,
        valueUsd: tok.valueUsd || 0,
        tokenProgram: tok.tokenProgram,
      });
    }
    return list;
  }, [balance]);

  const [selectedMint, setSelectedMint] = useState<string>(() => {
    if (initialMint && initialMint !== NATIVE_SOL_MINT) return initialMint;
    return NATIVE_SOL_MINT;
  });
  const [assetMenuOpen, setAssetMenuOpen] = useState(false);
  const [assetQuery, setAssetQuery] = useState("");
  const [amount, setAmount] = useState("");
  const [destination, setDestination] = useState("");
  const [addrCheck, setAddrCheck] = useState<AddressPoisoningCheck | null>(
    null,
  );
  const [createAta, setCreateAta] = useState(true);
  const [privateSend, setPrivateSend] = useState(false);
  const [privateQuote, setPrivateQuote] =
    useState<PrivateSendQuoteResponse | null>(null);

  // Bridge state
  const [bridgeAsset, setBridgeAsset] = useState<"SOL" | "USDC">("SOL");
  const [bridgeChain, setBridgeChain] = useState<SolanaBridgeChain>("arbitrum");
  const [bridgeProvider, setBridgeProvider] = useState<"relay" | "lifi">(
    "relay",
  );
  const [bridgeDest, setBridgeDest] = useState(evmWallets[0]?.address ?? "");
  const [bridgeAmount, setBridgeAmount] = useState("");
  const [bridgeQuote, setBridgeQuote] =
    useState<SolanaBridgeQuoteResponse | null>(null);

  const [localError, setLocalError] = useState("");
  const [review, setReview] = useState<WalletReview | null>(null);

  useEffect(() => {
    const trimmed = destination.trim();
    if (!onCheckAddress || trimmed.length < 32) {
      setAddrCheck(null);
      return;
    }
    let cancelled = false;
    const timer = window.setTimeout(() => {
      void onCheckAddress(trimmed)
        .then((res) => {
          if (!cancelled) setAddrCheck(res);
        })
        .catch(() => {
          if (!cancelled) setAddrCheck(null);
        });
    }, 220);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [destination, onCheckAddress]);

  const solanaContacts = useMemo(
    () => addressBook.filter((e) => e.chain === "solana"),
    [addressBook],
  );
  const evmContacts = useMemo(
    () => addressBook.filter((e) => e.chain !== "solana"),
    [addressBook],
  );

  const selectedAsset = useMemo<HeldAssetOption>(() => {
    const match = heldAssets.find((a) => a.mint === selectedMint);
    if (match) return match;
    if (selectedMint && selectedMint !== NATIVE_SOL_MINT) {
      return {
        kind: "spl",
        mint: selectedMint,
        symbol: shortAddress(selectedMint, 4, 4),
        name: shortAddress(selectedMint, 4, 4),
        decimals: Number(initialDecimals || "6"),
        logoUri: "",
        balanceHuman: "0",
        balanceNum: 0,
        priceUsd: 0,
        valueUsd: 0,
      };
    }
    return heldAssets[0];
  }, [heldAssets, selectedMint, initialDecimals]);

  const canPrivateSend =
    Boolean(onQuotePrivateSend) &&
    (selectedAsset.kind === "sol" || selectedAsset.mint === USDC_MAINNET_MINT);

  const filteredAssets = useMemo(() => {
    const q = assetQuery.trim().toLowerCase();
    if (!q) return heldAssets;
    return heldAssets.filter(
      (a) =>
        a.symbol.toLowerCase().includes(q) ||
        a.name.toLowerCase().includes(q) ||
        a.mint.toLowerCase().includes(q),
    );
  }, [heldAssets, assetQuery]);

  const otherWallets = wallets.filter((w) => w.id !== wallet.id);

  function applyPercent(pct: number) {
    setLocalError("");
    setReview(null);
    setPrivateQuote(null);
    if (selectedAsset.balanceNum <= 0) {
      setAmount("0");
      return;
    }
    let avail = selectedAsset.balanceNum;
    if (selectedAsset.kind === "sol") {
      const policyReserve =
        Number(wallet.policy.minReserveLamports || "0") / 1e9;
      const reserve = Math.max(SOL_FEE_RESERVE_SOL, policyReserve);
      avail = Math.max(0, avail - reserve);
    }
    const val = pct === 100 ? avail : (avail * pct) / 100;
    const dec = Math.min(6, selectedAsset.decimals);
    setAmount(val > 0 ? val.toFixed(dec).replace(/\.?0+$/, "") : "0");
  }

  const estSendUsd = useMemo(() => {
    const n = Number(amount || "0");
    if (!Number.isFinite(n) || n <= 0 || selectedAsset.priceUsd <= 0) return "";
    return formatUsdValue(n * selectedAsset.priceUsd);
  }, [amount, selectedAsset.priceUsd]);

  const core = useCore();
  const [rkCfg, setRkCfg] = useState<PrivateSendConfig | null>(null);
  const [rkKeyOpen, setRkKeyOpen] = useState(false);
  const [rkKeyInput, setRkKeyInput] = useState("");
  const [rkSaving, setRkSaving] = useState(false);

  useEffect(() => {
    if (!privateSend || rkCfg !== null) return;
    void fetchPrivateSendConfig(core)
      .then((res) => setRkCfg(res))
      .catch(() => {});
  }, [privateSend, rkCfg, core]);

  async function handleSaveRocketXKey() {
    if (!rkKeyInput.trim()) return;
    setRkSaving(true);
    setLocalError("");
    try {
      const res = onSaveRocketXKey
        ? await onSaveRocketXKey(rkKeyInput.trim())
        : await savePrivateSendConfig(core, rkKeyInput.trim());
      if (!res) return;
      setRkCfg(res);
      setRkKeyInput("");
      setRkKeyOpen(false);
      if (
        res.hasApiKey &&
        onQuotePrivateSend &&
        amount.trim() &&
        Number(amount) > 0 &&
        destination.trim()
      ) {
        const asset: "SOL" | "USDC" =
          selectedAsset.kind === "sol" ? "SOL" : "USDC";
        const q = await onQuotePrivateSend({
          asset,
          amountHuman: amount.trim(),
          recipientAddress: destination.trim(),
          provider: "rocketx",
        });
        if (q) setPrivateQuote(q);
      }
    } catch (err) {
      setLocalError(
        err instanceof Error ? err.message : t("Could not save RocketX key"),
      );
    } finally {
      setRkSaving(false);
    }
  }

  async function handlePrepare(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    const amtClean = amount.trim();
    const destClean = destination.trim();
    if (!amtClean || Number(amtClean) <= 0) {
      setLocalError(t("Enter an amount greater than 0"));
      return;
    }
    if (!destClean) {
      setLocalError(t("Enter a recipient address or choose a wallet"));
      return;
    }
    if (privateSend && onQuotePrivateSend) {
      try {
        const asset: "SOL" | "USDC" =
          selectedAsset.kind === "sol" ? "SOL" : "USDC";
        const q = await onQuotePrivateSend({
          asset,
          amountHuman: amtClean,
          recipientAddress: destClean,
          provider: "rocketx",
        });
        if (q) setPrivateQuote(q);
      } catch (err) {
        setLocalError(
          err instanceof Error
            ? err.message
            : t("Could not quote Private Send"),
        );
      }
      return;
    }
    try {
      const rev = await onPrepareSend({
        operation:
          selectedAsset.kind === "spl"
            ? "solana.splTransferChecked"
            : "solana.nativeTransfer",
        destination: destClean,
        amountHuman: amtClean,
        ...(selectedAsset.kind === "spl"
          ? {
              mint: selectedAsset.mint,
              tokenProgram: selectedAsset.tokenProgram,
              decimals: selectedAsset.decimals,
              createDestAta: createAta,
            }
          : {}),
      });
      if (rev) setReview(rev);
    } catch (err) {
      setLocalError(
        err instanceof Error ? err.message : t("Could not prepare transfer"),
      );
    }
  }

  async function handlePreparePrivateSendReview() {
    if (!onPreparePrivateSend || !privateQuote?.depositAddress) return;
    setLocalError("");
    try {
      const rev = await onPreparePrivateSend({
        asset: privateQuote.asset === "USDC" ? "USDC" : "SOL",
        amountHuman: privateQuote.amountHuman,
        recipientAddress: privateQuote.recipientAddress,
        depositAddress: privateQuote.depositAddress,
        provider: privateQuote.provider,
      });
      if (rev) setReview(rev);
    } catch (err) {
      setLocalError(
        err instanceof Error
          ? err.message
          : t("Could not prepare Private Send"),
      );
    }
  }

  async function handleQuoteBridgeSubmit(e: FormEvent) {
    e.preventDefault();
    if (!onQuoteBridge) return;
    setLocalError("");
    setReview(null);
    const amtClean = bridgeAmount.trim();
    const destClean = bridgeDest.trim();
    if (!amtClean || Number(amtClean) <= 0) {
      setLocalError(t("Enter an amount greater than 0"));
      return;
    }
    if (!destClean) {
      setLocalError(t("Enter a valid 0x destination address"));
      return;
    }
    try {
      const q = await onQuoteBridge({
        sourceAsset: bridgeAsset,
        amountHuman: amtClean,
        destinationChain: bridgeChain,
        destinationAddress: destClean,
        provider: bridgeProvider,
      });
      if (q) setBridgeQuote(q);
    } catch (err) {
      setLocalError(
        err instanceof Error ? err.message : t("Could not quote bridge"),
      );
    }
  }

  async function handlePrepareBridgeReview() {
    if (!onPrepareBridge || !bridgeQuote?.depositAddress) return;
    setLocalError("");
    try {
      const rev = await onPrepareBridge({
        sourceAsset: bridgeQuote.sourceAsset === "USDC" ? "USDC" : "SOL",
        amountHuman: bridgeQuote.amountHuman,
        destinationChain: bridgeQuote.destinationChain as SolanaBridgeChain,
        destinationAddress: bridgeQuote.destinationAddress,
        depositAddress: bridgeQuote.depositAddress,
        provider: (bridgeQuote.provider === "lifi" ? "lifi" : "relay") as
          "relay" | "lifi",
      });
      if (rev) setReview(rev);
    } catch (err) {
      setLocalError(
        err instanceof Error ? err.message : t("Could not prepare bridge"),
      );
    }
  }

  return (
    <Dialog
      title={
        mode === "swap"
          ? `${t("Swap")} · ${wallet.name}`
          : mode === "bridge"
            ? `${t("Bridge")} · ${wallet.name}`
            : `${t("Send")} · ${wallet.name}`
      }
      onClose={onClose}
    >
      <div className="wt-form-stack">
        {localError && (
          <div className="wt-notice-err" role="alert">
            {localError}
          </div>
        )}

        {mode === "swap" ? (
          <SolanaSwapComposer
            walletId={wallet.id}
            cluster={wallet.rpc.cluster}
            balance={balance}
            minReserveLamports={wallet.policy.minReserveLamports}
            initialInputMint={initialMint || NATIVE_SOL_MINT}
            initialOutputMint={
              initialMint === "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
                ? NATIVE_SOL_MINT
                : "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
            }
            busy={busy}
            submitLabel={oneClickSwap ? undefined : t("Review swap")}
            onFetchQuote={(req) =>
              onFetchSwapQuote({
                inputMint: req.inputMint,
                outputMint: req.outputMint,
                amountHuman: req.amountHuman || "",
                slippageBps: req.slippageBps || 50,
                dynamicSlippage: req.dynamicSlippage,
                mevProtectMode: req.mevProtectMode,
                mevTipLamports: req.mevTipLamports,
                maxPriorityFeeLamports: req.maxPriorityFeeLamports,
                fastSwap: req.fastSwap,
                inputDecimals: req.inputDecimals,
                outputDecimals: req.outputDecimals,
              })
            }
            onSubmitSwap={async (req) => {
              setLocalError("");
              try {
                const res = await onPrepareSwap({
                  inputMint: req.inputMint,
                  outputMint: req.outputMint,
                  amountHuman: req.amountHuman || "",
                  slippageBps: req.slippageBps || 50,
                  dynamicSlippage: req.dynamicSlippage,
                  mevProtectMode: req.mevProtectMode,
                  mevTipLamports: req.mevTipLamports,
                  maxPriorityFeeLamports: req.maxPriorityFeeLamports,
                  fastSwap: req.fastSwap,
                  inputDecimals: req.inputDecimals,
                  outputDecimals: req.outputDecimals,
                });
                if (res?.review) {
                  if (oneClickSwap && res.review.simulationOk) {
                    const ok = await onExecuteReview(res.review);
                    if (ok) {
                      onClose();
                    } else {
                      setReview(res.review);
                    }
                  } else {
                    setReview(res.review);
                  }
                }
              } catch (err) {
                setLocalError(
                  err instanceof Error
                    ? err.message
                    : t("Could not prepare swap"),
                );
              }
            }}
          />
        ) : mode === "send" ? (
          <form
            className="wt-form-stack"
            onSubmit={(e) => void handlePrepare(e)}
          >
            <>
              {/* Unified Asset Dropdown */}
              <div className="wt-field">
                <span>{t("Asset")}</span>
                <div className="wt-asset-select-wrap">
                  <button
                    type="button"
                    className="wt-asset-select-btn"
                    aria-expanded={assetMenuOpen}
                    aria-label={t("Select asset")}
                    onClick={() => setAssetMenuOpen((v) => !v)}
                  >
                    <div className="wt-tok-left">
                      <TokenAvatar
                        mint={selectedAsset.mint}
                        symbol={selectedAsset.symbol}
                        logoUri={selectedAsset.logoUri}
                        size={24}
                      />
                      <div className="wt-tok-meta">
                        <strong>{selectedAsset.symbol}</strong>
                        <span className="wt-wmeta-note">
                          {selectedAsset.name}
                        </span>
                      </div>
                    </div>
                    <div className="wt-asset-select-right">
                      <div className="wt-tok-val f-mono">
                        <strong>{`${selectedAsset.balanceHuman} ${selectedAsset.symbol}`}</strong>
                        {selectedAsset.valueUsd > 0 && (
                          <span className="wt-wmeta-note">
                            {formatUsdValue(selectedAsset.valueUsd)}
                          </span>
                        )}
                      </div>
                      <ChevronDown size={14} aria-hidden="true" />
                    </div>
                  </button>

                  {assetMenuOpen && (
                    <div className="wt-asset-dropdown is-inline">
                      <div className="wt-asset-search">
                        <Search size={13} aria-hidden="true" />
                        <input
                          type="text"
                          value={assetQuery}
                          onChange={(e) => setAssetQuery(e.target.value)}
                          placeholder={t("Search wallet tokens")}
                          autoFocus
                        />
                      </div>
                      <div className="wt-asset-list">
                        {filteredAssets.map((asset) => (
                          <button
                            key={asset.mint}
                            type="button"
                            className={`wt-asset-option${asset.mint === selectedAsset.mint ? " is-selected" : ""}`}
                            onClick={() => {
                              setSelectedMint(asset.mint);
                              setAssetMenuOpen(false);
                              setAssetQuery("");
                              setReview(null);
                              setAmount("");
                            }}
                          >
                            <div className="wt-tok-left">
                              <TokenAvatar
                                mint={asset.mint}
                                symbol={asset.symbol}
                                logoUri={asset.logoUri}
                                size={24}
                              />
                              <div className="wt-tok-meta">
                                <div className="wt-tok-title">
                                  <strong>{asset.symbol}</strong>
                                  {asset.tokenProgram === "token-2022" && (
                                    <span className="wt-tok-tag">T22</span>
                                  )}
                                </div>
                                <span className="wt-wmeta-note">
                                  {asset.name}
                                </span>
                              </div>
                            </div>
                            <div className="wt-tok-val f-mono">
                              <strong>{asset.balanceHuman}</strong>
                              {asset.valueUsd > 0 && (
                                <span className="wt-wmeta-note">
                                  {formatUsdValue(asset.valueUsd)}
                                </span>
                              )}
                            </div>
                          </button>
                        ))}
                        {filteredAssets.length === 0 && (
                          <div className="wt-wempty-inline">
                            {t("No matching tokens in wallet")}
                          </div>
                        )}
                      </div>
                    </div>
                  )}
                </div>
              </div>

              {/* Amount + 25/50/75/Max chips */}
              <div className="wt-field">
                <div className="wt-field-head">
                  <span>{t("Amount")}</span>
                  <span className="wt-wmeta-note f-mono">
                    {`${t("Available")}: ${selectedAsset.balanceHuman} ${selectedAsset.symbol}`}
                  </span>
                </div>
                <div className="wt-amount-wrap">
                  <input
                    value={amount}
                    onChange={(e) => {
                      setAmount(e.target.value);
                      setReview(null);
                      setPrivateQuote(null);
                    }}
                    placeholder="0.00"
                    inputMode="decimal"
                    required
                  />
                  <span className="wt-amount-suffix">
                    {selectedAsset.symbol}
                  </span>
                </div>
                <div className="wt-amount-bar">
                  <div className="wt-preset-chips">
                    {[25, 50, 75, 100].map((pct) => (
                      <button
                        key={pct}
                        type="button"
                        onClick={() => applyPercent(pct)}
                      >
                        {pct === 100 ? t("Max") : `${pct}%`}
                      </button>
                    ))}
                  </div>
                  {estSendUsd && (
                    <span className="wt-wmeta-note f-mono">
                      {`≈ ${estSendUsd}`}
                    </span>
                  )}
                </div>
              </div>

              {/* Recipient */}
              <label className="wt-field">
                <span>{t("Recipient")}</span>
                <input
                  value={destination}
                  onChange={(e) => {
                    setDestination(e.target.value);
                    setReview(null);
                    setPrivateQuote(null);
                  }}
                  placeholder={t("Paste Solana address or choose a wallet")}
                  required
                />
              </label>

              {addrCheck?.isSpoof && (
                <div className="wt-notice-err" role="alert">
                  {addrCheck.warning ||
                    t(
                      "Possible address-poisoning spoof detected — verify full address before signing",
                    )}
                </div>
              )}
              {addrCheck && !addrCheck.isSpoof && addrCheck.known && (
                <div className="wt-winline-badge wt-wmeta-note">
                  <ShieldCheck size={12} aria-hidden="true" />
                  <span>{`${t("Verified")}: ${addrCheck.knownLabel || ""}`}</span>
                </div>
              )}
              {addrCheck &&
                !addrCheck.isSpoof &&
                !addrCheck.known &&
                addrCheck.firstTimeExternal && (
                  <div className="wt-wmeta-note">
                    {t("First-time external address — verify before sending")}
                  </div>
                )}

              {(otherWallets.length > 0 || solanaContacts.length > 0) && (
                <select
                  className="wt-wallet-select"
                  aria-label={t("Choose saved recipient")}
                  value={destination}
                  onChange={(e) => {
                    if (!e.target.value) return;
                    setDestination(e.target.value);
                    setReview(null);
                  }}
                >
                  <option value="">{t("Choose wallet or contact…")}</option>
                  {otherWallets.length > 0 && (
                    <optgroup label={t("My Wallets")}>
                      {otherWallets.map((w) => (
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

              {selectedAsset.kind === "spl" && !privateSend && (
                <label className="wt-toggle-row">
                  <span>
                    {t(
                      "Create recipient token account if needed (~0.00204 SOL)",
                    )}
                  </span>
                  <input
                    type="checkbox"
                    checked={createAta}
                    onChange={(e) => setCreateAta(e.target.checked)}
                  />
                </label>
              )}

              {canPrivateSend && (
                <div className="wt-pal-box">
                  <label className="wt-toggle-row">
                    <span className="wt-pal-label">
                      <Shield size={13} aria-hidden="true" />
                      <strong>{t("Private Send")}</strong>
                      <span className="f-pill">RocketX PAL</span>
                    </span>
                    <input
                      type="checkbox"
                      checked={privateSend}
                      onChange={(e) => {
                        setPrivateSend(e.target.checked);
                        setPrivateQuote(null);
                        setReview(null);
                      }}
                    />
                  </label>
                  {privateSend && (
                    <>
                      <span className="wt-wmeta-note">
                        {t(
                          "Breaks the direct on-chain link between sender and recipient via RocketX PAL. Amount and token remain visible on-chain.",
                        )}
                      </span>
                      {rkCfg && !rkCfg.hasApiKey && (
                        <div className="wt-pal-key-box">
                          {!rkKeyOpen ? (
                            <div className="wt-pal-key-row">
                              <button
                                type="button"
                                className="wt-btn-soft"
                                onClick={() => setRkKeyOpen(true)}
                              >
                                {t("Add RocketX API key")}
                              </button>
                              <a
                                className="wt-rpc-rec-link"
                                href="https://rocketx.exchange/apis"
                                target="_blank"
                                rel="noopener noreferrer"
                              >
                                <span>{t("Get key")}</span>
                                <ExternalLink size={11} aria-hidden="true" />
                              </a>
                            </div>
                          ) : (
                            <div className="wt-pal-key-row">
                              <input
                                type="password"
                                aria-label={t("RocketX API key")}
                                placeholder={t("Paste RocketX x-api-key…")}
                                value={rkKeyInput}
                                onChange={(e) => setRkKeyInput(e.target.value)}
                              />
                              <button
                                type="button"
                                className="wt-btn-rose-sm"
                                disabled={rkSaving || !rkKeyInput.trim()}
                                onClick={() => void handleSaveRocketXKey()}
                              >
                                {t("Save")}
                              </button>
                              <button
                                type="button"
                                className="wt-btn-soft"
                                disabled={rkSaving}
                                onClick={() => setRkKeyOpen(false)}
                              >
                                {t("Cancel")}
                              </button>
                            </div>
                          )}
                        </div>
                      )}
                    </>
                  )}
                </div>
              )}
            </>
            <button type="submit" className="wt-btn-rose" disabled={busy}>
              {privateSend ? t("Get Private Quote") : t("Review transfer")}
            </button>

            {privateSend && privateQuote && (
              <div className="wt-review-box">
                <div className="wt-review-kv">
                  <span>{t("Route")}</span>
                  <span className="f-mono">{privateQuote.routeSummary}</span>
                </div>
                <div className="wt-review-kv">
                  <span>{t("Receive")}</span>
                  <strong className="f-mono">
                    {`${privateQuote.receiveAmount} ${privateQuote.asset}`}
                  </strong>
                </div>
                <div className="wt-review-kv">
                  <span>{t("Provider + Network fee")}</span>
                  <span className="f-mono">
                    {`$${(privateQuote.providerFeeUsd + privateQuote.networkFeeUsd).toFixed(2)} · ~${Math.round(privateQuote.etaSeconds)}s`}
                  </span>
                </div>
                {privateQuote.warning && (
                  <div className="wt-wmeta-note">{privateQuote.warning}</div>
                )}
                {privateQuote.depositReady && privateQuote.depositAddress && (
                  <button
                    type="button"
                    className="wt-btn-rose"
                    disabled={busy}
                    onClick={() => void handlePreparePrivateSendReview()}
                  >
                    {t("Review Private Send")}
                  </button>
                )}
              </div>
            )}
          </form>
        ) : null}

        {mode === "bridge" && (
          <form
            className="wt-form-stack"
            onSubmit={(e) => void handleQuoteBridgeSubmit(e)}
          >
            <div className="wt-wform-row2">
              <label className="wt-field">
                <span>{t("Source Asset")}</span>
                <div
                  className="f-seg"
                  role="group"
                  aria-label={t("Source Asset")}
                >
                  {(["SOL", "USDC"] as const).map((a) => (
                    <button
                      key={a}
                      type="button"
                      aria-pressed={bridgeAsset === a}
                      onClick={() => {
                        setBridgeAsset(a);
                        setBridgeQuote(null);
                        setReview(null);
                      }}
                    >
                      {a}
                    </button>
                  ))}
                </div>
              </label>

              <label className="wt-field">
                <span>{t("Destination Chain")}</span>
                <select
                  value={bridgeChain}
                  onChange={(e) => {
                    setBridgeChain(e.target.value as SolanaBridgeChain);
                    setBridgeQuote(null);
                    setReview(null);
                  }}
                >
                  {BRIDGE_CHAINS.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.label}
                    </option>
                  ))}
                </select>
              </label>
            </div>

            <div className="wt-wform-row2">
              <label className="wt-field">
                <span>{t("Amount")}</span>
                <input
                  value={bridgeAmount}
                  onChange={(e) => {
                    setBridgeAmount(e.target.value);
                    setBridgeQuote(null);
                    setReview(null);
                  }}
                  placeholder={bridgeAsset === "SOL" ? "0.5" : "25"}
                  inputMode="decimal"
                  required
                />
              </label>
              <label className="wt-field">
                <span>{t("Bridge Router")}</span>
                <div
                  className="f-seg"
                  role="group"
                  aria-label={t("Bridge Router")}
                >
                  {(
                    [
                      { id: "relay", label: "Relay" },
                      { id: "lifi", label: "LI.FI" },
                    ] as const
                  ).map((p) => (
                    <button
                      key={p.id}
                      type="button"
                      aria-pressed={bridgeProvider === p.id}
                      onClick={() => {
                        setBridgeProvider(p.id);
                        setBridgeQuote(null);
                        setReview(null);
                      }}
                    >
                      {p.label}
                    </button>
                  ))}
                </div>
              </label>
            </div>

            <label className="wt-field">
              <span>{t("Destination 0x Address")}</span>
              <input
                value={bridgeDest}
                onChange={(e) => {
                  setBridgeDest(e.target.value);
                  setBridgeQuote(null);
                  setReview(null);
                }}
                placeholder="0x..."
                spellCheck={false}
                required
              />
            </label>

            {(evmWallets.length > 0 || evmContacts.length > 0) && (
              <select
                className="wt-wallet-select"
                aria-label={t("Choose saved EVM destination")}
                value={bridgeDest}
                onChange={(e) => {
                  if (!e.target.value) return;
                  setBridgeDest(e.target.value);
                  setBridgeQuote(null);
                  setReview(null);
                }}
              >
                <option value="">{t("Choose wallet or contact…")}</option>
                {evmWallets.length > 0 && (
                  <optgroup label={t("My EVM Wallets")}>
                    {evmWallets.map((w) => (
                      <option key={w.id} value={w.address}>
                        {`${w.name} (${shortAddress(w.address)})`}
                      </option>
                    ))}
                  </optgroup>
                )}
                {evmContacts.length > 0 && (
                  <optgroup label={t("Address Book")}>
                    {evmContacts.map((c) => (
                      <option key={c.id} value={c.address}>
                        {`${c.label} (${shortAddress(c.address)})`}
                      </option>
                    ))}
                  </optgroup>
                )}
              </select>
            )}

            <button type="submit" className="wt-btn-rose" disabled={busy}>
              {t("Get Bridge Quote")}
            </button>

            {bridgeQuote && (
              <div className="wt-review-box">
                <div className="wt-review-kv">
                  <span>{t("Route")}</span>
                  <span className="f-mono">{bridgeQuote.routeSummary}</span>
                </div>
                <div className="wt-review-kv">
                  <span>{t("Receive")}</span>
                  <strong className="f-mono">
                    {`${bridgeQuote.receiveAmount} ${bridgeQuote.receiveSymbol}`}
                  </strong>
                </div>
                <div className="wt-review-kv">
                  <span>{t("Bridge + gas fee")}</span>
                  <span className="f-mono">
                    {`$${(bridgeQuote.bridgeFeeUsd + bridgeQuote.gasFeeUsd).toFixed(2)} · ${bridgeQuote.platformFeePct} Fased · ~${bridgeQuote.etaSeconds}s`}
                  </span>
                </div>
                {bridgeQuote.warning && (
                  <div className="wt-wmeta-note">{bridgeQuote.warning}</div>
                )}
                {bridgeQuote.depositReady && bridgeQuote.depositAddress && (
                  <button
                    type="button"
                    className="wt-btn-rose"
                    disabled={busy}
                    onClick={() => void handlePrepareBridgeReview()}
                  >
                    {t("Review Bridge")}
                  </button>
                )}
              </div>
            )}
          </form>
        )}

        {review && (
          <div className="wt-review-box">
            <div className="wt-review-kv">
              <span>{t("Action")}</span>
              <strong>{operationLabel(review.operation)}</strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Amount")}</span>
              <strong className="f-mono">
                {`${review.amountHuman} ${review.symbol || "SOL"}`}
              </strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Recipient")}</span>
              <span className="f-mono">
                {resolveRecipientLabel(review.destination, wallets)}
              </span>
            </div>
            <div className="wt-review-kv">
              <span>{t("Network fee")}</span>
              <span className="f-mono">
                {`${formatSolFromLamports(review.estimatedFeeLamports)} SOL`}
              </span>
            </div>
            <div className="wt-review-kv">
              <span>{t("Simulation")}</span>
              <span
                className={`f-pill${review.simulationOk ? " is-ok" : " is-danger"}`}
              >
                {review.simulationOk ? t("Verified") : t("Failed")}
              </span>
            </div>
            {review.simPreview && <SimulationDiffCard review={review} t={t} />}
            {review.simulationError && !review.simPreview && (
              <div className="wt-notice-err">{review.simulationError}</div>
            )}
            <button
              type="button"
              className="wt-btn-rose"
              disabled={busy || !review.simulationOk}
              onClick={async () => {
                const ok = await onExecuteReview(review);
                if (ok) onClose();
              }}
            >
              {t(
                review.custody === "hardware_standard"
                  ? "Sign on Hardware"
                  : "Approve & Send",
              )}
            </button>
          </div>
        )}
      </div>
    </Dialog>
  );
}
