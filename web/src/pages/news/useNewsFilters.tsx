import type { NewsSession } from "./useNewsSession";
import type { NewsFeed } from "./useNewsFeed";
import { useEffect, useMemo, useState } from "react";

import {
  fetchMatchedMarkets,
  isEnglishHeadline,
  type IntelEvent,
} from "../../news";
import { type DeskPreset } from "../../components/news/NewsFilterRail";
import { readPortfolioTickers } from "./view";
export function useNewsFilters(session: NewsSession, feed: NewsFeed) {
  const portfolioTickers = useMemo(() => readPortfolioTickers(), []);

  function sentimentText(sentiment: string): string {
    if (sentiment === "bullish") return session.t("Bullish");
    if (sentiment === "bearish") return session.t("Bearish");
    return session.t("Neutral");
  }

  function sentimentTone(sentiment: string): string {
    if (sentiment === "bullish") return "is-bull";
    if (sentiment === "bearish") return "is-bear";
    return "is-neutral";
  }

  function handleSelectDeskPreset(preset: DeskPreset) {
    session.setDeskPreset(preset);
    session.setActiveCluster("");
    switch (preset) {
      case "all":
        session.setCategories([]);
        session.setCatalyst("");
        break;
      case "portfolio":
        session.setCategories([]);
        session.setCatalyst("");
        break;
      case "macro":
        session.setCategories(["macro", "policy"]);
        session.setCatalyst("");
        break;
      case "crypto":
        session.setCategories(["crypto"]);
        session.setCatalyst("");
        break;
      case "geo":
        session.setCategories(["geopolitics", "conflict", "energy"]);
        session.setCatalyst("");
        break;
      case "exploits":
        session.setCategories([]);
        session.setCatalyst("exploit");
        break;
    }
  }

  function handleToggleCategory(catId: string) {
    session.setDeskPreset("all");
    if (!catId) {
      session.setCategories([]);
      return;
    }
    session.setCategories((prev) =>
      prev.includes(catId) ? prev.filter((c) => c !== catId) : [...prev, catId],
    );
  }

  const filteredEvents = useMemo(() => {
    const qLower = session.query.trim().toLowerCase();
    const filtered = feed.rawEvents.filter((ev) => {
      if (
        session.categories.length > 0 &&
        !session.categories.includes(ev.category)
      ) {
        return false;
      }
      if (session.catalyst && ev.catalyst !== session.catalyst) return false;
      if (session.excludeNoise && (ev.isOpinion || ev.isHistorical))
        return false;
      if (
        session.langFilter === "en" &&
        !isEnglishHeadline(ev.title, ev.summary)
      ) {
        return false;
      }
      if (session.deskPreset === "portfolio") {
        const hasPortfolioTicker = (ev.tickers ?? []).some((tk) =>
          portfolioTickers.has(tk.toUpperCase()),
        );
        if (!hasPortfolioTicker && ev.category !== "macro") return false;
      }
      if (session.region && ev.region !== session.region) return false;
      if (qLower) {
        const hay =
          `${ev.title} ${ev.summary ?? ""} ${ev.sourceName} ${ev.catalyst ?? ""} ${(ev.tickers ?? []).join(" ")}`.toLowerCase();
        if (!hay.includes(qLower)) return false;
      }
      return true;
    });
    return [...filtered].sort((a, b) => {
      if (session.sortMode === "priority") {
        const impA = a.importance ?? Math.round(a.urgency * 100);
        const impB = b.importance ?? Math.round(b.urgency * 100);
        if (impB !== impA) return impB - impA;
        if (b.urgency !== a.urgency) return b.urgency - a.urgency;
        return b.publishedAt - a.publishedAt;
      }
      if (b.publishedAt !== a.publishedAt) return b.publishedAt - a.publishedAt;
      return b.urgency - a.urgency;
    });
  }, [
    feed.rawEvents,
    session.categories,
    session.catalyst,
    session.excludeNoise,
    session.langFilter,
    session.deskPreset,
    portfolioTickers,
    session.region,
    session.query,
    session.sortMode,
  ]);

  const shownRows = filteredEvents;

  // Auto-select first visible headline so the right reader pane never jumps vertically.
  const selectedEvent = useMemo<IntelEvent | null>(() => {
    if (shownRows.length === 0) return null;
    if (session.selectedId) {
      const match = shownRows.find(
        (ev) =>
          ev.id === session.selectedId || ev.storyId === session.selectedId,
      );
      if (match) return match;
    }
    return shownRows[0] ?? null;
  }, [shownRows, session.selectedId]);

  const selectedAnalysis = selectedEvent?.storyId
    ? (session.analysesByStory[selectedEvent.storyId] ?? null)
    : null;

  useEffect(() => {
    if (
      session.reqCore.mode !== "ready" ||
      !selectedEvent ||
      (session.wireTab !== "terminal" && session.wireTab !== "wire")
    ) {
      session.setMatchedMarkets([]);
      session.setMatchingMarkets(false);
      return;
    }
    const epoch = ++session.matchReqRef.current;
    session.setMatchingMarkets(true);
    const timer = window.setTimeout(() => {
      void fetchMatchedMarkets(session.reqCore, {
        storyId: selectedEvent.storyId,
        title: selectedEvent.title,
        summary: selectedEvent.summary,
        tickers: selectedEvent.tickers,
        category: selectedEvent.category,
        limit: 2,
        live: true,
      })
        .then((res) => {
          if (
            !session.mountedRef.current ||
            epoch !== session.matchReqRef.current
          )
            return;
          session.setMatchedMarkets(res.markets ?? []);
        })
        .catch(() => {
          if (
            !session.mountedRef.current ||
            epoch !== session.matchReqRef.current
          )
            return;
          session.setMatchedMarkets([]);
        })
        .finally(() => {
          if (
            session.mountedRef.current &&
            epoch === session.matchReqRef.current
          ) {
            session.setMatchingMarkets(false);
          }
        });
    }, 120);
    return () => window.clearTimeout(timer);
  }, [session.reqCore, selectedEvent, session.wireTab]);

  const sentimentPulse = useMemo(() => {
    let bullish = 0;
    let bearish = 0;
    let neutral = 0;
    for (const ev of filteredEvents) {
      if (ev.sentiment === "bullish") bullish += 1;
      else if (ev.sentiment === "bearish") bearish += 1;
      else neutral += 1;
    }
    const total = Math.max(1, filteredEvents.length);
    return {
      bullish,
      neutral,
      bearish,
      bullPct: Math.round((bullish / total) * 100),
      neutPct: Math.round((neutral / total) * 100),
      bearPct: Math.round((bearish / total) * 100),
    };
  }, [filteredEvents]);

  // Seed & stream live Hyperliquid + Lighter + Binance mids into shared livePriceStore so
  // #news Watchlist, Heatmap, Matrix & Screener tick in real time in sync with #trade,
  // re-subscribing immediately when core market feeds are activated in #news, #trade, or #data.
  const [midsSyncNonce, setMidsSyncNonce] = useState(0);

  return {
    sentimentText,
    sentimentTone,
    handleSelectDeskPreset,
    handleToggleCategory,
    filteredEvents,
    shownRows,
    selectedEvent,
    selectedAnalysis,
    sentimentPulse,
    midsSyncNonce,
    setMidsSyncNonce,
  };
}
export type NewsFilters = ReturnType<typeof useNewsFilters>;
