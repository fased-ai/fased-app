import { useEffect, useRef, useState } from "react";
import { Dialog } from "../../components/shared";
import { useUI } from "../../ui-preferences";
import {
  drainWallet,
  fetchWalletRemovalPreflight,
  listWallets,
  type SolanaWallet,
  type WalletRemovalPreflight,
} from "../../wallets";
import { filterRoleMiningWallets, miningReplacements } from "../../wen-mining";

function label(w: SolanaWallet) {
  return w.name + " · " + w.publicKey.slice(0, 4) + "…" + w.publicKey.slice(-4);
}

export function MineWalletReplacement({
  core,
  source,
  cluster,
  onClose,
  onSwitch,
  onAdd,
  onManage,
  isCurrent,
}: {
  core: Parameters<typeof drainWallet>[0];
  source: SolanaWallet;
  cluster: string;
  onClose: () => void;
  onSwitch: (wallets: SolanaWallet[], target: string) => void;
  onAdd: () => void;
  onManage: () => void;
  isCurrent: () => boolean;
}) {
  const { t } = useUI();
  const [pf, setPf] = useState<WalletRemovalPreflight | null>(null);
  const [choices, setChoices] = useState<SolanaWallet[]>([]);
  const [target, setTarget] = useState("");
  const [review, setReview] = useState(false);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [refresh, setRefresh] = useState(0);
  const running = useRef(false);
  const alive = useRef(false);
  const selected = choices.find((w) => w.id === target);
  useEffect(() => {
    let cancelled = false;
    alive.current = true;
    setLoading(true);
    setError("");
    setPf(null);
    setReview(false);
    void Promise.all([
      fetchWalletRemovalPreflight(core, source.id),
      listWallets(core),
    ])
      .then(([{ preflight }, res]) => {
        if (cancelled) return;
        if (preflight.walletId !== source.id || preflight.archived)
          throw new Error();
        setChoices(miningReplacements(res.wallets, cluster, source.id));
        setPf(preflight);
      })
      .catch(() => {
        if (!cancelled)
          setError(t("Could not check this wallet. Refresh to try again."));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
      alive.current = false;
    };
  }, [core, source.id, cluster, refresh, t]);
  async function apply(drain: boolean) {
    if (
      !pf ||
      !selected ||
      loading ||
      running.current ||
      !isCurrent() ||
      (drain && !review)
    )
      return;
    running.current = true;
    setSaving(true);
    setError("");
    try {
      const res = await listWallets(core);
      const wallets = filterRoleMiningWallets(res.wallets, cluster);
      const old = wallets.find((w) => w.id === source.id);
      const next = miningReplacements(wallets, cluster, source.id).find(
        (w) => w.id === selected.id,
      );
      if (!alive.current || !isCurrent()) return;
      if (
        !old ||
        old.publicKey !== source.publicKey ||
        !!old.policy.draining !== pf.draining ||
        !next ||
        next.publicKey !== selected.publicKey
      ) {
        setError(t("Wallet availability changed. Refresh and choose again."));
        return;
      }
      if (drain) {
        const result = await drainWallet(core, source.id);
        if (!alive.current || !isCurrent()) return;
        if (
          result.wallet.id !== source.id ||
          !result.wallet.policy.draining ||
          result.preflight.walletId !== source.id
        )
          throw new Error();
        setPf(result.preflight);
        if (result.preflight.activeTasks || result.preflight.activeSessions) {
          setError(
            t("Drain started. Check remaining sessions and tasks in Wallets."),
          );
          return;
        }
        onSwitch(
          wallets.map((w) => (w.id === source.id ? result.wallet : w)),
          next.id,
        );
      } else onSwitch(wallets, next.id);
    } catch {
      if (alive.current)
        setError(
          t(
            "Switch incomplete. Refresh to check wallet status before continuing.",
          ),
        );
    } finally {
      running.current = false;
      if (alive.current) {
        setSaving(false);
        setReview(false);
      }
    }
  }
  return (
    <Dialog
      title={t("Replace wallet")}
      className="mine-dialog"
      onClose={() => {
        if (!running.current) onClose();
      }}
    >
      <div className="mine-replace">
        <div className="mine-replace-line">
          <strong>{label(source)}</strong>
          <span>{cluster}</span>
        </div>
        <div className="mine-replace-line">
          <strong>{t("Exit progress")}</strong>
          <button
            type="button"
            disabled={saving || loading}
            onClick={() => setRefresh((v) => v + 1)}
          >
            {loading ? t("Checking…") : t("Refresh")}
          </button>
        </div>
        {pf && (
          <>
            <dl>
              {[
                [t("Sessions"), pf.activeSessions],
                [t("Active tasks"), pf.activeTasks],
                [t("To reveal"), pf.unrevealedCommits],
                [t("Settling"), pf.inFlightRounds],
                [t("To claim"), pf.claimableRounds],
                [t("Rent accounts"), pf.openNonces],
              ].map(([name, value]) => (
                <div key={name}>
                  <dt>{name}</dt>
                  <dd>{value}</dd>
                </div>
              ))}
            </dl>
            <div className="mine-replace-line">
              <strong role="status">
                {pf.canArchive
                  ? pf.draining
                    ? t("Ready to archive")
                    : t("No pending obligations")
                  : t("Exit pending")}
              </strong>
              <button type="button" disabled={saving} onClick={onManage}>
                {t("Open in Wallets")}
              </button>
            </div>
            {pf.blockingReasons?.length > 0 && (
              <ul>
                {[...new Set(pf.blockingReasons)].map((reason) => (
                  <li key={reason}>{reason}</li>
                ))}
              </ul>
            )}
            <p>
              {t(
                "Balances, claims and rent stay with the original wallet. Archiving is separate.",
              )}
            </p>
            {choices.length > 0 && (
              <label>
                {t("Use for new mining")}
                <select
                  value={selected?.id ?? ""}
                  disabled={saving || review}
                  onChange={(e) => setTarget(e.currentTarget.value)}
                >
                  <option value="">{t("Choose a mining wallet")}</option>
                  {choices.map((w) => (
                    <option key={w.id} value={w.id}>
                      {label(w)}
                    </option>
                  ))}
                </select>
              </label>
            )}
            {!review && (
              <button type="button" disabled={saving} onClick={onAdd}>
                {t("+ Add Mining Wallet")}
              </button>
            )}
            {review && selected ? (
              <>
                <p>
                  {t(
                    "Drain stops active and paused sessions, pauses active tasks and blocks new mining on",
                  )}{" "}
                  <strong>{source.name}</strong>.{" "}
                  {t("Existing rounds stay there. New work uses")}{" "}
                  <strong>{selected.name}</strong>.
                </p>
                <div className="mine-replace-actions">
                  <button disabled={saving} onClick={() => setReview(false)}>
                    {t("Back")}
                  </button>
                  <button
                    disabled={saving}
                    className="wrx-primary"
                    onClick={() => void apply(true)}
                  >
                    {t("Confirm drain & switch")}
                  </button>
                </div>
              </>
            ) : (
              choices.length > 0 && (
                <>
                  <p>
                    {pf.draining
                      ? t("Switching leaves this wallet draining.")
                      : t("Switch only keeps both wallets running.")}
                  </p>
                  <div className="mine-replace-actions">
                    {!pf.draining && (
                      <button
                        disabled={!selected || saving || !!error}
                        onClick={() => setReview(true)}
                      >
                        {t("Drain & switch")}
                      </button>
                    )}
                    <button
                      className="wrx-primary"
                      disabled={!selected || saving || !!error}
                      onClick={() => void apply(false)}
                    >
                      {pf.draining ? t("Switch wallet") : t("Switch only")}
                    </button>
                  </div>
                </>
              )
            )}
          </>
        )}
        {error && <p role="alert">{error}</p>}
      </div>
    </Dialog>
  );
}
