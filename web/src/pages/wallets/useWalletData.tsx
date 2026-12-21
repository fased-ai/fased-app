import type { WalletSession } from "./useWalletSession";
import { useCallback, useEffect, useRef } from "react";
import {
  fetchVaultLockStatus,
  fetchWalletBalance,
  fetchWalletBalancesSummary,
  fetchWalletHistory,
  listAddressBook,
  listVenueAccounts,
  listWalletActivity,
  listWalletClusters,
  listWallets,
  listWatchedWallets,
  type OnchainTxRecord,
  type SolanaWallet,
} from "../../wallets";
import { listEVMWallets } from "../../evm-wallets";
import { ALL_WALLETS_ID } from "../../components/wallets/WalletSidebar";
export function useWalletData(session: WalletSession) {
  const { selected } = session;
  const balanceFetchedRef = useRef<Set<string>>(new Set());
  const balanceInFlightRef = useRef<Set<string>>(new Set());
  const summaryFetchedKeyRef = useRef<string>("");
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);
  const detailEpochRef = useRef(0);
  const historyCacheRef = useRef<
    Map<string, { fetchedAt: number; txs: OnchainTxRecord[] }>
  >(new Map());

  const loadEvmWallets = useCallback(async () => {
    if (session.core.mode !== "ready") return;
    try {
      const res = await listEVMWallets(session.core);
      session.setEvmWallets(res.wallets ?? []);
      if (res.defaultRpc) session.setEvmDefaultRpc(res.defaultRpc);
    } catch {
      // Non-fatal while signer unlocks
    }
  }, [session.core.mode, session.core.request]);

  const loadWallets = useCallback(async () => {
    if (session.core.mode !== "ready") return [];
    try {
      const [res, lockRes] = await Promise.all([
        listWallets(session.core),
        fetchVaultLockStatus(session.core).catch(() => null),
      ]);
      const list = res.wallets ?? [];
      session.setWallets(list);
      if (lockRes) session.setVaultLockStatus(lockRes);
      if (res.security) session.setSecurityPosture(res.security);
      if (res.defaultRpc) session.setDefaultRpc(res.defaultRpc);
      if (typeof res.ownerPasswordSet === "boolean") {
        session.setOwnerPasswordSet(res.ownerPasswordSet);
      }
      if (list.length > 0) {
        const firstActive = list.find((w) => !w.policy.archived) ?? list[0];
        session.setSelectedId((prev) =>
          prev === ALL_WALLETS_ID ||
          prev.startsWith("cluster:") ||
          list.some((w) => w.id === prev)
            ? prev
            : firstActive.id,
        );
      } else {
        session.setSelectedId("");
      }
      void Promise.allSettled([
        listAddressBook(session.core),
        listVenueAccounts(session.core),
        listWalletClusters(session.core),
        listEVMWallets(session.core),
        listWatchedWallets(session.core),
      ]).then(([abRes, venRes, cluRes, evmRes, watchRes]) => {
        if (abRes.status === "fulfilled") {
          session.setAddressBook(abRes.value.entries ?? []);
        }
        if (venRes.status === "fulfilled") {
          session.setVenueAccounts(venRes.value.accounts ?? []);
        }
        if (cluRes.status === "fulfilled") {
          session.setClusters(cluRes.value.clusters ?? []);
        }
        if (evmRes.status === "fulfilled") {
          session.setEvmWallets(evmRes.value.wallets ?? []);
          if (evmRes.value.defaultRpc) {
            session.setEvmDefaultRpc(evmRes.value.defaultRpc);
          }
        }
        if (watchRes.status === "fulfilled") {
          session.setWatchedWallets(watchRes.value.items ?? []);
        }
      });
      return list;
    } catch (e) {
      session.setError(
        e instanceof Error ? e.message : "Failed to load wallets",
      );
      return [];
    }
  }, [session.core.mode, session.core.request]);

  const loadHistory = useCallback(
    async (walletId: string, force = false, epoch?: number) => {
      if (!walletId || session.core.mode !== "ready") return;
      const cached = historyCacheRef.current.get(walletId);
      if (!force && cached && Date.now() - cached.fetchedAt < 60_000) {
        if (epoch === undefined || epoch === detailEpochRef.current) {
          session.setHistory(cached.txs);
        }
        return;
      }
      try {
        const res = await fetchWalletHistory(session.core, walletId, 15);
        const txs = res.transactions ?? [];
        historyCacheRef.current.set(walletId, { fetchedAt: Date.now(), txs });
        if (epoch === undefined || epoch === detailEpochRef.current) {
          session.setHistory(txs);
        }
      } catch {
        if (epoch === undefined || epoch === detailEpochRef.current) {
          session.setHistory(cached?.txs ?? []);
        }
      }
    },
    [session.core.mode, session.core.request],
  );

  const loadActivity = useCallback(
    async (walletId: string, epoch?: number) => {
      if (!walletId || session.core.mode !== "ready") return;
      try {
        const res = await listWalletActivity(session.core, walletId);
        if (epoch !== undefined && epoch !== detailEpochRef.current) return;
        session.setReviews(res.reviews ?? []);
        session.setLedger(res.ledger ?? []);
        session.setAudit(res.audit ?? []);
      } catch {
        if (epoch !== undefined && epoch !== detailEpochRef.current) return;
        session.setReviews([]);
        session.setLedger([]);
        session.setAudit([]);
      }
    },
    [session.core.mode, session.core.request],
  );

  const refreshWalletBalance = useCallback(
    async (w: SolanaWallet, silent = false, force = false) => {
      if (!silent) {
        session.setBusy(true);
        session.setError("");
      }
      try {
        const bal = await fetchWalletBalance(session.core, w.id, force);
        session.setBalances((prev) => ({ ...prev, [w.id]: bal }));
      } catch (e) {
        if (!silent) {
          session.setError(
            e instanceof Error ? e.message : "Balance check failed",
          );
        }
      } finally {
        if (!silent) session.setBusy(false);
      }
    },
    [session.core],
  );

  useEffect(() => {
    void loadWallets();
  }, [loadWallets]);

  useEffect(() => {
    if (session.core.mode !== "ready" || session.wallets.length === 0) return;
    const configuredIds = session.wallets
      .filter((w) => w.rpc.configured)
      .map((w) => w.id)
      .sort()
      .join(",");
    if (!configuredIds || summaryFetchedKeyRef.current === configuredIds)
      return;
    summaryFetchedKeyRef.current = configuredIds;
    let active = true;
    void fetchWalletBalancesSummary(session.core)
      .then((summary) => {
        if (!active && !mountedRef.current) return;
        session.setBalances((prev) => {
          const next = { ...prev };
          for (const [id, bal] of Object.entries(summary)) {
            const existing = prev[id];
            if (
              existing &&
              (existing.dasUsed || (existing.tokens?.length ?? 0) > 0)
            ) {
              next[id] = {
                ...existing,
                lamports: bal.lamports,
                sol: bal.sol,
                solPriceUsd: bal.solPriceUsd ?? existing.solPriceUsd,
                solValueUsd: bal.solValueUsd ?? existing.solValueUsd,
                solChange24hPct:
                  bal.solChange24hPct ?? existing.solChange24hPct,
              };
            } else {
              next[id] = bal;
            }
          }
          return next;
        });
      })
      .catch(() => {
        // Selected-wallet full balance fetch below still runs reliably.
      });
    return () => {
      active = false;
    };
  }, [session.core.mode, session.core.request, session.wallets]);

  useEffect(() => {
    if (session.core.mode !== "ready" || !selected || !selected.rpc.configured)
      return;
    const wid = selected.id;
    if (
      balanceFetchedRef.current.has(wid) ||
      balanceInFlightRef.current.has(wid)
    ) {
      return;
    }
    let active = true;
    balanceInFlightRef.current.add(wid);
    void fetchWalletBalance(session.core, wid)
      .then((bal) => {
        if (!active && !mountedRef.current) return;
        balanceFetchedRef.current.add(wid);
        session.setBalances((prev) => ({ ...prev, [wid]: bal }));
      })
      .catch(() => {
        // Ignore silent fetch error; explicit refresh surfaces toast/error.
      })
      .finally(() => {
        balanceInFlightRef.current.delete(wid);
      });
    return () => {
      active = false;
    };
  }, [
    session.core.mode,
    session.core.request,
    selected?.id,
    selected?.rpc.configured,
  ]);

  useEffect(() => {
    const epoch = ++detailEpochRef.current;
    if (!selected) {
      session.setReviews([]);
      session.setLedger([]);
      session.setAudit([]);
      session.setHistory([]);
      return;
    }
    const cachedHist = historyCacheRef.current.get(selected.id);
    session.setHistory(cachedHist ? cachedHist.txs : []);
    void loadActivity(selected.id, epoch);
    if (session.activeTab === "activity") {
      void loadHistory(selected.id, false, epoch);
    }
  }, [
    selected?.id,
    selected?.updatedAt,
    session.activeTab,
    loadActivity,
    loadHistory,
  ]);

  async function refreshAllBalances() {
    session.setBusy(true);
    session.setError("");
    try {
      const list = await loadWallets();
      const configured = list.filter((w) => w.rpc.configured);
      if (configured.length > 0) {
        const summary = await fetchWalletBalancesSummary(session.core, true);
        session.setBalances((prev) => ({ ...prev, ...summary }));
      }
      if (selected && selected.rpc.configured) {
        const selBal = await fetchWalletBalance(
          session.core,
          selected.id,
          true,
        );
        balanceFetchedRef.current.add(selected.id);
        session.setBalances((prev) => ({
          ...prev,
          [selected.id]: selBal,
        }));
      }
      if (selected) {
        await loadActivity(selected.id);
        if (session.activeTab === "activity") {
          await loadHistory(selected.id, true);
        }
      }
    } catch (e) {
      session.setError(
        e instanceof Error ? e.message : "Balance refresh failed",
      );
    } finally {
      session.setBusy(false);
    }
  }

  return {
    refreshAllBalances,
    loadEvmWallets,
    loadWallets,
    loadHistory,
    loadActivity,
    refreshWalletBalance,
  };
}
export type WalletData = ReturnType<typeof useWalletData>;
