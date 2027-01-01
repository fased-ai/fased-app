import { balanceTimestamp } from "../../components/wallets/wallet-helpers";
import type { TradeSession } from "./useTradeSession";
import type { TradeAccountData } from "./useTradeAccountData";
import { useCallback, useEffect, useState } from "react";
import {
  scheduleHyperliquidCancel,
  type HyperliquidSpotBalance,
  type HyperliquidTwapState,
  type VenueOpenOrder,
  type VenuePosition,
} from "../../wallets";
import {
  buildHyperliquidUserTopic,
  buildLighterUserTopic,
} from "../../stream-store";
export function usePrivateStreams(
  session: TradeSession,
  tradeAccountData: TradeAccountData,
  refreshTrade: () => Promise<void>,
) {
  const scope = JSON.stringify([
    session.selectedVenueAccount?.id,
    session.selectedVenueAccount?.network,
    session.activeHlVault,
  ]);
  const [risk, setRisk] = useState<{
    scope: string;
    after?: number;
    failed?: boolean;
  }>();
  const reqRef = session.tradeReqRef;
  const consumeRisk = useCallback(
    (env: unknown) => {
      const frame = env as {
        event?: string;
        gap?: boolean;
        payload?: { channel?: string; data?: unknown };
      };
      if (!frame.gap && (frame.event || frame.payload?.channel) !== "riskSync")
        return false;
      const status = frame.gap ? "pending" : frame.payload?.data;
      if (status === "ready") {
        // A policy read started before this acknowledgement cannot lift the gate.
        setRisk({ scope, after: reqRef.current });
        void refreshTrade();
      } else setRisk({ scope, failed: status === "failed" });
      return true;
    },
    [scope, refreshTrade, reqRef],
  );
  useEffect(() => {
    if (
      !session.streamClient ||
      session.core.mode !== "ready" ||
      !session.selectedVenueAccount ||
      session.selectedVenueAccount.accountType !== "hyperliquid_api"
    ) {
      return;
    }
    setRisk(undefined);
    const acctId = session.selectedVenueAccount.id;
    const topic = buildHyperliquidUserTopic(
      acctId,
      session.activeHlVault || undefined,
    );
    let fallbackTimer: number | undefined;
    const parseTwapPairs = (raw: unknown): HyperliquidTwapState[] | null => {
      const pairs = Array.isArray(raw)
        ? raw
        : raw &&
            typeof raw === "object" &&
            Array.isArray((raw as { states?: unknown }).states)
          ? (raw as { states: unknown[] }).states
          : null;
      if (!pairs) return null;
      const out: HyperliquidTwapState[] = [];
      for (const pair of pairs) {
        if (!Array.isArray(pair) || pair.length < 2) continue;
        const twapId = Number(pair[0]);
        const st = pair[1] as Record<string, unknown> | null;
        if (!Number.isFinite(twapId) || twapId <= 0 || !st) continue;
        const coin = String(st.coin ?? "").trim();
        if (!coin) continue;
        out.push({
          twapId,
          coin,
          user: st.user ? String(st.user) : undefined,
          side: String(st.side ?? ""),
          size: String(st.sz ?? st.size ?? "0"),
          executedSize: String(st.executedSz ?? st.executedSize ?? "0"),
          executedNtl: st.executedNtl ? String(st.executedNtl) : undefined,
          minutes: Number(st.minutes ?? 0),
          reduceOnly: Boolean(st.reduceOnly),
          randomize: Boolean(st.randomize),
          timestamp: Number(st.timestamp ?? Date.now()),
        });
      }
      return out;
    };

    const unsub = session.streamClient.subscribe(topic, (env) => {
      const envelope = env as {
        event?: string;
        payload?: { channel?: string; data?: unknown };
      };
      const ch = envelope?.event || envelope?.payload?.channel || "";
      if (consumeRisk(env)) return;
      const data = envelope?.payload?.data as
        Record<string, unknown> | undefined;

      // Consume webData2 & twapStates directly in RAM — zero REST storms!
      if (ch === "webData2" && data && typeof data === "object") {
        const chState = data.clearinghouseState as
          | {
              marginSummary?: {
                accountValue?: string;
                totalMarginUsed?: string;
                totalNtlPos?: string;
                totalRawUsd?: string;
              };
              crossMaintenanceMarginUsed?: string;
              withdrawable?: string;
              assetPositions?: Array<{
                position?: {
                  coin?: string;
                  szi?: string;
                  entryPx?: string;
                  positionValue?: string;
                  unrealizedPnl?: string;
                  returnOnEquity?: string;
                  liquidationPx?: string;
                  marginUsed?: string;
                  maxLeverage?: number;
                  leverage?: { type?: string; value?: number };
                  cumFunding?: { allTime?: string; sinceOpen?: string };
                };
              }>;
            }
          | undefined;
        if (chState) {
          const acctVal = Number(chState.marginSummary?.accountValue);
          const marginUsed = Number(chState.marginSummary?.totalMarginUsed);
          const withdrawable = Number(chState.withdrawable);
          const totalNtl = Number(chState.marginSummary?.totalNtlPos);
          const totalRaw = Number(chState.marginSummary?.totalRawUsd);
          const maintMargin = Number(chState.crossMaintenanceMarginUsed);
          if (Number.isFinite(acctVal)) {
            session.setVenueAccounts((prev) =>
              prev.map((a) =>
                a.id !== acctId
                  ? a
                  : {
                      ...a,
                      accountValueUsd: acctVal,
                      withdrawableUsd: Number.isFinite(withdrawable)
                        ? withdrawable
                        : a.withdrawableUsd,
                      marginUsedUsd: Number.isFinite(marginUsed)
                        ? marginUsed
                        : a.marginUsedUsd,
                      totalNtlPosUsd: Number.isFinite(totalNtl)
                        ? totalNtl
                        : a.totalNtlPosUsd,
                      totalRawUsd: Number.isFinite(totalRaw)
                        ? totalRaw
                        : a.totalRawUsd,
                      crossMaintenanceMarginUsedUsd: Number.isFinite(
                        maintMargin,
                      )
                        ? maintMargin
                        : a.crossMaintenanceMarginUsedUsd,
                    },
              ),
            );
          }
          if (Array.isArray(chState.assetPositions)) {
            const corePositions: VenuePosition[] = [];
            for (const ap of chState.assetPositions) {
              const p = ap?.position;
              if (!p?.coin) continue;
              const rawSz = Number(p.szi ?? 0);
              if (!Number.isFinite(rawSz) || rawSz === 0) continue;
              const sz = Math.abs(rawSz);
              const posVal = Number(p.positionValue ?? 0);
              corePositions.push({
                venue: "hyperliquid",
                symbol: p.coin,
                side: rawSz > 0 ? "long" : "short",
                quantity: sz,
                entryPrice: Number(p.entryPx ?? 0),
                markPrice: posVal > 0 && sz > 0 ? posVal / sz : 0,
                liquidationPrice: Number(p.liquidationPx ?? 0) || undefined,
                unrealizedPnl: Number(p.unrealizedPnl ?? 0),
                leverage: Number(p.leverage?.value ?? 0) || undefined,
                maxLeverage: Number(p.maxLeverage ?? 0) || undefined,
                marginMode: p.leverage?.type || undefined,
                marginUsed: Number(p.marginUsed ?? 0) || undefined,
                returnOnEquity: Number(p.returnOnEquity ?? 0) || undefined,
                cumFundingSinceOpen:
                  Number(p.cumFunding?.sinceOpen ?? 0) || undefined,
                cumFundingAllTime:
                  Number(p.cumFunding?.allTime ?? 0) || undefined,
              });
            }
            session.setVenuePositions((prev) => {
              const hip3Prev = prev.filter((p) => p.symbol.includes(":"));
              return [...corePositions, ...hip3Prev];
            });
          }
        }
        if (Array.isArray(data.openOrders)) {
          const coreOrders: VenueOpenOrder[] = (
            data.openOrders as Array<Record<string, unknown>>
          )
            .filter((o) => o && typeof o.coin === "string")
            .map((o) => ({
              venue: "hyperliquid",
              orderId: String(o.oid ?? ""),
              clientOrderId: o.cloid ? String(o.cloid) : undefined,
              symbol: String(o.coin ?? ""),
              side: String(o.side ?? "").toUpperCase() === "B" ? "buy" : "sell",
              orderType: String(o.orderType ?? "Limit"),
              timeInForce: o.tif ? String(o.tif) : undefined,
              reduceOnly: Boolean(o.reduceOnly),
              price: Number(o.limitPx ?? 0),
              quantity: Number(o.sz ?? 0),
              origSize: Number(o.origSz ?? o.sz ?? 0),
              isTrigger: Boolean(o.isTrigger),
              triggerPrice: Number(o.triggerPx ?? 0) || undefined,
              triggerCondition: o.triggerCondition
                ? String(o.triggerCondition)
                : undefined,
              isPositionTpsl: Boolean(o.isPositionTpsl),
              status: "open",
              createdAt: Number(o.timestamp ?? 0) || undefined,
            }));
          session.setVenueOrders((prev) => {
            const hip3Prev = prev.filter((o) => o.symbol.includes(":"));
            return [...coreOrders, ...hip3Prev];
          });
          session.setOptimisticOrders([]);
        }
        const spotState = data.spotState as
          { balances?: HyperliquidSpotBalance[] } | undefined;
        if (spotState && Array.isArray(spotState.balances)) {
          const balances = spotState.balances;
          session.setHlSpotBalances(balances);
          if (!session.activeHlVault)
            session.setVenueAccounts((prev) =>
              prev.map((a) =>
                a.id === acctId ? { ...a, spotBalances: balances } : a,
              ),
            );
        }
        if (data.twapStates !== undefined) {
          const parsedTwaps = parseTwapPairs(data.twapStates);
          if (parsedTwaps) session.setVenueTwapStates(parsedTwaps);
        }
        return;
      }

      if (ch === "twapStates") {
        const parsedTwaps = parseTwapPairs(data);
        if (parsedTwaps) session.setVenueTwapStates(parsedTwaps);
        return;
      }

      if (ch === "orderUpdates" || ch === "userEvents") {
        session.setOptimisticOrders([]);
        if (fallbackTimer !== undefined) window.clearTimeout(fallbackTimer);
        fallbackTimer = window.setTimeout(() => {
          fallbackTimer = undefined;
          void tradeAccountData.refreshVenueAccountState(
            acctId,
            session.activeHlVault,
          );
        }, 1500);
      }
    });
    return () => {
      if (fallbackTimer !== undefined) window.clearTimeout(fallbackTimer);
      unsub();
    };
  }, [
    consumeRisk,
    session.streamClient,
    session.core.mode,
    session.selectedVenueAccount?.id,
    session.selectedVenueAccount?.accountType,
    session.activeHlVault,
    tradeAccountData.refreshVenueAccountState,
  ]);

  useEffect(() => {
    session.setHlDmsExpiresAtMs(0);
    session.setVenueTwapStates([]);
  }, [session.selectedVenueAccount?.id, session.activeHlVault]);

  useEffect(() => {
    if (
      !session.streamClient ||
      session.core.mode !== "ready" ||
      !session.selectedVenueAccount ||
      session.selectedVenueAccount.accountType !== "lighter_api"
    ) {
      return;
    }
    const acctId = session.selectedVenueAccount.id;
    setRisk(undefined);
    const topic = buildLighterUserTopic(acctId);
    let lastBalanceAt = 0;
    let syncTimer: number | undefined;
    const unsub = session.streamClient.subscribe(topic, (env) => {
      if (consumeRisk(env)) return;
      const payload = (
        env as {
          payload?: {
            kind?: string;
            collateral?: number;
            available?: number;
            positions?: Array<{
              symbol?: string;
              sign?: number;
              position?: number;
              avgEntryPrice?: number;
              positionValue?: number;
              unrealizedPnl?: number;
              liquidationPrice?: number;
              initialMarginFraction?: number;
              marginMode?: number;
              allocatedMargin?: number;
            }>;
          };
        }
      )?.payload;
      if (!payload) return;
      const accountFrame =
        payload.kind === "account" || payload.kind === "positions";
      let openPositions: number | undefined;
      if (accountFrame && Array.isArray(payload.positions)) {
        const nextPos: VenuePosition[] = payload.positions
          .filter((p) => (p.position ?? 0) > 0 && Boolean(p.symbol))
          .map((p) => {
            const sz = Math.abs(p.position ?? 0);
            const posVal = Math.abs(p.positionValue ?? 0);
            const entry = p.avgEntryPrice ?? 0;
            const imf = p.initialMarginFraction ?? 0;
            const lev =
              imf > 100
                ? Math.max(1, Math.round(10000 / imf))
                : imf > 0
                  ? Math.max(1, Math.round(100 / imf))
                  : 1;
            const marginUsed =
              (p.allocatedMargin ?? 0) > 0
                ? p.allocatedMargin!
                : posVal > 0
                  ? posVal / lev
                  : 0;
            const uPnl = p.unrealizedPnl ?? 0;
            return {
              venue: "lighter",
              symbol: p.symbol!,
              side: (p.sign ?? 1) < 0 ? "short" : "long",
              quantity: sz,
              entryPrice: entry,
              markPrice: sz > 0 && posVal > 0 ? posVal / sz : entry,
              liquidationPrice: p.liquidationPrice ?? 0,
              unrealizedPnl: uPnl,
              leverage: lev,
              marginMode: p.marginMode === 1 ? "isolated" : "cross",
              marginUsed,
              returnOnEquity: marginUsed > 0 ? uPnl / marginUsed : 0,
            };
          });
        session.setVenuePositions(nextPos);
        openPositions = nextPos.length;
      }
      // Balance-only deltas leave both position state and snapshot age intact.
      const { collateral, available } = payload;
      if (accountFrame) {
        // A rejoining tab can receive a cached frame older than its full read.
        const at = balanceTimestamp(env.ts);
        const hasBalance =
          Number.isFinite(collateral) || Number.isFinite(available);
        const acceptBalance = hasBalance && at > 0 && at >= lastBalanceAt;
        if (acceptBalance) lastBalanceAt = at;
        if (!acceptBalance && openPositions === undefined) return;
        session.setVenueAccounts((prev) =>
          prev.map((a) => {
            if (a.id !== acctId) return a;
            const current =
              acceptBalance && at >= balanceTimestamp(a.balanceFetchedAt);
            return {
              ...a,
              ...(current && Number.isFinite(collateral)
                ? { accountValueUsd: collateral }
                : {}),
              ...(current && Number.isFinite(available)
                ? { withdrawableUsd: available }
                : {}),
              ...(openPositions !== undefined ? { openPositions } : {}),
            };
          }),
        );
      }
      if (payload.kind === "orders" || payload.kind === "trades") {
        if (syncTimer) window.clearTimeout(syncTimer);
        syncTimer = window.setTimeout(() => {
          void tradeAccountData.refreshVenueAccountState(acctId);
          void tradeAccountData.refreshVenueHistoryTabs(
            acctId,
            session.activeBottomDockTab,
          );
        }, 350);
      }
    });
    return () => {
      if (syncTimer) window.clearTimeout(syncTimer);
      unsub();
    };
  }, [
    consumeRisk,
    session.activeBottomDockTab,
    session.core.mode,
    tradeAccountData.refreshVenueAccountState,
    tradeAccountData.refreshVenueHistoryTabs,
    session.selectedVenueAccount?.accountType,
    session.selectedVenueAccount?.id,
    session.streamClient,
  ]);

  useEffect(() => {
    if (
      session.core.mode !== "ready" ||
      !session.selectedVenueAccount ||
      (session.selectedVenueAccount.accountType !== "hyperliquid_api" &&
        session.selectedVenueAccount.accountType !== "lighter_api") ||
      session.hlDmsExpiresAtMs <= 0
    ) {
      return;
    }
    const acctId = session.selectedVenueAccount.id;
    let renewing = false;
    const timer = window.setInterval(() => {
      if (renewing) return;
      const remaining = session.hlDmsExpiresAtMs - Date.now();
      if (remaining <= 60_000) {
        renewing = true;
        const nextExpiry = Date.now() + 300_000;
        void scheduleHyperliquidCancel(
          session.core,
          acctId,
          nextExpiry,
          session.activeHlVault || undefined,
        )
          .then(() => {
            if (session.mountedRef.current)
              session.setHlDmsExpiresAtMs(nextExpiry);
          })
          .catch(() => {
            /* retry on next heartbeat tick */
          })
          .finally(() => {
            renewing = false;
          });
      }
    }, 15_000);
    return () => window.clearInterval(timer);
  }, [
    session.core,
    session.selectedVenueAccount?.id,
    session.selectedVenueAccount?.accountType,
    session.activeHlVault,
    session.hlDmsExpiresAtMs,
  ]);
  if (
    !session.streamClient ||
    session.core.mode !== "ready" ||
    risk?.scope !== scope
  )
    return "pending" as const;
  if (risk.failed) return "failed" as const;
  return risk.after !== undefined &&
    (session.trade?.readEpoch ?? 0) > risk.after
    ? ("ready" as const)
    : ("pending" as const);
}
