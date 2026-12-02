import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { CoreError, useCore } from "../core";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import {
  CandlestickChart,
  ChevronDown,
  Crosshair,
  Newspaper,
  Settings,
  Shield,
} from "../icons";
import { Dialog } from "../components/shared";
import { signWalletStandardTransaction } from "../wallet-standard";
import {
  cancelVenueAccountOrder,
  executeNativeWalletReview,
  fetchVenueAccountOpenOrders,
  fetchVenueAccountPositions,
  fetchWalletBalance,
  isWebAuthnAvailable,
  listVenueAccounts,
  listWallets,
  quoteTradeJupiterSwap,
  requestPasskeyStepUpToken,
  requestStepUpToken,
  setLocalOwnerPassword,
  submitHardwareSignedReview,
  type JupiterSwapQuoteRequest,
  type JupiterSwapQuoteResponse,
  type SolanaWallet,
  type VenueAccountPublic,
  type VenueOpenOrder,
  type VenuePosition,
  type WalletBalanceResult,
} from "../wallets";
import { CrosshairBus } from "../stream-store";
import {
  consumeTradeNewsHandoff,
  fetchIntelEvents,
  setNewsFocusEvent,
  type IntelEvent,
} from "../news";
import { DATA_PLUGINS_CHANGED_EVENT, fetchDataPlugins } from "../data-plugins";
import {
  approveDeskTicket,
  closeDeskPosition,
  formatCurrencyUSD,
  getDeskState,
  listLabScripts,
  rejectDeskTicket,
  type DeskSnapshot,
  type LabScript,
} from "../quantlab-desk";
import {
  defaultTradeWorkspaceConfig,
  deleteDrawing,
  ensureTilesForLayout,
  fetchDrawings,
  layoutTileCount,
  parseTradeWorkspaceConfig,
  saveDrawing,
  symbolOverlayKey,
  TRADE_STORAGE_KEY,
  venueDisplayName,
  type ChartDrawing,
  type ChartTileConfig,
  type Interval,
  type OrderflowTab,
  type PaperOrderPreview,
  type TradeLayoutMode,
  type TradeWorkspaceConfig,
  type WatchlistItem,
} from "../market-data";
import {
  cancelSolanaTrigger,
  cancelTradeOrder,
  consumeTradeSolanaHandoff,
  createSolanaTrigger,
  createTradeBot,
  deleteSolanaTrigger,
  deleteTradeBot,
  evaluateSolanaTriggers,
  evaluateTradeOrders,
  getTradeAccounts,
  getTradeState,
  listSolanaTriggers,
  listTradeBots,
  setGlobalKillSwitch,
  setTradeBotStatus,
  setTradeSolanaHandoff,
  submitTradeOrder,
  updateSolanaTrigger,
  type CreateSolanaTriggerRequest,
  type SolanaTrigger,
  type TradeAccountOption,
  type TradeBot,
  type TradeOrderRequest,
  type TradeSnapshot,
} from "../trade-engine";
import { ChartTile } from "../components/trade/ChartTile";
import { WatchlistPanel } from "../components/trade/WatchlistPanel";
import { OrderExecutionWidget } from "../components/trade/OrderExecutionWidget";
import { PositionsWidget } from "../components/trade/PositionsWidget";
import { BotAgentWidget } from "../components/trade/BotAgentWidget";
import { TradeStrategiesTab } from "../components/trade/TradeStrategiesTab";
import { SolanaDeFiPanel } from "../components/trade/SolanaDeFiPanel";
import { TradeDeskTab } from "../components/trade/TradeDeskTab";
import { TradeJournalTab } from "../components/trade/TradeJournalTab";
import "./TradeWorkspace.css";

const LAYOUTS: { id: TradeLayoutMode; label: string }[] = [
  { id: "1x1", label: "1×1" },
  { id: "1x2", label: "1×2" },
  { id: "2x2", label: "2×2" },
];

type TradeSubTab = "terminal" | "strategies" | "pools" | "desk" | "journal";
type ComposerTab = "manual" | "semi_auto" | "bot";
type SummaryRow = { label: string; value: string; mono?: boolean };

function subTabFromRoute(route: string): TradeSubTab {
  if (route === "trade/strategies") return "strategies";
  if (route === "trade/pools") return "pools";
  if (route === "trade/desk") return "desk";
  if (route === "trade/journal") return "journal";
  return "terminal";
}

function routeForSubTab(tab: TradeSubTab): string {
  if (tab === "strategies") return "trade/strategies";
  if (tab === "pools") return "trade/pools";
  if (tab === "desk") return "trade/desk";
  if (tab === "journal") return "trade/journal";
  return "trade";
}

