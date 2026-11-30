import { Shield } from "../../icons";
import type { WalletReview } from "../../wallets";

export function SimulationDiffCard({
  review,
  t,
}: {
  review: WalletReview;
  t: (key: string) => string;
}) {
  const sim = review.simPreview;
  if (!sim) return null;
  return (
    <div className="wt-sim-diff" data-testid="wallet-sim-diff">
      <div className="wt-sim-diff-head">
        <span className="wt-sim-diff-title">
          <Shield size={13} aria-hidden="true" />
          <span>{t("Simulation Preview")}</span>
        </span>
        <span
          className={`wt-sim-badge ${review.simulationOk ? "is-ok" : "is-warn"}`}
        >
          {review.simulationOk ? t("Verified") : t("Warning")}
        </span>
      </div>

      {sim.deltas && sim.deltas.length > 0 && (
        <div className="wt-sim-deltas">
          {sim.deltas.map((d, idx) => {
            const sign =
              d.direction === "in" ? "+" : d.direction === "out" ? "−" : "";
            const cls =
              d.direction === "in"
                ? "is-in"
                : d.direction === "out"
                  ? "is-out"
                  : "is-fee";
            return (
              <div
                key={`${d.direction}-${d.symbol}-${idx}`}
                className="wt-sim-delta-row"
              >
                <span className="wt-wmeta-note">
                  {d.direction === "fee"
                    ? t("Network fee")
                    : d.direction === "in"
                      ? t("Receive")
                      : t("Send")}
                </span>
                <strong className={`f-mono wt-sim-amt ${cls}`}>
                  {`${sign}${d.amountHuman} ${d.symbol}`}
                </strong>
              </div>
            );
          })}
        </div>
      )}

      {sim.programs && sim.programs.length > 0 && (
        <div className="wt-sim-programs">
          <span className="wt-wmeta-note">{t("Programs")}</span>
          <div className="wt-sim-prog-list">
            {sim.programs.map((p) => (
              <span key={p} className="wt-tok-tag">
                {p}
              </span>
            ))}
          </div>
        </div>
      )}

      {sim.warnings && sim.warnings.length > 0 && (
        <div className="wt-notice-err" role="alert">
          {sim.warnings.join(" · ")}
        </div>
      )}
    </div>
  );
}
