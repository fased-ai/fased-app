import { useState } from "react";
import { useWorkspace } from "../../workspace";

import { oracleCoverage } from "./mine-oracle-history";

export function MineOracleHistory({
  cluster,
  latest,
}: {
  cluster: string;
  latest: number;
}) {
  const { core } = useWorkspace();
  const [value, setValue] = useState(latest > 0 ? String(latest) : "");
  const [pending, setPending] = useState(false);
  const [coverage, setCoverage] = useState<ReturnType<typeof oracleCoverage>>();
  const [error, setError] = useState(false);
  const valid =
    /^[1-9]\d*$/.test(value) &&
    Number.isSafeInteger(Number(value)) &&
    Number(value) <= latest;
  async function verify() {
    if (!valid || pending || core.mode !== "ready") return;
    setPending(true);
    setError(false);
    setCoverage(undefined);
    try {
      const res = await core.request<unknown>(
        `mining/oracle/history?cluster=${encodeURIComponent(cluster)}&round=${value}`,
      );
      setCoverage(oracleCoverage(res, value));
    } catch {
      setError(true);
    } finally {
      setPending(false);
    }
  }
  return (
    <section className="mine-modal-form">
      <label>
        Historical round
        <input
          className="mine-modal-input"
          inputMode="numeric"
          maxLength={16}
          value={value}
          disabled={pending}
          onChange={(e) => {
            setCoverage(undefined);
            setError(false);
            setValue(e.target.value.trim());
          }}
        />
      </label>
      <button
        type="button"
        className="wt-btn-soft"
        disabled={pending || !valid}
        onClick={() => void verify()}
      >
        {pending ? "Checking…" : "Verify signatures"}
      </button>
      {error && (
        <small role="alert">
          Could not verify this deployment or round. Check your network and try
          again.
        </small>
      )}
      {coverage && (
        <>
          <div role="status">
            <strong>{coverage.status}</strong> · #{value} · Open {coverage.open}
            /3 · Close {coverage.close}/3
          </div>
          <table className="wrx-entry-table mine-scenarios">
            <thead>
              <tr>
                <th>Recorder</th>
                <th>Open</th>
                <th>Close</th>
              </tr>
            </thead>
            <tbody>
              {[0, 1, 2].map((i) => (
                <tr key={i}>
                  <th scope="row">Oracle {i}</th>
                  {[coverage.reports[i], coverage.reports[i + 3]].map((r) => (
                    <td key={r.phase}>
                      {r.status === "valid"
                        ? "✓ $" + (Number(r.medianP2) / 100).toFixed(2)
                        : (
                            {
                              missing: "Missing",
                              invalid: "Invalid",
                              unavailable: "Unavailable",
                            } as const
                          )[r.status]}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
          <small>
            ✓ Verified against the current recorder keys. Counts show signatures
            for this round only, not votes used in settlement.
            {coverage.reports.some((r) => r.status === "missing") &&
              " Missing reports were absent from the recorder archive."}
            {coverage.reports.some((r) => r.status === "unavailable") &&
              " Some requests failed. Try again."}
          </small>
        </>
      )}
    </section>
  );
}