export function TradeWorkspace() {
  const { t } = useUI();
  const core = useCore();
  const { route, streamClient, agents, navigate, openSettingsModal } =
    useWorkspace();

  const subTab = subTabFromRoute(route);

  const [config, setConfig] = useState<TradeWorkspaceConfig>(() => {
    try {
      return parseTradeWorkspaceConfig(localStorage.getItem(TRADE_STORAGE_KEY));
    } catch {
      return defaultTradeWorkspaceConfig();
    }
  });
  const [showEvents, setShowEvents] = useState(true);
  const [composerTab, setComposerTab] = useState<ComposerTab>("manual");
  const [marketPickerOpen, setMarketPickerOpen] = useState(false);
  const [symbolDraft, setSymbolDraft] = useState("");
  const [enabledExchanges, setEnabledExchanges] = useState<string[] | null>(
    null,
  );
  const [intelEvents, setIntelEvents] = useState<IntelEvent[]>([]);
  const [labScripts, setLabScripts] = useState<LabScript[]>([]);
  const [desk, setDesk] = useState<DeskSnapshot | null>(null);
  const [deskBusy, setDeskBusy] = useState(false);
  const [trade, setTrade] = useState<TradeSnapshot | null>(null);
  const [accounts, setAccounts] = useState<TradeAccountOption[]>([]);
  const [selectedAccountId, setSelectedAccountId] = useState("paper");
  const [initialSolanaMint, setInitialSolanaMint] = useState("");
  const [solanaBalance, setSolanaBalance] =
    useState<WalletBalanceResult | null>(null);
  const [solanaTriggers, setSolanaTriggers] = useState<SolanaTrigger[]>([]);
  const [bots, setBots] = useState<TradeBot[]>([]);
  const [tradeBusy, setTradeBusy] = useState(false);
  const [tradeError, setTradeError] = useState("");
  const [tradeNotice, setTradeNotice] = useState("");
  const [jupiterQuote, setJupiterQuote] =
    useState<JupiterSwapQuoteResponse | null>(null);
  const [passkeyEnabled, setPasskeyEnabled] = useState(false);
  const [solanaWallets, setSolanaWallets] = useState<SolanaWallet[]>([]);
  const [venueAccounts, setVenueAccounts] = useState<VenueAccountPublic[]>([]);
  const [venuePositions, setVenuePositions] = useState<VenuePosition[]>([]);
  const [venueOrders, setVenueOrders] = useState<VenueOpenOrder[]>([]);
  const [prefillPrice, setPrefillPrice] = useState<{
    price: number;
    side?: "buy" | "sell";
    nonce: number;
  } | null>(null);
  const [prefillSide, setPrefillSide] = useState<{
    side: "buy" | "sell";
    nonce: number;
  } | null>(null);
  const [stepUpMode, setStepUpMode] = useState<
    "" | "password_setup" | "step_up"
  >("");
  const [stepUpPassword, setStepUpPassword] = useState("");
  const [stepUpPasswordConfirm, setStepUpPasswordConfirm] = useState("");
  const [stepUpError, setStepUpError] = useState("");
  const [stepUpSummary, setStepUpSummary] = useState<SummaryRow[]>([]);
  const [stepUpTechDetails, setStepUpTechDetails] = useState<SummaryRow[]>([]);
  const pendingStepUpRef = useRef<{
    action: string;
    walletId: string;
    bindingDigest?: string;
    summary?: SummaryRow[];
    technical?: SummaryRow[];
    fn: (stepUpToken?: string) => Promise<void>;
  } | null>(null);

  const marketPickerRef = useRef<HTMLDivElement | null>(null);
  const crosshairBusRef = useRef<CrosshairBus | null>(null);
  if (!crosshairBusRef.current) {
    crosshairBusRef.current = new CrosshairBus();
  }

  useEffect(() => {
    if (!marketPickerOpen) return;
    const onDown = (e: Event) => {
      if (!marketPickerRef.current?.contains(e.target as Node)) {
        setMarketPickerOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setMarketPickerOpen(false);
    };
    document.addEventListener("pointerdown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [marketPickerOpen]);

  const refreshPlugins = useCallback(async () => {
    if (core.mode !== "ready") {
      setEnabledExchanges(null);
      return;
    }
    try {
      const res = await fetchDataPlugins(core);
      const active = (res.plugins ?? [])
        .filter(
          (p) => p.category === "exchanges" && p.enabled && p.dataFeedEnabled,
        )
        .map((p) => p.id);
      setEnabledExchanges(active);
      if (active.length > 0) {
        setConfig((prev) => ({
          ...prev,
          tiles: prev.tiles.map((tile) =>
            active.includes(tile.venue)
              ? tile
              : {
                  ...tile,
                  venue: active[0],
                  symbol: active[0] === "binance" ? "BTCUSDT" : tile.symbol,
                },
          ),
        }));
      }
    } catch {
      setEnabledExchanges([]);
    }
  }, [core.mode, core.request]);

  const refreshDesk = useCallback(async () => {
    if (core.mode !== "ready") return;
    try {
      setDesk(await getDeskState(core));
    } catch {}
  }, [core.mode, core.request]);

  const refreshTrade = useCallback(async () => {
    if (core.mode !== "ready") return;
    try {
      const [snap, accs, bts, trigs] = await Promise.all([
        getTradeState(core),
        getTradeAccounts(core),
        listTradeBots(core),
        listSolanaTriggers(core),
      ]);
      setTrade(snap);
      setAccounts(accs);
      setBots(bts);
      setSolanaTriggers(trigs);
    } catch {}
  }, [core.mode, core.request]);

  // Consume deep-link handoff from #wallets token rows (Trade icon) or #news (Trade <TICKER>).
  useEffect(() => {
    const newsHandoff = consumeTradeNewsHandoff();
    if (newsHandoff) {
      setConfig((prev) => ({
        ...prev,
        tiles: prev.tiles.map((tile) =>
          tile.id === prev.activeTileId
            ? {
                ...tile,
                venue: newsHandoff.venue || tile.venue,
                symbol: newsHandoff.symbol,
              }
            : tile,
        ),
      }));
      if (newsHandoff.side) {
        setPrefillSide({ side: newsHandoff.side, nonce: Date.now() });
      }
      return;
    }
    const handoff = consumeTradeSolanaHandoff();
    if (!handoff) return;
    if (handoff.walletHandle) {
      setSelectedAccountId(handoff.walletHandle);
    }
    if (handoff.mint) {
      setInitialSolanaMint(handoff.mint);
    }
    if (handoff.symbol) {
      setConfig((prev) => ({
        ...prev,
        tiles: prev.tiles.map((tile) =>
          tile.id === prev.activeTileId
            ? {
                ...tile,
                venue: "solana",
                symbol: handoff.symbol || tile.symbol,
              }
            : tile,
        ),
      }));
    }
  }, []);

  // Load live balance when a Solana wallet is selected in #trade.
  useEffect(() => {
    if (core.mode !== "ready") {
      setSolanaBalance(null);
      return;
    }
    if (!selectedAccountId.startsWith("@wallet:")) {
      setSolanaBalance(null);
      return;
    }
    const wid = selectedAccountId.slice("@wallet:".length);
    if (!wid) return;
    let cancelled = false;
    void fetchWalletBalance(core, wid)
      .then((bal) => {
        if (!cancelled) setSolanaBalance(bal);
      })
      .catch(() => {
        if (!cancelled) setSolanaBalance(null);
      });
    return () => {
      cancelled = true;
    };
  }, [core.mode, core.request, selectedAccountId]);

  const selectedVenueAccount = useMemo(() => {
    if (!selectedAccountId.startsWith("venue:")) return null;
    const vid = selectedAccountId.slice("venue:".length);
    return venueAccounts.find((a) => a.id === vid) ?? null;
  }, [selectedAccountId, venueAccounts]);

  const refreshVenueAccountState = useCallback(
    async (acctId: string) => {
      if (core.mode !== "ready" || !acctId) return;
      try {
        const [posRes, ordRes] = await Promise.all([
          fetchVenueAccountPositions(core, acctId),
          fetchVenueAccountOpenOrders(core, acctId),
        ]);
        setVenuePositions(posRes.positions ?? []);
        setVenueOrders(ordRes.orders ?? []);
      } catch {
        setVenuePositions([]);
        setVenueOrders([]);
      }
    },
    [core.mode, core.request],
  );

  // Sync active chart venue and fetch live positions/orders when selecting a connected venue account.
  useEffect(() => {
    if (!selectedVenueAccount) {
      setVenuePositions([]);
      setVenueOrders([]);
      return;
    }
    const v = selectedVenueAccount.venue.toLowerCase();
    setConfig((prev) => ({
      ...prev,
      tiles: prev.tiles.map((tile) =>
        tile.id === prev.activeTileId && tile.venue !== v
          ? { ...tile, venue: v }
          : tile,
      ),
    }));
    void refreshVenueAccountState(selectedVenueAccount.id);
  }, [
    selectedVenueAccount?.id,
    selectedVenueAccount?.venue,
    refreshVenueAccountState,
  ]);

  useEffect(() => {
    void refreshPlugins();
    const onPluginsChanged = () => {
      void refreshPlugins();
      void refreshTrade();
    };
    window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
    return () =>
      window.removeEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
  }, [refreshPlugins, refreshTrade]);

  useEffect(() => {
    if (core.mode !== "ready") {
      setLabScripts([]);
      setDesk(null);
      setTrade(null);
      return;
    }
    let cancelled = false;
    void listLabScripts(core)
      .then((res) => {
        if (!cancelled) setLabScripts(res.scripts ?? []);
      })
      .catch(() => {});
    void listWallets(core)
      .then((res) => {
        if (!cancelled) {
          setPasskeyEnabled(Boolean(res.security?.passkeyEnabled));
          setSolanaWallets(res.wallets ?? []);
        }
      })
      .catch(() => {});
    void listVenueAccounts(core)
      .then((res) => {
        if (!cancelled) setVenueAccounts(res.accounts ?? []);
      })
      .catch(() => {});
    void refreshDesk();
    void refreshTrade();
    void fetchDrawings(core)
      .then((serverDrawings) => {
        if (cancelled) return;
        setConfig((prev) => {
          const grouped: Record<string, ChartDrawing[]> = {};
          const serverIds = new Set<string>();
          for (const d of serverDrawings) {
            serverIds.add(d.id);
            const ovKey = symbolOverlayKey(
              d.venue || "hyperliquid",
              d.symbol || "BTC",
            );
            grouped[ovKey] = [...(grouped[ovKey] ?? []), d].slice(-32);
          }
          const merged: Record<string, ChartDrawing[]> = { ...grouped };
          for (const [k, list] of Object.entries(prev.drawingsBySymbol ?? {})) {
            const localOnly = list.filter(
              (d) => !serverIds.has(d.id) && d.venue === undefined,
            );
            if (localOnly.length > 0) {
              merged[k] = [...localOnly, ...(merged[k] ?? [])].slice(-32);
            }
          }
          return { ...prev, drawingsBySymbol: merged };
        });
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [core.mode, core.request, refreshDesk, refreshTrade]);

  useEffect(() => {
    if (!streamClient || core.mode !== "ready") return;
    let timer: number | undefined;
    const unsub = streamClient.subscribe("desk", () => {
      if (timer !== undefined) window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        timer = undefined;
        void refreshDesk();
        void refreshTrade();
      }, 150);
    });
    return () => {
      if (timer !== undefined) window.clearTimeout(timer);
      unsub();
    };
  }, [streamClient, core.mode, refreshDesk, refreshTrade]);

  useEffect(() => {
    if (core.mode !== "ready" || !showEvents) return;
    let cancelled = false;
    const loadIntel = () => {
      void fetchIntelEvents(core, { limit: 40 })
        .then((res) => {
          if (!cancelled) setIntelEvents(res.events ?? []);
        })
        .catch(() => {});
    };
    loadIntel();
    let timer: number | undefined;
    const unsub = streamClient?.subscribe("intel", (frame) => {
      if (
        frame.event === "event" ||
        frame.event === "sync_complete" ||
        frame.event === "prediction"
      ) {
        if (timer !== undefined) window.clearTimeout(timer);
        timer = window.setTimeout(() => {
          timer = undefined;
          loadIntel();
        }, 400);
      }
    });
    return () => {
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
      unsub?.();
    };
  }, [core.mode, core.request, showEvents, streamClient]);

  useEffect(() => {
    try {
      localStorage.setItem(TRADE_STORAGE_KEY, JSON.stringify(config));
    } catch {}
  }, [config]);

  const visibleCount = layoutTileCount(config.layout);
  const visibleTiles = useMemo(
    () => config.tiles.slice(0, visibleCount),
    [config.tiles, visibleCount],
  );
  const activeTile = useMemo(
    () =>
      visibleTiles.find((item) => item.id === config.activeTileId) ??
      visibleTiles[0],
    [visibleTiles, config.activeTileId],
  );

  function setLayout(layout: TradeLayoutMode) {
    setConfig((prev) => {
      const nextTiles = ensureTilesForLayout(prev.tiles, layout);
      const count = layoutTileCount(layout);
      const activeStillVisible = nextTiles
        .slice(0, count)
        .some((x) => x.id === prev.activeTileId);
      return {
        ...prev,
        layout,
        tiles: nextTiles,
        activeTileId: activeStillVisible ? prev.activeTileId : nextTiles[0].id,
      };
    });
  }

  function updateTile(updated: ChartTileConfig) {
    setConfig((prev) => ({
      ...prev,
      tiles: prev.tiles.map((item) =>
        item.id === updated.id ? updated : item,
      ),
    }));
  }

  function addDrawing(tile: ChartTileConfig, d: ChartDrawing) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const enriched: ChartDrawing = {
      ...d,
      venue: tile.venue,
      symbol: tile.symbol,
      interval: tile.interval,
    };
    setConfig((prev) => {
      const curMap = prev.drawingsBySymbol ?? {};
      const nextList = [...(curMap[ovKey] ?? []), enriched].slice(-32);
      return { ...prev, drawingsBySymbol: { ...curMap, [ovKey]: nextList } };
    });
    if (core.mode === "ready") {
      void saveDrawing(core, enriched).catch(() => {});
    }
  }

  function addPaperOrder(tile: ChartTileConfig, ord: PaperOrderPreview) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    setConfig((prev) => {
      const curMap = prev.paperOrdersBySymbol ?? {};
      const nextList = [...(curMap[ovKey] ?? []), ord].slice(-16);
      return {
        ...prev,
        paperOrdersBySymbol: { ...curMap, [ovKey]: nextList },
      };
    });
  }

  function clearOverlays(tile: ChartTileConfig) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    const existing = config.drawingsBySymbol?.[ovKey] ?? tile.drawings;
    setConfig((prev) => {
      const nextDrawings = { ...(prev.drawingsBySymbol ?? {}) };
      delete nextDrawings[ovKey];
      const nextOrders = { ...(prev.paperOrdersBySymbol ?? {}) };
      delete nextOrders[ovKey];
      return {
        ...prev,
        drawingsBySymbol: nextDrawings,
        paperOrdersBySymbol: nextOrders,
        tiles: prev.tiles.map((item) =>
          item.id === tile.id
            ? { ...item, drawings: [], paperOrders: [] }
            : item,
        ),
      };
    });
    if (core.mode === "ready" && existing.length > 0) {
      void Promise.allSettled(existing.map((d) => deleteDrawing(core, d.id)));
    }
  }

  function loadWatchlistItem(item: WatchlistItem) {
    if (!activeTile) return;
    updateTile({
      ...activeTile,
      venue: item.venue,
      symbol: item.symbol,
      interval:
        (item.interval as ChartTileConfig["interval"]) || activeTile.interval,
      style: (item.style as ChartTileConfig["style"]) || activeTile.style,
    });
  }

  function handlePlotStrategyOnChart(
    venue: string,
    symbol: string,
    interval: string,
    scriptId: string,
  ) {
    setConfig((prev) => ({
      ...prev,
      tiles: prev.tiles.map((tile) =>
        tile.id === prev.activeTileId
          ? {
              ...tile,
              venue,
              symbol,
              interval: interval as Interval,
              scriptId,
            }
          : tile,
      ),
    }));
    navigate("trade");
  }

  const openDeskPositions = useMemo(
    () => (desk?.positions ?? []).filter((p) => p.status === "OPEN"),
    [desk],
  );
  const activeOrdersCount = useMemo(
    () =>
      (trade?.plans ?? []).filter(
        (p) =>
          p.status === "active" ||
          p.status === "pending" ||
          p.status === "queued",
      ).length,
    [trade],
  );

  function isTradeStepUpAuthError(err: unknown): boolean {
    return (
      err instanceof CoreError &&
      (err.code === "wrong_password" ||
        err.code === "step_up_required" ||
        err.code === "owner_password_required" ||
        err.code === "signer_owner_auth_unenrolled")
    );
  }

  async function runTradeWithStepUp(
    action: string,
    walletId: string,
    fn: (stepUpToken?: string) => Promise<void>,
    initialToken?: string,
    bindingDigest?: string,
    summary?: SummaryRow[],
    technical?: SummaryRow[],
  ): Promise<void> {
    try {
      await fn(initialToken || undefined);
    } catch (err) {
      if (
        !initialToken &&
        err instanceof CoreError &&
        (err.code === "owner_password_required" ||
          err.code === "step_up_required")
      ) {
        const effectiveDigest = err.bindingDigest || bindingDigest;
        const mainRows = [...(summary ?? [])];
        const techRows = [...(technical ?? [])];
        if (
          effectiveDigest &&
          !techRows.some((r) => r.label === "Digest" || r.label === "Tx Digest")
        ) {
          techRows.push({
            label: "Tx Digest",
            value: effectiveDigest,
            mono: true,
          });
        }
        pendingStepUpRef.current = {
          action,
          walletId,
          bindingDigest: effectiveDigest,
          summary: mainRows,
          technical: techRows,
          fn,
        };
        setStepUpPassword("");
        setStepUpPasswordConfirm("");
        setStepUpError("");
        setStepUpSummary(mainRows);
        setStepUpTechDetails(techRows);
        setStepUpMode(
          err.code === "owner_password_required" ? "password_setup" : "step_up",
        );
        return;
      }
      throw err;
    }
  }

  async function onSubmitTradeStepUp(e: React.FormEvent) {
    e.preventDefault();
    const pending = pendingStepUpRef.current;
    const pw = stepUpPassword;
    const mode = stepUpMode;
    if (mode === "password_setup" && pw !== stepUpPasswordConfirm) {
      setStepUpError(t("Passwords do not match"));
      return;
    }
    setTradeBusy(true);
    setTradeError("");
    setStepUpError("");
    let authStage = true;
    try {
      if (mode === "password_setup") {
        await setLocalOwnerPassword(core, pw);
      }
      let tok = "";
      if (pending) {
        tok = (
          await requestStepUpToken(
            core,
            pw,
            pending.action,
            pending.walletId,
            pending.bindingDigest ?? "",
          )
        ).stepUpToken;
      }
      authStage = false;
      if (pending) {
        await runTradeWithStepUp(
          pending.action,
          pending.walletId,
          pending.fn,
          tok,
          pending.bindingDigest,
          pending.summary,
          pending.technical,
        );
      }
      pendingStepUpRef.current = null;
      setStepUpMode("");
      setStepUpSummary([]);
      setStepUpTechDetails([]);
      setStepUpError("");
    } catch (err) {
      const msg =
        err instanceof Error ? err.message : t("Authorization failed");
      if (authStage || isTradeStepUpAuthError(err)) {
        setStepUpError(msg);
      } else {
        pendingStepUpRef.current = null;
        setStepUpMode("");
        setStepUpSummary([]);
        setStepUpTechDetails([]);
        setStepUpError("");
        setTradeError(msg);
      }
    } finally {
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setTradeBusy(false);
    }
  }

  async function onSubmitTradePasskeyStepUp() {
    const pending = pendingStepUpRef.current;
    if (!pending) return;
    setTradeBusy(true);
    setTradeError("");
    setStepUpError("");
    let authStage = true;
    try {
      const res = await requestPasskeyStepUpToken(
        core,
        pending.action,
        pending.walletId,
        pending.bindingDigest ?? "",
      );
      authStage = false;
      await runTradeWithStepUp(
        pending.action,
        pending.walletId,
        pending.fn,
        res.stepUpToken,
        pending.bindingDigest,
        pending.summary,
        pending.technical,
      );
      pendingStepUpRef.current = null;
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setStepUpSummary([]);
      setStepUpTechDetails([]);
      setStepUpError("");
      setStepUpMode("");
    } catch (err) {
      const msg =
        err instanceof Error ? err.message : t("Passkey authorization failed");
      if (authStage || isTradeStepUpAuthError(err)) {
        setStepUpError(msg);
      } else {
        pendingStepUpRef.current = null;
        setStepUpMode("");
        setStepUpSummary([]);
        setStepUpTechDetails([]);
        setStepUpError("");
        setTradeError(msg);
      }
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleSubmitTrade(req: TradeOrderRequest) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    const stepTarget = req.accountId?.startsWith("@wallet:")
      ? req.accountId.slice("@wallet:".length)
      : `trade:${req.venue}`;
    const acctLabel =
      selectedVenueAccount?.name ||
      accounts.find((a) => a.id === req.accountId)?.label ||
      req.accountId ||
      t("Paper");
    const orderSummary: SummaryRow[] = [
      { label: t("Account"), value: acctLabel },
      { label: t("Venue"), value: venueDisplayName(req.venue) },
      { label: t("Symbol"), value: req.symbol, mono: true },
      {
        label: t("Order"),
        value: `${t(req.side === "buy" ? "Buy" : "Sell")} ${req.quantity} (${(req.strategy || "market").toUpperCase()})`,
        mono: true,
      },
      ...(req.entryPrice && req.entryPrice > 0
        ? [
            {
              label: t("Entry price"),
              value: String(req.entryPrice),
              mono: true,
            },
          ]
        : []),
    ];
    try {
      await runTradeWithStepUp(
        "execute",
        stepTarget,
        async (stepUp) => {
          await submitTradeOrder(core, req, stepUp);
          await refreshTrade();
          if (selectedVenueAccount) {
            await refreshVenueAccountState(selectedVenueAccount.id);
          }
        },
        undefined,
        undefined,
        orderSummary,
      );
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Trade submission failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleCancelVenueOrder(
    acctId: string,
    orderId: string,
    sym: string,
  ) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await cancelVenueAccountOrder(core, acctId, orderId, sym);
      await refreshVenueAccountState(acctId);
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Cancel failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  function handleOpenNewsEvent(eventId: string) {
    setNewsFocusEvent(eventId);
    navigate(`news?event=${encodeURIComponent(eventId)}`);
  }

  function handleCreateTaskFromEvent(ev: IntelEvent) {
    try {
      sessionStorage.setItem(
        "fased.task.draft.v1",
        JSON.stringify({
          name: `${ev.tickers?.[0] || ev.category.toUpperCase()} Catalyst Watch`,
          goalDomain: "news",
          goalObjective: `React to ${ev.sentiment} ${ev.category} catalyst: ${ev.title.slice(0, 140)}`,
          scheduleKind: "event",
          eventFilter: "world.urgent",
          venue: activeTile?.venue || "hyperliquid",
          symbol: ev.tickers?.[0] || activeTile?.symbol || "BTC",
        }),
      );
    } catch {}
    navigate("tasks");
  }

  async function handleQuoteJupiterSwap(
    req: JupiterSwapQuoteRequest,
  ): Promise<JupiterSwapQuoteResponse | null> {
    if (core.mode !== "ready") return null;
    setTradeError("");
    setTradeNotice("");
    try {
      const res = await quoteTradeJupiterSwap(core, {
        ...req,
        prepareReview: false,
      });
      setJupiterQuote(res);
      return res;
    } catch (err) {
      setJupiterQuote(null);
      throw err;
    }
  }

  async function handleCreateSolanaTrigger(req: CreateSolanaTriggerRequest) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      const submit = async (stepUp?: string) => {
        const created = await createSolanaTrigger(core, req, stepUp);
        setTradeNotice(
          `${t("Trigger armed")}: ${created.kind.toUpperCase()} (${created.inputSymbol} → ${created.outputSymbol})`,
        );
        await refreshTrade();
      };
      if (req.engine === "onchain_jupiter_v1") {
        await runTradeWithStepUp(
          "trigger-order",
          req.walletId,
          submit,
          undefined,
          undefined,
          [
            {
              label: t("Action"),
              value: t("Order"),
            },
          ],
        );
      } else {
        await submit();
      }
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Failed to arm trigger"),
      );
      throw err;
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleToggleSolanaTrigger(
    id: string,
    nextStatus: "active" | "paused",
  ) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await updateSolanaTrigger(core, id, { status: nextStatus });
      await refreshTrade();
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Failed to update trigger"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleCancelSolanaTrigger(id: string) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      const target = solanaTriggers.find((tr) => tr.id === id);
      const submit = async (stepUp?: string) => {
        await cancelSolanaTrigger(core, id, stepUp);
        await refreshTrade();
      };
      if (target?.engine === "onchain_jupiter_v1" && target.walletId) {
        await runTradeWithStepUp(
          "trigger-order",
          target.walletId,
          submit,
          undefined,
          undefined,
          [
            {
              label: t("Action"),
              value: t("Cancel"),
            },
          ],
        );
      } else {
        await submit();
      }
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Cancel failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleDeleteSolanaTrigger(id: string) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await deleteSolanaTrigger(core, id);
      await refreshTrade();
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Delete failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleExecuteJupiterSwap(req: JupiterSwapQuoteRequest) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    setTradeNotice("");
    try {
      const res = await quoteTradeJupiterSwap(core, {
        ...req,
        prepareReview: true,
      });
      setJupiterQuote(res);
      const rev = res.review;
      if (!rev) {
        throw new Error(t("Signer review unavailable for swap"));
      }
      if (!rev.simulationOk) {
        throw new Error(
          rev.simulationError || t("Swap simulation failed; execution blocked"),
        );
      }
      const feeSol = (Number(rev.estimatedFeeLamports || 0) / 1e9).toFixed(6);
      const summary: SummaryRow[] = [
        { label: t("Wallet"), value: res.walletHandle, mono: true },
        {
          label: t("Swap"),
          value: `${res.amountHuman} ${res.inputSymbol} → ${res.outAmountHuman} ${res.outputSymbol}`,
          mono: true,
        },
        {
          label: t("Minimum received"),
          value: `${res.minOutAmountHuman} ${res.outputSymbol} (${(res.slippageBps / 100).toFixed(2)}%)`,
          mono: true,
        },
        {
          label: t("Network fee"),
          value: `${feeSol} SOL`,
          mono: true,
        },
      ];
      const technical: SummaryRow[] = [
        { label: "Input Mint", value: res.inputMint, mono: true },
        { label: "Output Mint", value: res.outputMint, mono: true },
        {
          label: "Estimated fee",
          value: `${rev.estimatedFeeLamports} lamports`,
          mono: true,
        },
        { label: "Tx Digest", value: rev.txDigest, mono: true },
      ];
      if (rev.custody === "hardware_standard") {
        const acct = accounts.find((a) => a.id === res.walletHandle);
        if (!acct?.address) {
          throw new Error(
            t("Hardware wallet address unavailable; refresh accounts first"),
          );
        }
        const signedB64 = await signWalletStandardTransaction({
          unsignedTxBase64: rev.unsignedTxBase64,
          expectedAddress: acct.address,
          cluster: res.cluster,
        });
        const out = await submitHardwareSignedReview(
          core,
          res.walletId,
          rev.id,
          signedB64,
        );
        setTradeNotice(`${t("Swap submitted")} (${out.entry.state})`);
        await refreshTrade();
      } else {
        await runTradeWithStepUp(
          "execute",
          res.walletId,
          async (stepUp) => {
            const out = await executeNativeWalletReview(
              core,
              res.walletId,
              rev.id,
              stepUp,
            );
            setTradeNotice(`${t("Swap submitted")} (${out.entry.state})`);
            await refreshTrade();
          },
          undefined,
          rev.txDigest,
          summary,
          technical,
        );
      }
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Swap failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleCancelTrade(id: string) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await cancelTradeOrder(core, id);
      await refreshTrade();
    } catch (err) {
      setTradeError(err instanceof Error ? err.message : t("Cancel failed"));
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleEvaluateTrades() {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await Promise.all([
        evaluateTradeOrders(core),
        evaluateSolanaTriggers(core).catch(() => null),
      ]);
      await refreshTrade();
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Evaluation failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleToggleKill(active: boolean) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await setGlobalKillSwitch(
        core,
        active,
        active ? "Owner halted trading in #trade" : "Owner resumed trading",
      );
      await Promise.all([refreshTrade(), refreshDesk()]);
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Emergency stop failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleApproveTicket(id: string) {
    if (core.mode !== "ready" || deskBusy) return;
    setDeskBusy(true);
    try {
      await approveDeskTicket(core, id);
      await Promise.all([refreshDesk(), refreshTrade()]);
    } finally {
      setDeskBusy(false);
    }
  }

  async function handleRejectTicket(id: string) {
    if (core.mode !== "ready" || deskBusy) return;
    setDeskBusy(true);
    try {
      await rejectDeskTicket(core, id, "Rejected in Trade");
      await refreshDesk();
    } finally {
      setDeskBusy(false);
    }
  }

  async function handleClosePosition(id: string) {
    if (core.mode !== "ready" || deskBusy) return;
    setDeskBusy(true);
    try {
      await closeDeskPosition(core, id, { reason: "MANUAL_CLOSE" });
      await refreshDesk();
    } finally {
      setDeskBusy(false);
    }
  }

  async function handleCreateBot(req: {
    name: string;
    kind: "fasedscript" | "ai_agent";
    accountId: string;
    venue: string;
    symbol: string;
    interval: string;
    scriptId?: string;
    agentId?: string;
    maxNotionalUsd: number;
  }) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    setTradeError("");
    try {
      await createTradeBot(core, req);
      await refreshTrade();
    } catch (err) {
      setTradeError(
        err instanceof Error ? err.message : t("Create bot failed"),
      );
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleBotAction(
    id: string,
    action: "start" | "pause" | "stop",
  ) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    try {
      await setTradeBotStatus(core, id, action);
      await refreshTrade();
    } finally {
      setTradeBusy(false);
    }
  }

  async function handleDeleteBot(id: string) {
    if (core.mode !== "ready" || tradeBusy) return;
    setTradeBusy(true);
    try {
      await deleteTradeBot(core, id);
      await refreshTrade();
    } finally {
      setTradeBusy(false);
    }
  }

  const isFixtureDemo = Boolean(agents.view?.aiFixtureAvailable);
  const feedsChecking =
    core.mode === "ready" &&
    !isFixtureDemo &&
    (enabledExchanges === null ||
      (enabledExchanges.length === 0 && !agents.view));
  const isZeroState =
    core.mode === "ready" &&
    !isFixtureDemo &&
    Boolean(agents.view) &&
    enabledExchanges?.length === 0;
  const venueChoices =
    enabledExchanges && enabledExchanges.length > 0
      ? enabledExchanges
      : ["hyperliquid", "binance", "kraken", "solana"];
  const hasLiveAccount = accounts.some((a) => a.executionMode === "live");

  return (
    <section className="wt wt-pane-shell trd-shell" aria-label={t("Trade")}>
      <header className="trd-subbar">
        <div className="trd-subbar-left">
          <div className="trd-title-cluster">
            <h1>{t("Trade")}</h1>
            <span
              className={`trd-mode-pill ${hasLiveAccount ? "is-live" : ""}`}
            >
              <i aria-hidden="true" />
              <span>{t(hasLiveAccount ? "Live" : "Paper")}</span>
            </span>
          </div>

          <div
            className="wt-tabs-underline trd-nav-tabs"
            role="tablist"
            aria-label={t("Trade views")}
          >
            {(
              [
                {
                  id: "terminal",
                  label: "Terminal",
                  testId: "trade-tab-terminal",
                },
                {
                  id: "strategies",
                  label: "Strategies",
                  testId: "lab-tab-scripts",
                },
                {
                  id: "pools",
                  label: "Pools",
                  testId: "trade-tab-pools",
                },
                {
                  id: "desk",
                  label: "Paper Desk",
                  testId: "lab-tab-desk",
                },
                {
                  id: "journal",
                  label: "Journal",
                  testId: "lab-tab-journal",
                },
              ] as const
            ).map((item) => (
              <button
                key={item.id}
                type="button"
                role="tab"
                data-testid={item.testId}
                aria-selected={subTab === item.id}
                className={subTab === item.id ? "is-selected" : ""}
                onClick={() => navigate(routeForSubTab(item.id))}
              >
                {t(item.label)}
              </button>
            ))}
          </div>
        </div>

        <div className="trd-subbar-right">
          {subTab === "terminal" && (
            <>
              <div
                className="trd-layout-seg"
                role="group"
                aria-label={t("Grid layout")}
              >
                {LAYOUTS.map((item) => (
                  <button
                    key={item.id}
                    type="button"
                    className={config.layout === item.id ? "is-selected" : ""}
                    aria-pressed={config.layout === item.id}
                    onClick={() => setLayout(item.id)}
                  >
                    {item.label}
                  </button>
                ))}
              </div>

              <button
                type="button"
                className={`icon-button ${config.syncCrosshair ? "is-selected" : ""}`}
                aria-label={t("Sync crosshairs")}
                aria-pressed={config.syncCrosshair}
                title={t("Sync crosshairs")}
                onClick={() =>
                  setConfig((prev) => ({
                    ...prev,
                    syncCrosshair: !prev.syncCrosshair,
                  }))
                }
              >
                <Crosshair size={14} aria-hidden="true" />
              </button>

              <button
                type="button"
                className={`icon-button ${showEvents ? "is-selected" : ""}`}
                aria-label={t("Events")}
                aria-pressed={showEvents}
                title={t("Events")}
                onClick={() => setShowEvents((v) => !v)}
              >
                <Newspaper size={14} aria-hidden="true" />
              </button>
            </>
          )}

          <button
            type="button"
            className="icon-button"
            aria-label={t("Data & Feeds")}
            title={t("Data & Feeds")}
            onClick={() => openSettingsModal("data")}
          >
            <Settings size={14} aria-hidden="true" />
          </button>

          {trade?.killSwitchActive ? (
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={tradeBusy}
              onClick={() => void handleToggleKill(false)}
            >
              <Shield size={13} aria-hidden="true" />
              <span>{t("Resume trading")}</span>
            </button>
          ) : (
            <button
              type="button"
              className="trade-mini-btn trade-danger-btn"
              disabled={tradeBusy || core.mode !== "ready"}
              onClick={() => void handleToggleKill(true)}
            >
              <Shield size={13} aria-hidden="true" />
              <span>{t("Emergency stop")}</span>
            </button>
          )}
        </div>
      </header>

      {trade?.killSwitchActive && (
        <div className="trd-halt-banner" role="status">
          <span>{t("Trading paused by emergency stop")}</span>
          <button
            type="button"
            className="wt-btn-rose-sm"
            disabled={tradeBusy}
            onClick={() => void handleToggleKill(false)}
          >
            {t("Resume trading")}
          </button>
        </div>
      )}

      {subTab === "terminal" && (
        <div className="trd-grid">
          <aside className="trd-rail">
            {activeTile && (
              <div className="trd-rail-card">
                <div className="trade-tile-menu-anchor" ref={marketPickerRef}>
                  <button
                    type="button"
                    className="wt-market-trigger"
                    aria-expanded={marketPickerOpen}
                    onClick={() => {
                      setSymbolDraft(activeTile.symbol);
                      setMarketPickerOpen((o) => !o);
                    }}
                  >
                    <span className="wt-dot-ok" aria-hidden="true" />
                    <strong>{activeTile.symbol}</strong>
                    <span className="wt-venue-tag">
                      {venueDisplayName(activeTile.venue)}
                    </span>
                    <ChevronDown size={13} aria-hidden="true" />
                  </button>
                  {marketPickerOpen && (
                    <form
                      className="trade-tile-popover trd-market-popover"
                      onSubmit={(e) => {
                        e.preventDefault();
                        const clean = symbolDraft.trim().toUpperCase();
                        if (clean) {
                          updateTile({ ...activeTile, symbol: clean });
                        }
                        setMarketPickerOpen(false);
                      }}
                    >
                      <div
                        className="trd-chip-row"
                        role="group"
                        aria-label={t("Venue")}
                      >
                        {venueChoices.map((v) => (
                          <button
                            key={v}
                            type="button"
                            className={`trd-chip ${activeTile.venue === v ? "is-selected" : ""}`}
                            onClick={() =>
                              updateTile({ ...activeTile, venue: v })
                            }
                          >
                            {venueDisplayName(v)}
                          </button>
                        ))}
                      </div>
                      <input
                        aria-label={t("Symbol")}
                        value={symbolDraft}
                        onChange={(e) => setSymbolDraft(e.target.value)}
                        autoFocus
                      />
                      <button type="submit" className="wt-btn-rose-sm">
                        {t("Open")}
                      </button>
                    </form>
                  )}
                </div>

                <div className="trd-account-kpis">
                  <div className="trd-account-row">
                    <span>{t("Equity")}</span>
                    <strong className="mono">
                      {selectedVenueAccount
                        ? formatCurrencyUSD(
                            selectedVenueAccount.accountValueUsd || 0,
                          )
                        : desk
                          ? formatCurrencyUSD(desk.account.equityUsd)
                          : "—"}
                    </strong>
                  </div>
                  <div className="trd-account-row">
                    <span>{t("Open positions")}</span>
                    <strong className="mono">
                      {selectedVenueAccount
                        ? venuePositions.length
                        : openDeskPositions.length}
                    </strong>
                  </div>
                  <div className="trd-account-row">
                    <span>{t("Orders")}</span>
                    <strong className="mono">
                      {selectedVenueAccount
                        ? venueOrders.length + activeOrdersCount
                        : activeOrdersCount}
                    </strong>
                  </div>
                </div>
              </div>
            )}

            <div className="trd-rail-card trd-watchlist-wrap">
              <WatchlistPanel
                activeVenue={activeTile?.venue ?? "hyperliquid"}
                activeSymbol={activeTile?.symbol ?? "BTC"}
                enabledVenues={enabledExchanges ?? undefined}
                onSelectItem={loadWatchlistItem}
              />
            </div>
          </aside>

          <div className="trd-center">
            {isZeroState ? (
              <div className="trd-zero-state" data-testid="trade-zero-feeds">
                <CandlestickChart size={28} aria-hidden="true" />
                <h2>{t("No market data feeds enabled")}</h2>
                <button
                  type="button"
                  className="wt-btn-rose trd-zero-cta"
                  onClick={() => openSettingsModal("data")}
                >
                  {t("Enable Data Feeds in Settings")}
                </button>
              </div>
            ) : feedsChecking ? (
              <div className="trd-zero-state">
                <span className="subtle">{t("Loading")}</span>
              </div>
            ) : (
              <div
                className={`trade-grid layout-${config.layout}`}
                data-testid="trade-chart-grid"
              >
                {visibleTiles.map((tile) => {
                  const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
                  const tileDrawings =
                    config.drawingsBySymbol?.[ovKey] ?? tile.drawings;
                  const tileOrders =
                    config.paperOrdersBySymbol?.[ovKey] ?? tile.paperOrders;
                  return (
                    <ChartTile
                      key={tile.id}
                      tile={tile}
                      active={tile.id === activeTile?.id}
                      enabledVenues={enabledExchanges ?? undefined}
                      drawings={tileDrawings}
                      paperOrders={tileOrders}
                      streamClient={streamClient}
                      crosshairBus={crosshairBusRef.current ?? undefined}
                      syncCrosshair={config.syncCrosshair}
                      labScripts={labScripts}
                      deskPositions={openDeskPositions}
                      tradePlans={trade?.plans ?? []}
                      intelEvents={intelEvents}
                      showEvents={showEvents}
                      onSelect={() =>
                        setConfig((prev) =>
                          prev.activeTileId === tile.id
                            ? prev
                            : { ...prev, activeTileId: tile.id },
                        )
                      }
                      onChangeTile={updateTile}
                      onAddDrawing={(d) => addDrawing(tile, d)}
                      onAddPaperOrder={(o) => addPaperOrder(tile, o)}
                      onClearOverlays={() => clearOverlays(tile)}
                      onOpenNewsEvent={handleOpenNewsEvent}
                      onCreateTaskFromEvent={handleCreateTaskFromEvent}
                    />
                  );
                })}
              </div>
            )}

            <div className="trd-dock-card">
              <PositionsWidget
                venue={activeTile?.venue}
                symbol={activeTile?.symbol}
                interval={activeTile?.interval}
                trade={trade}
                desk={desk}
                bots={bots}
                solanaTriggers={solanaTriggers}
                solanaBalance={solanaBalance}
                selectedVenueAccount={selectedVenueAccount}
                venuePositions={venuePositions}
                venueOrders={venueOrders}
                orderflowTab={config.orderflowTab}
                streamClient={streamClient}
                crosshairBus={crosshairBusRef.current ?? undefined}
                syncCrosshair={config.syncCrosshair}
                tradeBusy={tradeBusy}
                deskBusy={deskBusy}
                onChangeOrderflowTab={(nextTab: OrderflowTab) =>
                  setConfig((prev) => ({ ...prev, orderflowTab: nextTab }))
                }
                onEvaluateTrades={() => void handleEvaluateTrades()}
                onCancelTrade={(plId) => void handleCancelTrade(plId)}
                onCancelVenueOrder={(acctId, ordId, sym) =>
                  void handleCancelVenueOrder(acctId, ordId, sym)
                }
                onPickPrice={(price, side) => {
                  setComposerTab("manual");
                  setPrefillPrice({ price, side, nonce: Date.now() });
                }}
                onToggleSolanaTrigger={(id, st) =>
                  void handleToggleSolanaTrigger(id, st)
                }
                onCancelSolanaTrigger={(id) =>
                  void handleCancelSolanaTrigger(id)
                }
                onDeleteSolanaTrigger={(id) =>
                  void handleDeleteSolanaTrigger(id)
                }
                onApproveTicket={(tkId) => void handleApproveTicket(tkId)}
                onRejectTicket={(tkId) => void handleRejectTicket(tkId)}
                onClosePosition={(posId) => void handleClosePosition(posId)}
                onBotAction={(bId, act) => void handleBotAction(bId, act)}
                onDeleteBot={(bId) => void handleDeleteBot(bId)}
                onOpenBotComposer={() => setComposerTab("bot")}
                onOpenStrategies={() => navigate("trade/strategies")}
              />
            </div>
          </div>

          <aside className="trd-composer">
            {activeTile && (
              <div className="trd-composer-shell">
                <div className="trd-composer-tabs">
                  <div
                    className="wt-tabs-underline trd-tabs-flush"
                    role="tablist"
                  >
                    {(
                      [
                        { id: "manual", label: "Manual" },
                        { id: "semi_auto", label: "Semi-Auto" },
                        { id: "bot", label: "Bot" },
                      ] as const
                    ).map((tab) => (
                      <button
                        key={tab.id}
                        type="button"
                        role="tab"
                        aria-selected={composerTab === tab.id}
                        className={composerTab === tab.id ? "is-selected" : ""}
                        onClick={() => setComposerTab(tab.id)}
                      >
                        {t(tab.label)}
                      </button>
                    ))}
                  </div>
                </div>

                {composerTab === "bot" ? (
                  <BotAgentWidget
                    venue={activeTile.venue}
                    symbol={activeTile.symbol}
                    interval={activeTile.interval}
                    scripts={labScripts}
                    bots={bots}
                    accounts={accounts}
                    agentProfiles={(agents.view?.profiles ?? []).map((p) => ({
                      id: p.id,
                      name: p.name,
                    }))}
                    busy={tradeBusy}
                    compactComposer={true}
                    onCreateBot={(req) => void handleCreateBot(req)}
                  />
                ) : (
                  <OrderExecutionWidget
                    venue={activeTile.venue}
                    symbol={activeTile.symbol}
                    interval={activeTile.interval}
                    trade={trade}
                    accounts={accounts}
                    selectedAccountId={selectedAccountId}
                    selectedVenueAccount={selectedVenueAccount}
                    solanaBalance={solanaBalance}
                    initialSolanaMint={initialSolanaMint}
                    prefillPrice={prefillPrice}
                    prefillSide={prefillSide}
                    onAccountChange={(nextId) => setSelectedAccountId(nextId)}
                    onManageWallets={() => navigate("wallets/overview")}
                    busy={tradeBusy}
                    error={tradeError}
                    notice={tradeNotice}
                    initialMode={composerTab}
                    jupiterQuote={jupiterQuote}
                    onClearJupiterQuote={() => setJupiterQuote(null)}
                    onSubmitTrade={(req) => void handleSubmitTrade(req)}
                    onQuoteJupiterSwap={(req) => handleQuoteJupiterSwap(req)}
                    onExecuteJupiterSwap={(req) =>
                      void handleExecuteJupiterSwap(req)
                    }
                    onCreateSolanaTrigger={(req) =>
                      handleCreateSolanaTrigger(req)
                    }
                  />
                )}
              </div>
            )}
          </aside>
        </div>
      )}

      {subTab === "strategies" && (
        <TradeStrategiesTab
          defaultVenue={activeTile?.venue ?? "hyperliquid"}
          defaultSymbol={activeTile?.symbol ?? "BTC"}
          defaultInterval={activeTile?.interval ?? "1h"}
          onScriptsChanged={setLabScripts}
          onPlotOnChart={handlePlotStrategyOnChart}
          onOpenTasksTrigger={() => navigate("tasks")}
        />
      )}

      {subTab === "desk" && (
        <TradeDeskTab
          defaultVenue={activeTile?.venue ?? "hyperliquid"}
          defaultSymbol={activeTile?.symbol ?? "BTC"}
          defaultInterval={activeTile?.interval ?? "1h"}
          scripts={labScripts}
          onDeskChanged={setDesk}
        />
      )}

      {subTab === "pools" && (
        <SolanaDeFiPanel
          core={core}
          wallets={solanaWallets}
          t={t}
          onSwapToken={(mint, symbol) => {
            const firstNative = solanaWallets.find(
              (w) => w.custody === "native_signer",
            );
            if (firstNative) {
              setTradeSolanaHandoff({
                walletId: firstNative.id,
                walletHandle: firstNative.handle,
                mint,
                symbol,
              });
            }
            navigate("trade");
          }}
          onOpenTasks={(draft) => {
            if (draft) {
              try {
                sessionStorage.setItem(
                  "fased.task.draft.v1",
                  JSON.stringify({
                    name: draft.title,
                    goalDomain: "trading",
                    goalObjective: draft.description,
                    scheduleKind: draft.cron ? "cron" : "interval",
                    cronExpr: draft.cron || undefined,
                    walletHandle: draft.walletHandle || undefined,
                    venue: "solana",
                    symbol: draft.symbol || undefined,
                  }),
                );
              } catch {}
            }
            navigate("tasks");
          }}
        />
      )}

      {subTab === "journal" && (
        <TradeJournalTab defaultSymbol={activeTile?.symbol ?? "BTC"} />
      )}

      {stepUpMode !== "" && (
        <Dialog
          title={t(
            stepUpMode === "password_setup"
              ? "Set Owner Password"
              : "Authorization",
          )}
          onClose={() => {
            pendingStepUpRef.current = null;
            setStepUpPassword("");
            setStepUpPasswordConfirm("");
            setStepUpSummary([]);
            setStepUpTechDetails([]);
            setStepUpError("");
            setStepUpMode("");
          }}
        >
          <form className="wt-form-stack" onSubmit={onSubmitTradeStepUp}>
            {stepUpSummary.length > 0 && (
              <div className="wt-review-box">
                {stepUpSummary.map((row) => (
                  <div key={row.label} className="wt-review-kv">
                    <span>{row.label}</span>
                    {row.mono ? (
                      <code className="trd-break-all">{row.value}</code>
                    ) : (
                      <strong>{row.value}</strong>
                    )}
                  </div>
                ))}
              </div>
            )}
            {stepUpTechDetails.length > 0 && (
              <details className="trd-tech-details">
                <summary>{t("Technical details")}</summary>
                <div className="wt-review-box">
                  {stepUpTechDetails.map((row) => (
                    <div key={row.label} className="wt-review-kv">
                      <span>{row.label}</span>
                      <code className="trd-break-all">{row.value}</code>
                    </div>
                  ))}
                </div>
              </details>
            )}
            {stepUpError && (
              <div className="wt-notice-err" role="alert">
                {stepUpError}
              </div>
            )}
            <label className="wt-field">
              <span>
                {t(
                  stepUpMode === "password_setup"
                    ? "Set Owner Password"
                    : "Confirm Owner Password",
                )}
              </span>
              <input
                type="password"
                minLength={6}
                autoFocus
                autoComplete={
                  stepUpMode === "password_setup"
                    ? "new-password"
                    : "current-password"
                }
                value={stepUpPassword}
                onChange={(e) => {
                  setStepUpPassword(e.target.value);
                  if (stepUpError) setStepUpError("");
                }}
                required
              />
            </label>
            {stepUpMode === "password_setup" && (
              <label className="wt-field">
                <span>{t("Confirm Owner Password")}</span>
                <input
                  type="password"
                  minLength={6}
                  autoComplete="new-password"
                  value={stepUpPasswordConfirm}
                  onChange={(e) => {
                    setStepUpPasswordConfirm(e.target.value);
                    if (stepUpError) setStepUpError("");
                  }}
                  required
                />
              </label>
            )}
            <button type="submit" className="wt-btn-rose" disabled={tradeBusy}>
              {t(
                stepUpMode === "password_setup" ? "Save" : "Approve & Execute",
              )}
            </button>
            {stepUpMode === "step_up" &&
              passkeyEnabled &&
              isWebAuthnAvailable() && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={tradeBusy}
                  onClick={() => void onSubmitTradePasskeyStepUp()}
                >
                  {t("Confirm with Passkey")}
                </button>
              )}
          </form>
        </Dialog>
      )}
    </section>
  );
}
