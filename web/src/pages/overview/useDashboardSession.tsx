import { useRef, useState } from "react";
import { useUI } from "../../ui-preferences";
import { useWorkspace } from "../../workspace";
import { type SolanaWallet, type WalletBalanceResult } from "../../wallets";
import { type MiningStatus, type PortfolioResponse } from "../../wen-mining";
import { type TradeBot, type TradeSnapshot } from "../../trade-engine";
import { type UniversalTask } from "../../tasks";
import { type AutomationControlState } from "../../automation";
import { type IntelEvent } from "../../news";
export function useDashboardSession() {
  const { t } = useUI();
  const {
    core,
    streamClient,
    navigate,
    openSettingsModal,
    pushNotification,
    setNoticesOpen,
  } = useWorkspace();
  const isReady = core.mode === "ready";

  const [loadError, setLoadError] = useState("");
  const [refreshTick, setRefreshTick] = useState(0);
  const lastBalanceFetchRef = useRef(0);

  const [wallets, setWallets] = useState<SolanaWallet[]>([]);
  const [balances, setBalances] = useState<Record<string, WalletBalanceResult>>(
    {},
  );
  const [mining, setMining] = useState<MiningStatus | null>(null);
  const [miningPortfolio, setMiningPortfolio] =
    useState<PortfolioResponse | null>(null);
  const [tradeSnap, setTradeSnap] = useState<TradeSnapshot | null>(null);
  const [tradeBots, setTradeBots] = useState<TradeBot[]>([]);
  const [tasks, setTasks] = useState<UniversalTask[]>([]);
  const [autoState, setAutoState] = useState<AutomationControlState | null>(
    null,
  );
  const [unreadAlerts, setUnreadAlerts] = useState(0);
  const [headlines, setHeadlines] = useState<IntelEvent[]>([]);
  const [controlBusy, setControlBusy] = useState(false);

  return {
    t,
    core,
    streamClient,
    navigate,
    openSettingsModal,
    pushNotification,
    setNoticesOpen,
    isReady,
    loadError,
    setLoadError,
    refreshTick,
    setRefreshTick,
    lastBalanceFetchRef,
    wallets,
    setWallets,
    balances,
    setBalances,
    mining,
    setMining,
    miningPortfolio,
    setMiningPortfolio,
    tradeSnap,
    setTradeSnap,
    tradeBots,
    setTradeBots,
    tasks,
    setTasks,
    autoState,
    setAutoState,
    unreadAlerts,
    setUnreadAlerts,
    headlines,
    setHeadlines,
    controlBusy,
    setControlBusy,
  };
}
export type DashboardSession = ReturnType<typeof useDashboardSession>;
