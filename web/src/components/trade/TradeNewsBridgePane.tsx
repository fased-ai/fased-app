import { type EconomicCalendarEvent, type Instrument } from "../../market-data";
import { type IntelEvent } from "../../news";
import { type JournalEntry } from "../../quantlab-desk";

import "../../pages/TradeWorkspace.css";
import "../../pages/NewsWorkspace.css";

export type TradeBridgePaneKind =
  | "news_wire"
  | "calendar"
  | "news_heatmap"
  | "news_velocity"
  | "news_matrix"
  | "news_pulse"
  | "news_map"
  | "predictions"
  | "journal"
  | "tasks";

export interface TradeNewsBridgePaneProps {
  kind: TradeBridgePaneKind;
  hlInstruments: Instrument[];
  intelEvents: IntelEvent[];
  activeSymbol: string;
  onSelectSymbol: (venue: string, symbol: string) => void;
  onReplayJournalEntry?: (entry: JournalEntry) => void;
  onCreateMacroBlackout?: (ev?: EconomicCalendarEvent) => void;
}

import { WorkspaceWirePane } from "../terminal/WorkspaceWirePane";
import { TradeIntelPane } from "./TradeIntelPanes";
import { TradeJournalPane, TradeTasksPane } from "./TradeActivityPanes";
export function TradeNewsBridgePane({
  kind,
  onSelectSymbol,
  hlInstruments,
  intelEvents,
  activeSymbol,
  onReplayJournalEntry,
  onCreateMacroBlackout,
}: TradeNewsBridgePaneProps) {
  function onTicker(sym: string, venue = "hyperliquid") {
    if (sym.trim()) onSelectSymbol(venue || "hyperliquid", sym.trim());
  }
  switch (kind) {
    case "news_wire":
      return (
        <WorkspaceWirePane
          intelEvents={intelEvents}
          activeSymbol={activeSymbol}
          onTicker={onTicker}
        />
      );
    case "journal":
      return (
        <TradeJournalPane
          onReplay={
            onReplayJournalEntry ??
            ((entry) => onTicker(entry.symbol, entry.venue))
          }
        />
      );
    case "tasks":
      return <TradeTasksPane />;
    default:
      return (
        <TradeIntelPane
          key={kind}
          kind={kind}
          hlInstruments={hlInstruments}
          intelEvents={intelEvents}
          onTicker={onTicker}
          onCreateMacroBlackout={onCreateMacroBlackout}
        />
      );
  }
}
