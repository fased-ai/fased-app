import { useState } from "react";
import { Dialog } from "../shared";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { getTradeState, type TradePaperPosition } from "../../trade-engine";
import type { TaskRun } from "../../tasks";

type Receipt = {
  review: string;
  fillId?: string;
  pending?: boolean;
  symbol: string;
  quantity: number;
  venue: string;
  side: string;
  totalUsd: number;
  maxUsd: number;
  minConfidence: number;
  signal: {
    direction: string;
    confidence: number;
    expiresAt: number;
    model: string;
  };
};

export function PaperExit({
  run,
  direction,
}: {
  run: TaskRun;
  direction: string;
}) {
  const { t } = useUI(),
    core = useCore();
  const [open, show] = useState(false),
    [busy, wait] = useState(false),
    [error, fail] = useState("");
  const [positions, list] = useState<TradePaperPosition[]>([]),
    [positionId, choose] = useState("");
  const [cap, limit] = useState(""),
    [threshold, setThreshold] = useState("75"),
    [result, setResult] = useState<Receipt>();
  if (
    run.status !== "completed" ||
    run.triggerSource !== "scheduler" ||
    run.tainted ||
    !["positive", "negative"].includes(direction)
  )
    return null;
  async function review(mode: "load" | "preview" | "confirm") {
    if (busy) return;
    wait(true);
    fail("");
    if (mode === "load") {
      show(true);
      setResult(undefined);
      choose("");
      list([]);
    }
    try {
      const r = await core.request<Receipt>(
        `tasks/${encodeURIComponent(run.taskId)}/paper-exit`,
        "POST",
        {
          runId: run.id,
          ...(mode === "load"
            ? {}
            : {
                positionId,
                maxUsd: Number(cap),
                minConfidence: Number(threshold) / 100,
              }),
          ...(mode === "confirm" ? { review: result?.review } : {}),
        },
      );
      if (r.fillId || mode !== "load") {
        setResult(r);
        return;
      }
      if (Date.now() / 1000 >= run.finishedAt + 300) {
        fail(t("Signal expired"));
        return;
      }
      const rows = ((await getTradeState(core)).paperPositions ?? []).filter(
        (p) =>
          p.status === "open" &&
          !p.taskId &&
          p.side === (direction === "negative" ? "buy" : "sell") &&
          !p.symbol.includes("/") &&
          !p.symbol.startsWith("@"),
      );
      list(rows);
      if (!rows.length) fail(t("No matching Paper position"));
    } catch (e) {
      fail(e instanceof Error ? e.message : t("Review failed"));
      if (mode === "confirm") setResult(undefined);
    } finally {
      wait(false);
    }
  }
  return (
    <>
      <button
        className="tsk-chip"
        type="button"
        onClick={() => void review("load")}
      >
        {t("Paper exit")}
      </button>
      {open && (
        <Dialog
          title={t("Paper exit")}
          onClose={() => {
            if (!busy) show(false);
          }}
        >
          <div className="dialog-body">
            {result ? (
              <>
                <strong>
                  {result.venue} · {result.side} {result.quantity}{" "}
                  {result.symbol}
                </strong>
                <p>
                  {result.signal.model} · {result.signal.direction}{" "}
                  {Math.round(result.signal.confidence * 100)}% ≥{" "}
                  {Math.round(result.minConfidence * 100)}%
                </p>
                <p>
                  {t("Maximum")} ${result.maxUsd} · {t("With fees")} $
                  {result.totalUsd.toFixed(4)}
                </p>
                {result.fillId ? (
                  <>
                    <strong>
                      {result.pending
                        ? t("Journal pending")
                        : t("Recorded in Journal")}
                    </strong>
                    <p className="f-mono">{result.fillId}</p>
                  </>
                ) : (
                  <>
                    <p>
                      {t("Expires")}{" "}
                      {new Date(
                        result.signal.expiresAt * 1000,
                      ).toLocaleTimeString()}
                    </p>
                    <div className="tsk-hero-actions">
                      <button
                        type="button"
                        disabled={busy}
                        onClick={() => setResult(undefined)}
                      >
                        {t("Edit")}
                      </button>
                      <button
                        type="button"
                        className="primary"
                        disabled={busy}
                        onClick={() => void review("confirm")}
                      >
                        {t("Confirm exit")}
                      </button>
                    </div>
                  </>
                )}
              </>
            ) : (
              positions.length > 0 && (
                <>
                  <div className="tsk-hero-actions">
                    {positions.map((p) => (
                      <button
                        type="button"
                        className="tsk-chip"
                        aria-pressed={positionId === p.id}
                        key={p.id}
                        disabled={busy}
                        onClick={() => choose(p.id)}
                      >
                        {positionId === p.id ? "✓ " : ""}
                        {p.venue} · {p.quantity} {p.symbol} ·{" "}
                        {p.side === "buy" ? t("Long") : t("Short")}
                      </button>
                    ))}
                  </div>
                  <div className="tsk-link-form">
                    <label>
                      {t("USD cap")}
                      <input
                        type="number"
                        disabled={busy}
                        min={0.01}
                        step="0.01"
                        value={cap}
                        onChange={(e) => limit(e.target.value)}
                      />
                    </label>
                    <label>
                      {t("Confidence %")}
                      <input
                        type="number"
                        min={50}
                        max={100}
                        disabled={busy}
                        value={threshold}
                        onChange={(e) => setThreshold(e.target.value)}
                      />
                    </label>
                    <button
                      type="button"
                      disabled={
                        busy ||
                        !positionId ||
                        !(Number(cap) > 0) ||
                        Number(threshold) < 50 ||
                        Number(threshold) > 100
                      }
                      onClick={() => void review("preview")}
                    >
                      {t("Review")}
                    </button>
                  </div>
                </>
              )
            )}
            {busy && <span role="status">{t("Checking…")}</span>}
            {error && <p role="alert">{error}</p>}
          </div>
        </Dialog>
      )}
    </>
  );
}
