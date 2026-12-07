import { useEffect, useMemo, useState, type FormEvent } from "react";
import {
  ArrowLeft,
  Check,
  Copy,
  Crosshair,
  ExternalLink,
  Eye,
  Plus,
  RefreshCw,
  Search,
  Shield,
} from "../../icons";
import {
  addWatchedWallet,
  batchImportWatchedWallets,
  detectOsintTarget,
  fetchTokenBubbleMap,
  sleuthWallet,
  type CoreRequestOnly,
  type OsintEdge,
  type OsintNode,
  type TokenBubbleMapResponse,
  type WalletSleuthResponse,
  type WatchedWallet,
} from "../../wallets";
import { OsintBubbleGraph } from "./OsintBubbleGraph";
import {
  shortAddress,
  solscanAddressUrl,
  solscanTokenUrl,
  solscanTxUrl,
} from "./wallet-helpers";

export interface OsintInspectSeed {
  address: string;
  mode?: "auto" | "wallet" | "token";
  chain?: "solana" | "evm" | "hyperliquid";
  cluster?: "mainnet-beta" | "devnet";
  label?: string;
}

export function WalletOsintPanel({
  core,
  seed,
  fromWatchlist = false,
  t,
  onBackToWatchlist,
  onWatchedUpdated,
  onError,
  onNotice,
}: {
  core: CoreRequestOnly;
  seed?: OsintInspectSeed | null;
  fromWatchlist?: boolean;
  t: (key: string) => string;
  onBackToWatchlist?: () => void;
  onWatchedUpdated?: (items: WatchedWallet[]) => void;
  onError: (msg: string) => void;
  onNotice: (msg: string) => void;
}) {
  const [query, setQuery] = useState(seed?.address || "");
  const [modeChoice, setModeChoice] = useState<"auto" | "wallet" | "token">(
    seed?.mode || "auto",
  );
  const [chain, setChain] = useState<"solana" | "evm" | "hyperliquid">(
    seed?.chain || "solana",
  );
  const [cluster, setCluster] = useState<"mainnet-beta" | "devnet">(
    seed?.cluster || "mainnet-beta",
  );
  const [depth, setDepth] = useState<"fast" | "deep">("fast");
  const [loading, setLoading] = useState(false);

  const [sleuthData, setSleuthData] = useState<WalletSleuthResponse | null>(
    null,
  );
  const [tokenData, setTokenData] = useState<TokenBubbleMapResponse | null>(
    null,
  );
  const [selectedNode, setSelectedNode] = useState<OsintNode | null>(null);
  const [selectedEdge, setSelectedEdge] = useState<OsintEdge | null>(null);
  const [selectedClusterId, setSelectedClusterId] = useState("");
  const [actFilter, setActFilter] = useState<"all" | "in" | "out" | "swap">(
    "all",
  );
  const [copiedAddr, setCopiedAddr] = useState("");

  async function runInspect(
    targetAddr: string,
    targetMode: "auto" | "wallet" | "token",
    targetChain: "solana" | "evm" | "hyperliquid",
    targetDepth: "fast" | "deep",
    force = false,
    targetCluster: "mainnet-beta" | "devnet" = cluster,
  ) {
    const clean = targetAddr.trim();
    if (!clean) return;
    onError("");
    setLoading(true);
    setSelectedNode(null);
    setSelectedEdge(null);
    setSelectedClusterId("");
    try {
      let resolvedMode = targetMode;
      let resolvedChain = targetChain;
      if (targetMode === "auto") {
        if (clean.startsWith("0x")) {
          resolvedMode = "wallet";
          if (resolvedChain === "solana") resolvedChain = "evm";
        } else {
          const det = await detectOsintTarget(core, clean, targetCluster);
          resolvedMode = det.kind === "solana_mint" ? "token" : "wallet";
          resolvedChain = det.kind === "evm_wallet" ? "evm" : "solana";
        }
      }
      if (resolvedMode === "token") {
        const res = await fetchTokenBubbleMap(core, {
          mint: clean,
          cluster: targetCluster,
          depth: targetDepth,
          force,
        });
        setSleuthData(null);
        setTokenData(res);
      } else {
        const res = await sleuthWallet(core, {
          address: clean,
          chain: resolvedChain,
          cluster: targetCluster,
          hop: 1,
          force,
        });
        setTokenData(null);
        setSleuthData(res);
      }
    } catch (err) {
      onError(err instanceof Error ? err.message : t("OSINT scan failed"));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    if (!seed?.address) return;
    setQuery(seed.address);
    setModeChoice(seed.mode || "auto");
    setChain(seed.chain || "solana");
    void runInspect(
      seed.address,
      seed.mode || "auto",
      seed.chain || "solana",
      depth,
      false,
    );
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [seed?.address, seed?.mode, seed?.chain]);

  function handleSubmit(e: FormEvent) {
    e.preventDefault();
    void runInspect(query, modeChoice, chain, depth, false);
  }

  async function handleCopy(text: string) {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedAddr(text);
      window.setTimeout(() => setCopiedAddr(""), 1200);
    } catch {
      // ignore clipboard limitations
    }
  }

  async function handleAddWatch(addr: string, label?: string) {
    try {
      const targetChain = addr.startsWith("0x") ? chain : "solana";
      const res = await addWatchedWallet(core, {
        address: addr,
        chain: targetChain === "solana" ? "solana" : targetChain,
        label: label || shortAddress(addr, 4, 4),
      });
      onNotice(`${t("Added to Watchlist")}: ${res.item.label}`);
    } catch (err) {
      onError(
        err instanceof Error ? err.message : t("Could not add watched address"),
      );
    }
  }

  async function handleWatchCluster(members: string[], clusterLabel: string) {
    if (members.length === 0) return;
    try {
      const rawText = members
        .map((m, idx) => `solana,${m},${clusterLabel} #${idx + 1}`)
        .join("\n");
      const res = await batchImportWatchedWallets(core, {
        rawText,
        defaultChain: "solana",
        alertsEnabled: true,
      });
      if (onWatchedUpdated) onWatchedUpdated(res.items ?? []);
      onNotice(`${res.added} ${t("cluster wallets added to Watchlist")}`);
    } catch (err) {
      onError(
        err instanceof Error ? err.message : t("Could not watch cluster"),
      );
    }
  }

  const filteredActivities = useMemo(() => {
    if (!sleuthData) return [];
    if (actFilter === "all") return sleuthData.activities;
    if (actFilter === "in") {
      return sleuthData.activities.filter(
        (a) =>
          a.kind === "transfer_in" ||
          a.kind === "funding" ||
          a.kind === "deposit",
      );
    }
    if (actFilter === "out") {
      return sleuthData.activities.filter(
        (a) => a.kind === "transfer_out" || a.kind === "withdraw",
      );
    }
    return sleuthData.activities.filter(
      (a) => a.kind === "swap" || a.kind === "perp_fill",
    );
  }, [sleuthData, actFilter]);

  return (
    <div className="wt-osint-root" aria-label={t("On-Chain Investigate")}>
      <form className="wt-wcard wt-osint-search-bar" onSubmit={handleSubmit}>
        {fromWatchlist && onBackToWatchlist && (
          <button
            type="button"
            className="wt-btn-soft"
            onClick={onBackToWatchlist}
          >
            <ArrowLeft size={13} aria-hidden="true" />
            <span>{t("Watchlist")}</span>
          </button>
        )}
        <div className="wt-osint-input-wrap">
          <Search size={14} aria-hidden="true" />
          <input
            type="text"
            aria-label={t("Address or token mint")}
            placeholder={t("Paste Solana wallet, token mint, or 0x address…")}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            spellCheck={false}
          />
        </div>
        <select
          className="wt-wallet-select wt-osint-select"
          aria-label={t("Scan mode")}
          value={modeChoice}
          onChange={(e) =>
            setModeChoice(e.target.value as "auto" | "wallet" | "token")
          }
        >
          <option value="auto">{t("Auto")}</option>
          <option value="wallet">{t("Wallet Flow")}</option>
          <option value="token">{t("Token Bubble Map")}</option>
        </select>
        {query.trim().startsWith("0x") && modeChoice !== "token" && (
          <select
            className="wt-wallet-select wt-osint-select"
            aria-label={t("Chain")}
            value={chain}
            onChange={(e) =>
              setChain(e.target.value as "solana" | "evm" | "hyperliquid")
            }
          >
            <option value="evm">EVM</option>
            <option value="hyperliquid">Hyperliquid</option>
          </select>
        )}
        {!query.trim().startsWith("0x") && (
          <div className="f-seg" role="group" aria-label={t("Cluster")}>
            <button
              type="button"
              aria-pressed={cluster === "mainnet-beta"}
              onClick={() => setCluster("mainnet-beta")}
            >
              {t("Mainnet")}
            </button>
            <button
              type="button"
              aria-pressed={cluster === "devnet"}
              onClick={() => setCluster("devnet")}
            >
              {t("Devnet")}
            </button>
          </div>
        )}
        <div className="f-seg" role="group" aria-label={t("Scan depth")}>
          <button
            type="button"
            aria-pressed={depth === "fast"}
            onClick={() => setDepth("fast")}
          >
            {t("Fast")}
          </button>
          <button
            type="button"
            aria-pressed={depth === "deep"}
            data-tooltip={t("Deep scan (~2,200 Helius credits)")}
            onClick={() => setDepth("deep")}
          >
            {t("Deep")}
          </button>
        </div>
        <button
          type="submit"
          className="wt-btn-rose-sm"
          disabled={loading || !query.trim()}
        >
          <Crosshair size={13} aria-hidden="true" />
          <span>{loading ? t("Scanning…") : t("Inspect")}</span>
        </button>
      </form>

      {!sleuthData && !tokenData && !loading && (
        <div className="wt-wpanel wt-wempty-hero">
          <Crosshair size={26} aria-hidden="true" />
          <h3>{t("Wallet Sleuth & Token Bubble Map")}</h3>
          <p className="wt-wmeta-note">
            {t(
              "Click any watched wallet or paste any Solana address / token mint to inspect funding links, counterparty flow, and top-holder clusters.",
            )}
          </p>
        </div>
      )}

      {sleuthData && (
        <div className="wt-osint-stack">
          <div className="wt-wcard wt-osint-summary">
            <div className="wt-whero-top">
              <div className="wt-whero-id">
                <h2>{sleuthData.label || shortAddress(sleuthData.address)}</h2>
                <span className="f-pill f-mono">
                  {sleuthData.chain.toUpperCase()}
                </span>
                {sleuthData.entityType && (
                  <span className="f-pill is-ok">{sleuthData.entityType}</span>
                )}
                {sleuthData.funder && (
                  <button
                    type="button"
                    className="f-pill is-warn"
                    data-tooltip={`${t("Origin Funder")}: ${sleuthData.funder.address}`}
                    onClick={() => {
                      setQuery(sleuthData.funder!.address);
                      void runInspect(
                        sleuthData.funder!.address,
                        "wallet",
                        "solana",
                        depth,
                        false,
                      );
                    }}
                  >
                    {`${t("Funded by")}: ${sleuthData.funder.label || shortAddress(sleuthData.funder.address)}`}
                  </button>
                )}
              </div>
              <div className="wt-whero-actions">
                <button
                  type="button"
                  className="wt-btn-soft f-mono"
                  data-tooltip={sleuthData.address}
                  onClick={() => void handleCopy(sleuthData.address)}
                >
                  <span>{shortAddress(sleuthData.address, 6, 4)}</span>
                  {copiedAddr === sleuthData.address ? (
                    <Check size={11} aria-hidden="true" />
                  ) : (
                    <Copy size={11} aria-hidden="true" />
                  )}
                </button>
                {sleuthData.chain === "solana" && (
                  <a
                    className="f-icon-btn"
                    href={solscanAddressUrl(
                      sleuthData.address,
                      sleuthData.cluster,
                    )}
                    target="_blank"
                    rel="noopener noreferrer"
                    data-tooltip={t("View on Solscan")}
                    aria-label={t("View on Solscan")}
                  >
                    <ExternalLink size={13} aria-hidden="true" />
                  </a>
                )}
                <button
                  type="button"
                  className="f-icon-btn"
                  disabled={loading}
                  data-tooltip={t("Refresh scan")}
                  aria-label={t("Refresh scan")}
                  onClick={() =>
                    void runInspect(
                      sleuthData.address,
                      "wallet",
                      sleuthData.chain,
                      depth,
                      true,
                    )
                  }
                >
                  <RefreshCw size={13} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() =>
                    void handleAddWatch(sleuthData.address, sleuthData.label)
                  }
                >
                  <Plus size={12} aria-hidden="true" />
                  <span>{t("Watch")}</span>
                </button>
              </div>
            </div>

            <div className="wt-wkpibar">
              <div className="wt-wkpi">
                <span>{t("Balance")}</span>
                <strong className="f-mono">
                  {`${sleuthData.balanceNative} ${sleuthData.balanceSymbol}`}
                </strong>
              </div>
              <div className="wt-wkpi">
                <span>{t("Total Inflow")}</span>
                <strong className="f-mono wt-pos">
                  {`+${sleuthData.totalInSol.toFixed(2)} ${sleuthData.balanceSymbol}`}
                </strong>
              </div>
              <div className="wt-wkpi">
                <span>{t("Total Outflow")}</span>
                <strong className="f-mono wt-neg">
                  {`-${sleuthData.totalOutSol.toFixed(2)} ${sleuthData.balanceSymbol}`}
                </strong>
              </div>
              <div className="wt-wkpi">
                <span>{t("Credits")}</span>
                <strong className="f-mono">
                  {sleuthData.cached
                    ? `0 (${t("Cached")})`
                    : String(sleuthData.creditsUsed)}
                </strong>
              </div>
            </div>
            {(sleuthData.limitedByPlan || sleuthData.note) && (
              <div className="wt-wmeta-note">{sleuthData.note}</div>
            )}
          </div>

          <div className="wt-osint-grid">
            <OsintBubbleGraph
              mode="wallet-flow"
              nodes={sleuthData.nodes}
              edges={sleuthData.edges}
              selectedNodeId={selectedNode?.id}
              t={t}
              onSelectNode={(n) => {
                setSelectedNode(n);
                setSelectedEdge(null);
              }}
              onSelectEdge={(e) => {
                setSelectedEdge(e);
                setSelectedNode(null);
              }}
            />

            <aside className="wt-wcard wt-osint-inspector">
              <h3>{t("Inspector")}</h3>
              {selectedNode ? (
                <div className="wt-form-stack">
                  <div className="wt-kv-rows">
                    <div className="wt-kv-row">
                      <span>{t("Label")}</span>
                      <strong>{selectedNode.label}</strong>
                    </div>
                    <div className="wt-kv-row">
                      <span>{t("Role")}</span>
                      <span className="f-mono">{selectedNode.category}</span>
                    </div>
                    {selectedNode.entityType && (
                      <div className="wt-kv-row">
                        <span>{t("Entity")}</span>
                        <strong>{selectedNode.entityType}</strong>
                      </div>
                    )}
                    {selectedNode.volumeSol ? (
                      <div className="wt-kv-row">
                        <span>{t("Volume")}</span>
                        <strong className="f-mono">
                          {`${selectedNode.volumeSol.toFixed(2)} SOL`}
                        </strong>
                      </div>
                    ) : null}
                    {selectedNode.txCount ? (
                      <div className="wt-kv-row">
                        <span>{t("Interactions")}</span>
                        <strong className="f-mono">
                          {selectedNode.txCount}
                        </strong>
                      </div>
                    ) : null}
                  </div>
                  <div className="wt-rail-btns">
                    <button
                      type="button"
                      className="wt-btn-rose-sm"
                      onClick={() => {
                        setQuery(selectedNode.address);
                        void runInspect(
                          selectedNode.address,
                          "wallet",
                          selectedNode.address.startsWith("0x")
                            ? sleuthData.chain
                            : "solana",
                          depth,
                          false,
                        );
                      }}
                    >
                      <Crosshair size={12} aria-hidden="true" />
                      <span>{t("Pivot 1-Hop")}</span>
                    </button>
                    <button
                      type="button"
                      className="wt-btn-soft"
                      onClick={() =>
                        void handleAddWatch(
                          selectedNode.address,
                          selectedNode.label,
                        )
                      }
                    >
                      <Eye size={12} aria-hidden="true" />
                      <span>{t("Watch")}</span>
                    </button>
                  </div>
                </div>
              ) : selectedEdge ? (
                <div className="wt-kv-rows">
                  <div className="wt-kv-row">
                    <span>{t("Link")}</span>
                    <strong>{selectedEdge.edgeType}</strong>
                  </div>
                  <div className="wt-kv-row">
                    <span>{t("Flow")}</span>
                    <strong className="f-mono">
                      {selectedEdge.label || `${selectedEdge.txCount || 1} tx`}
                    </strong>
                  </div>
                  {selectedEdge.sampleSig && (
                    <div className="wt-kv-row">
                      <span>{t("Sample Tx")}</span>
                      <a
                        className="wt-rpc-rec-link f-mono"
                        href={solscanTxUrl(
                          selectedEdge.sampleSig,
                          sleuthData.cluster,
                        )}
                        target="_blank"
                        rel="noopener noreferrer"
                      >
                        <span>
                          {shortAddress(selectedEdge.sampleSig, 4, 4)}
                        </span>
                        <ExternalLink size={10} aria-hidden="true" />
                      </a>
                    </div>
                  )}
                </div>
              ) : (
                <p className="wt-wmeta-note">
                  {t(
                    "Select any bubble or link to inspect flows and pivot 1-hop deeper.",
                  )}
                </p>
              )}
            </aside>
          </div>

          <div className="wt-wcard">
            <div className="wt-wcard-head">
              <h3>{t("On-Chain Activity")}</h3>
              <div className="wt-preset-chips">
                {(
                  [
                    { id: "all", label: t("All") },
                    { id: "in", label: t("In") },
                    { id: "out", label: t("Out") },
                    { id: "swap", label: t("Swaps") },
                  ] as const
                ).map((f) => (
                  <button
                    key={f.id}
                    type="button"
                    aria-pressed={actFilter === f.id}
                    onClick={() => setActFilter(f.id)}
                  >
                    {f.label}
                  </button>
                ))}
              </div>
            </div>
            {filteredActivities.length === 0 ? (
              <p className="wt-wmeta-note">{t("No recent activity found.")}</p>
            ) : (
              <table className="wt-wtable">
                <thead>
                  <tr>
                    <th>{t("Action")}</th>
                    <th>{t("Counterparty")}</th>
                    <th>{t("Amount")}</th>
                    <th>{t("Tx")}</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredActivities.map((act) => (
                    <tr key={act.signature + act.kind}>
                      <td
                        data-tooltip={
                          act.timestamp
                            ? new Date(act.timestamp * 1000).toLocaleString()
                            : undefined
                        }
                      >
                        {act.summary}
                      </td>
                      <td className="f-mono" data-tooltip={act.counterparty}>
                        {act.counterpartyLabel ||
                          (act.counterparty
                            ? shortAddress(act.counterparty, 4, 4)
                            : "—")}
                      </td>
                      <td className="f-mono">
                        {act.amountHuman
                          ? `${act.amountHuman} ${act.symbol || ""}`
                          : "—"}
                      </td>
                      <td>
                        {act.signature && !act.signature.startsWith("0x") ? (
                          <a
                            className="wt-rpc-rec-link f-mono"
                            href={solscanTxUrl(
                              act.signature,
                              sleuthData.cluster,
                            )}
                            target="_blank"
                            rel="noopener noreferrer"
                          >
                            <span>{shortAddress(act.signature, 4, 4)}</span>
                            <ExternalLink size={10} aria-hidden="true" />
                          </a>
                        ) : (
                          <span className="f-mono">
                            {shortAddress(act.signature || "—", 4, 4)}
                          </span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        </div>
      )}

      {tokenData && (
        <div className="wt-osint-stack">
          <div className="wt-wcard wt-osint-summary">
            <div className="wt-whero-top">
              <div className="wt-whero-id">
                <h2>{`${tokenData.symbol} · ${tokenData.name}`}</h2>
                <span
                  className={`f-pill${tokenData.mintAuthorityActive ? " is-warn" : " is-ok"}`}
                >
                  <Shield size={11} aria-hidden="true" />
                  <span>
                    {tokenData.mintAuthorityActive
                      ? t("Mint Auth Active")
                      : t("Mint Renounced")}
                  </span>
                </span>
                <span
                  className={`f-pill${tokenData.freezeAuthorityActive ? " is-warn" : " is-ok"}`}
                >
                  {tokenData.freezeAuthorityActive
                    ? t("Freeze Auth Active")
                    : t("Freeze Renounced")}
                </span>
              </div>
              <div className="wt-whero-actions">
                <button
                  type="button"
                  className="wt-btn-soft f-mono"
                  data-tooltip={tokenData.mint}
                  onClick={() => void handleCopy(tokenData.mint)}
                >
                  <span>{shortAddress(tokenData.mint, 6, 4)}</span>
                  {copiedAddr === tokenData.mint ? (
                    <Check size={11} aria-hidden="true" />
                  ) : (
                    <Copy size={11} aria-hidden="true" />
                  )}
                </button>
                <a
                  className="f-icon-btn"
                  href={solscanTokenUrl(tokenData.mint, tokenData.cluster)}
                  target="_blank"
                  rel="noopener noreferrer"
                  data-tooltip={t("View on Solscan")}
                  aria-label={t("View on Solscan")}
                >
                  <ExternalLink size={13} aria-hidden="true" />
                </a>
                <button
                  type="button"
                  className="f-icon-btn"
                  disabled={loading}
                  data-tooltip={t("Refresh Bubble Map")}
                  aria-label={t("Refresh Bubble Map")}
                  onClick={() =>
                    void runInspect(
                      tokenData.mint,
                      "token",
                      "solana",
                      depth,
                      true,
                    )
                  }
                >
                  <RefreshCw size={13} aria-hidden="true" />
                </button>
              </div>
            </div>

            <div className="wt-wkpibar">
              <div className="wt-wkpi">
                <span>{t("Top 10 Held")}</span>
                <strong className="f-mono">{`${tokenData.top10Pct.toFixed(1)}%`}</strong>
              </div>
              <div className="wt-wkpi">
                <span>{t("Connected Clusters")}</span>
                <strong className="f-mono wt-warn">{`${tokenData.connectedPct.toFixed(1)}%`}</strong>
              </div>
              <div className="wt-wkpi">
                <span>{t("Largest Cluster")}</span>
                <strong className="f-mono">{`${tokenData.largestClusterPct.toFixed(1)}%`}</strong>
              </div>
              <div className="wt-wkpi">
                <span>{t("LP / Burn")}</span>
                <strong className="f-mono">{`${tokenData.lpBurnPct.toFixed(1)}%`}</strong>
              </div>
            </div>
            {(tokenData.limitedByPlan || tokenData.note) && (
              <div className="wt-wmeta-note">{tokenData.note}</div>
            )}
          </div>

          <div className="wt-osint-grid">
            <OsintBubbleGraph
              mode="token-map"
              nodes={tokenData.nodes}
              edges={tokenData.edges}
              clusters={tokenData.clusters}
              selectedNodeId={selectedNode?.id}
              selectedClusterId={selectedClusterId}
              t={t}
              onSelectNode={(n) => {
                setSelectedNode(n);
                setSelectedClusterId(n.clusterId || "");
              }}
            />

            <aside className="wt-wcard wt-osint-inspector">
              <h3>{t("Connected Clusters")}</h3>
              {tokenData.clusters.length === 0 ? (
                <p className="wt-wmeta-note">
                  {t("No linked insider clusters detected among top holders.")}
                </p>
              ) : (
                <div className="wt-osint-cluster-list">
                  {tokenData.clusters.map((cg) => (
                    <div
                      key={cg.id}
                      className={`wt-osint-cluster-card${selectedClusterId === cg.id ? " is-selected" : ""}`}
                    >
                      <button
                        type="button"
                        className="wt-osint-cluster-btn"
                        onClick={() =>
                          setSelectedClusterId((cur) =>
                            cur === cg.id ? "" : cg.id,
                          )
                        }
                      >
                        <strong>{cg.label}</strong>
                        <span className="f-mono">{`${cg.totalPct.toFixed(1)}% (${cg.holderCount})`}</span>
                      </button>
                      <span className="wt-wmeta-note">{cg.reason}</span>
                      <button
                        type="button"
                        className="wt-btn-soft"
                        onClick={() =>
                          void handleWatchCluster(cg.members, cg.label)
                        }
                      >
                        <Eye size={11} aria-hidden="true" />
                        <span>{t("Watch cluster")}</span>
                      </button>
                    </div>
                  ))}
                </div>
              )}

              {selectedNode && (
                <div className="wt-kv-rows">
                  <div className="wt-kv-row">
                    <span>{t("Selected")}</span>
                    <strong>{selectedNode.label}</strong>
                  </div>
                  <div className="wt-kv-row">
                    <span>{t("Share")}</span>
                    <strong className="f-mono">
                      {`${(selectedNode.pctSupply ?? 0).toFixed(2)}%`}
                    </strong>
                  </div>
                  <div className="wt-kv-row">
                    <span>{t("Balance")}</span>
                    <strong className="f-mono">
                      {selectedNode.balanceHuman || "—"}
                    </strong>
                  </div>
                  <button
                    type="button"
                    className="wt-btn-rose-sm"
                    onClick={() => {
                      setQuery(selectedNode.address);
                      setModeChoice("wallet");
                      void runInspect(
                        selectedNode.address,
                        "wallet",
                        "solana",
                        depth,
                        false,
                      );
                    }}
                  >
                    <Crosshair size={12} aria-hidden="true" />
                    <span>{t("Sleuth wallet")}</span>
                  </button>
                </div>
              )}
            </aside>
          </div>

          <div className="wt-wcard">
            <div className="wt-wcard-head">
              <h3>{t("Top Holders")}</h3>
              <span className="f-pill f-mono">{tokenData.holderCount}</span>
            </div>
            <table className="wt-wtable">
              <thead>
                <tr>
                  <th>#</th>
                  <th>{t("Wallet / Entity")}</th>
                  <th>{t("Supply %")}</th>
                  <th>{t("Balance")}</th>
                  <th>{t("Actions")}</th>
                </tr>
              </thead>
              <tbody>
                {tokenData.nodes.map((h, i) => (
                  <tr key={h.id}>
                    <td className="f-mono">{i + 1}</td>
                    <td>
                      <div className="wt-tok-title">
                        <strong>{h.label}</strong>
                        <span className="f-pill">{h.category}</span>
                      </div>
                    </td>
                    <td className="f-mono">{`${(h.pctSupply ?? 0).toFixed(2)}%`}</td>
                    <td className="f-mono">{h.balanceHuman || "—"}</td>
                    <td>
                      <div className="wt-whero-actions">
                        <button
                          type="button"
                          className="wt-btn-soft"
                          onClick={() => {
                            setQuery(h.address);
                            setModeChoice("wallet");
                            void runInspect(
                              h.address,
                              "wallet",
                              "solana",
                              depth,
                              false,
                            );
                          }}
                        >
                          <Crosshair size={11} aria-hidden="true" />
                          <span>{t("Sleuth")}</span>
                        </button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  );
}
