import { saveTaskDraft } from "../../tasks";
import type { NewsSession } from "./useNewsSession";
import type { NewsFeed } from "./useNewsFeed";
import type { NewsFilters } from "./useNewsFilters";
import {
  startCoreMarketFeeds,
  type EconomicCalendarEvent,
} from "../../market-data";
import {
  buildIntelChatPrompt,
  setTradeNewsHandoff,
  syncIntelSources,
  toggleIntelPack,
  translateIntelItem,
  triageIntelStory,
  type IntelEvent,
} from "../../news";
import {
  buildNewsEventWorkflowGraph,
  buildStrategyWorkflowGraph,
} from "../../components/trade/strategy-workflow-templates";
import { searchPolymarketMarkets } from "../../predictions";
export function useNewsActions(
  session: NewsSession,
  feed: NewsFeed,
  newsFilters: NewsFilters,
) {
  function openTickerChart(symbol: string, sentiment?: string, venue?: string) {
    setTradeNewsHandoff({
      venue,
      symbol,
      side:
        sentiment === "bullish"
          ? "buy"
          : sentiment === "bearish"
            ? "sell"
            : undefined,
    });
    session.navigate("trade");
  }

  function askAgent(ev: IntelEvent) {
    const profileId = session.agents.profileId || "trading-analyst";
    session.launchChatPrompt({
      profileId,
      title: ev.title,
      prompt: buildIntelChatPrompt(ev),
    });
  }

  async function handleAnalyzeStoryId(storyId: string) {
    if (!storyId || session.analyzingStory || session.reqCore.mode !== "ready")
      return;
    session.setAnalyzingStory(true);
    session.setError("");
    try {
      const analysis = await triageIntelStory(session.reqCore, storyId, false);
      if (!session.mountedRef.current) return;
      session.setAnalysesByStory((prev) => ({
        ...prev,
        [storyId]: analysis,
      }));
    } catch (err) {
      if (!session.mountedRef.current) return;
      session.setError(
        err instanceof Error ? err.message : session.t("Story analysis failed"),
      );
    } finally {
      if (session.mountedRef.current) session.setAnalyzingStory(false);
    }
  }

  async function handleTranslateEvent(ev: IntelEvent) {
    if (
      !ev?.id ||
      session.translatingEventId ||
      session.reqCore.mode !== "ready"
    )
      return;
    const targetLang = session.effectiveTranslateLang || "en";
    session.setTranslatingEventId(ev.id);
    session.setError("");
    try {
      const tr = await translateIntelItem(session.reqCore, {
        id: ev.id,
        storyId: ev.storyId,
        targetLang,
      });
      if (!session.mountedRef.current) return;
      session.setMapSummary((prev) => {
        if (!prev) return prev;
        return {
          ...prev,
          events: prev.events.map((item) =>
            item.id === ev.id || (ev.storyId && item.storyId === ev.storyId)
              ? {
                  ...item,
                  translatedLang: tr.targetLang,
                  translatedTitle: tr.title,
                  translatedSummary: tr.summary || item.translatedSummary,
                }
              : item,
          ),
        };
      });
    } catch (err) {
      if (!session.mountedRef.current) return;
      session.setError(
        err instanceof Error ? err.message : session.t("Translation failed"),
      );
    } finally {
      if (session.mountedRef.current) session.setTranslatingEventId("");
    }
  }

  function createAlertFromEvent(ev: IntelEvent) {
    try {
      const topMarket =
        newsFilters.selectedEvent?.id === ev.id
          ? (session.matchedMarkets[0] ?? null)
          : null;
      const workflowGraph = buildNewsEventWorkflowGraph(ev, topMarket);
      saveTaskDraft({
        name: `${ev.tickers?.[0] || ev.category.toUpperCase()} Catalyst Watch`,
        goalDomain: "news",
        goalObjective: `Monitor & react to ${ev.sentiment} ${ev.category} catalyst: ${ev.title.slice(0, 140)}`,
        scheduleKind: "event",
        eventFilter: ev.lane === "fast" ? "news.fast" : "world.urgent",
        symbol: ev.tickers?.[0] || "",
        workflowGraph,
      });
    } catch {}
    session.navigate("tasks");
  }

  function createMacroBlackoutTask(calEv?: EconomicCalendarEvent) {
    try {
      const workflowGraph = buildStrategyWorkflowGraph(
        "wf-news-macro-blackout-sizer",
        { venue: "hyperliquid", symbol: "BTC" },
      );
      saveTaskDraft({
        name: calEv
          ? `Macro Blackout: ${calEv.shortLabel || calEv.title}`
          : "Macro Blackout Regime Sizer",
        goalDomain: "news",
        goalObjective: calEv
          ? `Tighten stops and scale down exposure around ${calEv.title} (${calEv.country || "MACRO"})`
          : "Tighten stops and scale down exposure around high-impact CPI/FOMC macro releases",
        scheduleKind: "event",
        eventFilter: "world.urgent",
        macroBlackoutMin: 30,
        workflowGraph,
      });
    } catch {}
    session.navigate("tasks");
  }

  async function handleEnableStarterDesk() {
    if (session.busy || session.reqCore.mode !== "ready") return;
    session.setBusy(true);
    session.setError("");
    try {
      await startCoreMarketFeeds(session.reqCore, { scope: "news" }).catch(
        () => {},
      );
      for (const packId of [
        "core-macro",
        "crypto-fast-lane",
        "prediction-odds",
        "telegram-breaking",
      ]) {
        await toggleIntelPack(session.reqCore, packId, true);
      }
      await syncIntelSources(session.reqCore);
      if (!session.mountedRef.current) return;
      await feed.loadAll();
    } catch (err) {
      if (!session.mountedRef.current) return;
      session.setError(
        err instanceof Error
          ? err.message
          : session.t("Failed to enable starter desk"),
      );
    } finally {
      if (session.mountedRef.current) session.setBusy(false);
    }
  }

  async function handleSync() {
    if (session.busy || session.reqCore.mode !== "ready") return;
    session.setBusy(true);
    session.setError("");
    try {
      await syncIntelSources(session.reqCore);
      if (!session.mountedRef.current) return;
      await feed.loadAll();
    } catch (err) {
      if (!session.mountedRef.current) return;
      session.setError(
        err instanceof Error ? err.message : session.t("Sync failed"),
      );
    } finally {
      if (session.mountedRef.current) {
        session.setBusy(false);
      }
    }
  }

  function toggleCluster(id: string, term: string) {
    if (session.activeCluster === id) {
      session.setActiveCluster("");
      session.setQuery("");
    } else {
      session.setActiveCluster(id);
      session.setQuery(term);
    }
  }

  async function handlePolySearchSubmit(e?: React.FormEvent) {
    if (e) e.preventDefault();
    const q = session.polySearchQuery.trim();
    if (!q) {
      session.setPolySearchResults(null);
      return;
    }
    session.setPolySearching(true);
    try {
      const res = await searchPolymarketMarkets(session.core, q, 24);
      session.setPolySearchResults(res.markets ?? []);
    } catch (err) {
      session.setError(err instanceof Error ? err.message : String(err));
    } finally {
      session.setPolySearching(false);
    }
  }

  return {
    openTickerChart,
    askAgent,
    handleAnalyzeStoryId,
    handleTranslateEvent,
    createAlertFromEvent,
    createMacroBlackoutTask,
    handleEnableStarterDesk,
    handleSync,
    toggleCluster,
    handlePolySearchSubmit,
  };
}
export type NewsActions = ReturnType<typeof useNewsActions>;
