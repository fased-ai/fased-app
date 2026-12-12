import { useState } from "react";
import {
  Check,
  Copy,
  ExternalLink,
  RefreshCw,
  Shield,
  ShieldAlert,
  ShieldCheck,
} from "../../icons";
import { useUI } from "../../ui-preferences";
import {
  formatCompactMarketCap,
  formatCompactVolume,
  formatMarketPrice,
} from "../../market-data";
import {
  BASE58_MINT_RE,
  type SolanaTokenMeta,
  type SolanaTokenSecurityAudit,
} from "../../wallets";
import { TokenAvatar } from "../wallets/TokenAvatar";
import { shortAddress, solscanTokenUrl } from "../wallets/wallet-helpers";

export function SolanaTokenAuditPanel({
  mint,
  meta = null,
  livePrice = 0,
  audit = null,
  busy = false,
  cluster,
  showHeaderSummary = false,
  refreshTestId,
  testId,
  onRefresh,
}: {
  mint: string;
  meta?: SolanaTokenMeta | null;
  livePrice?: number;
  audit?: SolanaTokenSecurityAudit | null;
  busy?: boolean;
  cluster?: string;
  showHeaderSummary?: boolean;
  refreshTestId?: string;
  testId?: string;
  onRefresh?: () => Promise<void> | void;
}) {
  const { t } = useUI();
  const [copied, setCopied] = useState(false);

  const displaySym =
    meta?.symbol || (BASE58_MINT_RE.test(mint) ? shortAddress(mint) : mint);
  const priceUsd = livePrice > 0 ? livePrice : (meta?.priceUsd ?? 0);
  const chg24h =
    typeof meta?.change24hPct === "number" && Number.isFinite(meta.change24hPct)
      ? meta.change24hPct
      : null;

  const extensions = audit
    ? [
        ...(audit.extensions ?? []),
        ...(audit.permanentDelegate ? ["PermanentDelegate"] : []),
        ...(audit.nonTransferable ? ["NonTransferable"] : []),
        ...(audit.defaultAccountFrozen ? ["DefaultFrozen"] : []),
        ...(audit.transferHook ? ["TransferHook"] : []),
      ].filter((v, i, arr) => arr.indexOf(v) === i)
    : [];

  return (
    <div className="trd-sol-audit-panel" data-testid={testId}>
      {showHeaderSummary && (
        <div className="trd-sol-audit-hero">
          <div className="trd-sol-audit-hero-top">
            <div className="trd-sol-audit-hero-id">
              <TokenAvatar
                mint={mint}
                symbol={displaySym}
                logoUri={meta?.logoUri}
                size={24}
              />
              <div className="trd-sol-audit-hero-names">
                <strong className="mono">{displaySym}</strong>
                {meta?.name && meta.name !== meta.symbol && (
                  <span className="subtle">{meta.name}</span>
                )}
              </div>
            </div>
            <div className="trd-sol-audit-hero-px mono">
              <strong>
                {priceUsd > 0 ? `$${formatMarketPrice(priceUsd)}` : "—"}
              </strong>
              {chg24h !== null && (
                <span className={chg24h >= 0 ? "wt-pos" : "wt-neg"}>
                  {`${chg24h >= 0 ? "+" : ""}${chg24h.toFixed(2)}%`}
                </span>
              )}
            </div>
          </div>

          <div className="trd-sol-audit-kpis mono">
            <div>
              <span className="subtle">{t("MCap")}</span>
              <strong>
                {meta?.marketCapUsd && meta.marketCapUsd > 0
                  ? formatCompactMarketCap(meta.marketCapUsd)
                  : "—"}
              </strong>
            </div>
            <div>
              <span className="subtle">{t("Liq")}</span>
              <strong>
                {meta?.liquidityUsd && meta.liquidityUsd > 0
                  ? formatCompactMarketCap(meta.liquidityUsd)
                  : "—"}
              </strong>
            </div>
            <div>
              <span className="subtle">{t("Vol")}</span>
              <strong>
                {meta?.volume24hUsd && meta.volume24hUsd > 0
                  ? `$${formatCompactVolume(meta.volume24hUsd)}`
                  : "—"}
              </strong>
            </div>
          </div>

          {BASE58_MINT_RE.test(mint) && (
            <div className="trd-sol-audit-mintbar mono">
              <button
                type="button"
                className="wt-tok-mint-btn"
                title={mint}
                onClick={() => {
                  void navigator.clipboard?.writeText(mint).catch(() => {});
                  setCopied(true);
                  window.setTimeout(() => setCopied(false), 1400);
                }}
              >
                <span>{shortAddress(mint, 6, 6)}</span>
                {copied ? (
                  <Check size={11} aria-hidden="true" />
                ) : (
                  <Copy size={11} aria-hidden="true" />
                )}
              </button>
              <a
                className="wt-tok-ext-link"
                href={solscanTokenUrl(mint, cluster)}
                target="_blank"
                rel="noopener noreferrer"
                aria-label={t("View on Solscan")}
                title={t("View on Solscan")}
              >
                <span>Solscan</span>
                <ExternalLink size={10} aria-hidden="true" />
              </a>
            </div>
          )}
        </div>
      )}

      <div className="trd-sol-audit-head">
        <span className="trd-sol-audit-title">
          {audit ? (
            audit.riskLevel === "danger" ? (
              <ShieldAlert size={13} className="wt-neg" aria-hidden="true" />
            ) : audit.riskLevel === "safe" ? (
              <ShieldCheck size={13} className="wt-pos" aria-hidden="true" />
            ) : (
              <Shield size={13} aria-hidden="true" />
            )
          ) : (
            <Shield size={13} className="subtle" aria-hidden="true" />
          )}
          <span>{t("Token Security Audit")}</span>
        </span>
        <div className="trd-sol-audit-head-right">
          {audit && (
            <span
              className={`mono ${audit.riskLevel === "danger" ? "wt-neg" : audit.riskLevel === "safe" ? "wt-pos" : ""}`}
            >
              {`${t("Risk")} ${Math.round(audit.riskScore)}/100`}
            </span>
          )}
          {onRefresh && (
            <button
              type="button"
              className="f-icon-btn"
              data-testid={refreshTestId}
              aria-label={t("Refresh audit")}
              title={t("Refresh audit")}
              disabled={busy}
              onClick={() => void onRefresh()}
            >
              <RefreshCw
                size={12}
                className={busy ? "is-spinning" : ""}
                aria-hidden="true"
              />
            </button>
          )}
        </div>
      </div>

      {!audit ? (
        <div className="trade-pane-empty">
          {busy ? t("Loading…") : t("Security audit unavailable")}
        </div>
      ) : (
        <>
          <div className="trd-sol-audit-grid mono">
            <div>
              <span className="f-muted">{t("Verified")}</span>
              <span className={audit.verified === true ? "wt-pos" : "f-muted"}>
                {audit.verified === true
                  ? t("Yes")
                  : audit.verified === false
                    ? t("No")
                    : "—"}
              </span>
            </div>
            <div>
              <span className="f-muted">{t("Mint Auth")}</span>
              <span
                className={
                  audit.mintAuthorityDisabled === true
                    ? "wt-pos"
                    : audit.mintAuthorityDisabled === false
                      ? "wt-neg"
                      : "f-muted"
                }
              >
                {audit.mintAuthorityDisabled === true
                  ? t("Revoked")
                  : audit.mintAuthorityDisabled === false
                    ? t("Active")
                    : "—"}
              </span>
            </div>
            <div>
              <span className="f-muted">{t("Freeze Auth")}</span>
              <span
                className={
                  audit.freezeAuthorityDisabled === true
                    ? "wt-pos"
                    : audit.freezeAuthorityDisabled === false
                      ? "wt-neg"
                      : "f-muted"
                }
              >
                {audit.freezeAuthorityDisabled === true
                  ? t("Revoked")
                  : audit.freezeAuthorityDisabled === false
                    ? t("Active")
                    : "—"}
              </span>
            </div>
            <div>
              <span className="f-muted">{t("LP Locked")}</span>
              <span>
                {typeof audit.lpLockedPct === "number"
                  ? `${audit.lpLockedPct.toFixed(1)}%`
                  : "—"}
              </span>
            </div>
            <div>
              <span className="f-muted">{t("Top 10")}</span>
              <span>
                {typeof audit.top10HoldersPct === "number"
                  ? `${audit.top10HoldersPct.toFixed(1)}%`
                  : "—"}
              </span>
            </div>
            <div>
              <span className="f-muted">{t("Dev %")}</span>
              <span>
                {typeof audit.devHoldingsPct === "number"
                  ? `${audit.devHoldingsPct.toFixed(1)}%`
                  : "—"}
              </span>
            </div>
            <div>
              <span className="f-muted">{t("Bundled")}</span>
              {(() => {
                const bundledChecked =
                  audit.bundledDetected === true ||
                  audit.bundledDetected === false ||
                  (audit.sources ?? []).includes("rugcheck");
                return (
                  <span
                    className={
                      audit.bundledDetected === true
                        ? "wt-neg"
                        : bundledChecked
                          ? "wt-pos"
                          : "f-muted"
                    }
                  >
                    {audit.bundledDetected === true
                      ? t("Detected")
                      : bundledChecked
                        ? t("None")
                        : "—"}
                  </span>
                );
              })()}
            </div>
            <div>
              <span className="f-muted">{t("Token-2022")}</span>
              <span>
                {audit.isToken2022
                  ? `${audit.transferFeeBps ? `${(audit.transferFeeBps / 100).toFixed(2)}% fee` : t("Yes")}`
                  : t("SPL")}
              </span>
            </div>
          </div>

          {extensions.length > 0 && (
            <div className="trd-sol-audit-ext mono f-muted">
              {`${t("Extensions")}: ${extensions.join(", ")}`}
            </div>
          )}

          {(audit.risks ?? []).length > 0 && (
            <ul className="trd-sol-audit-risks">
              {(audit.risks ?? []).map((r, idx) => (
                <li
                  key={`${r.name}-${idx}`}
                  className={r.level === "danger" ? "wt-neg" : "f-muted"}
                >
                  <strong>{r.name}</strong>
                  {r.value ? ` · ${r.value}` : ""}
                  {r.description ? ` — ${r.description}` : ""}
                </li>
              ))}
            </ul>
          )}

          {(audit.sources ?? []).length > 0 && (
            <div className="trd-sol-audit-src mono f-muted">
              {`${t("Sources")}: ${(audit.sources ?? []).join(" · ")}`}
            </div>
          )}
        </>
      )}
    </div>
  );
}
