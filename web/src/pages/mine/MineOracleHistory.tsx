import { useState } from "react";
import { useWorkspace } from "../../workspace";

type Proof = {
  phase: 0 | 1;
  recorder: number;
  status: "valid" | "unavailable" | "unverified";
  medianP2?: string;
};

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
  const [reports, setReports] = useState<Proof[]>();
  const [error, setError] = useState(false);
  const valid =
    /^[1-9]\d*$/.test(value) &&
    Number.isSafeInteger(Number(value)) &&
    Number(value) <= latest;
  async function verify() {
    if (!valid || pending || core.mode !== "ready") return;
    setPending(true);
    setError(false);
    setReports(undefined);
    try {
      const res = await core.request<{ round: string; reports: Proof[] }>(
        `mining/oracle/history?cluster=${encodeURIComponent(cluster)}&round=${value}`,
      );
      if (
        res.round !== value ||
        res.reports.length !== 6 ||
        res.reports.some(
          (r, i) => r.phase !== Math.floor(i / 3) || r.recorder !== i % 3,
        )
      )
        throw Error();
      setReports(res.reports);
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
            setReports(undefined);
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
      {reports && (
        <>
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
                  {[reports[i], reports[i + 3]].map((r) => (
                    <td key={r.phase}>
                      {r.status === "valid"
                        ? "✓ $" + (Number(r.medianP2) / 100).toFixed(2)
                        : r.status}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
          <small>
            ✓ Signature matches the current recorder key. This does not
            establish which votes settled the round.
          </small>
        </>
      )}
    </section>
  );
}
