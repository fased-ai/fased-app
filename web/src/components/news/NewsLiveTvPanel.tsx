import { useEffect, useState } from "react";
import { ExternalLink, Monitor, Play, Square } from "../../icons";
import { safeHttpsHref } from "../../agents-v2";
import { resolveLiveVideo } from "../../news";
import {
  CURATED_LIVE_STREAMS,
  formatLanguageLabel,
  type LiveNewsStream,
} from "./live-streams-catalog";

type LiveVideoCore = {
  mode: string;
  request: <T>(
    route: string,
    method?: string,
    body?: unknown,
    signal?: AbortSignal,
  ) => Promise<T>;
};

export interface NewsLiveTvPanelProps {
  core: LiveVideoCore;
  t: (key: string) => string;
  compact?: boolean;
  onOpenFullModal?: () => void;
}

const QUICK_REGIONS = [
  { id: "", label: "All" },
  { id: "na", label: "NA" },
  { id: "eu", label: "EU" },
  { id: "mena", label: "MENA" },
  { id: "apac", label: "APAC" },
  { id: "africa", label: "Africa" },
] as const;

export function NewsLiveTvPanel({
  core,
  t,
  compact = false,
  onOpenFullModal,
}: NewsLiveTvPanelProps) {
  const [regionFilter, setRegionFilter] = useState("");
  const [langFilter, setLangFilter] = useState("");
  const [activeId, setActiveId] = useState("");
  const [resolvedUrl, setResolvedUrl] = useState("");
  const [resolving, setResolving] = useState(false);
  const [statusNote, setStatusNote] = useState("");

  const activeStream: LiveNewsStream | null =
    CURATED_LIVE_STREAMS.find((s) => s.id === activeId) ?? null;

  useEffect(() => {
    if (!activeStream) {
      setResolvedUrl("");
      setResolving(false);
      setStatusNote("");
      return;
    }
    let cancelled = false;
    setStatusNote("");
    if (activeStream.channelId && core.mode === "ready") {
      setResolving(true);
      setResolvedUrl("");
      void resolveLiveVideo(core, activeStream.channelId)
        .then((res) => {
          if (cancelled) return;
          if (res.live && res.embedUrl) {
            setResolvedUrl(res.embedUrl);
          } else if (activeStream.embedUrl) {
            setResolvedUrl(activeStream.embedUrl);
          } else {
            setStatusNote(t("Stream offline or embed disabled"));
          }
        })
        .catch(() => {
          if (cancelled) return;
          if (activeStream.embedUrl) {
            setResolvedUrl(activeStream.embedUrl);
          } else {
            setStatusNote(t("Stream offline or embed disabled"));
          }
        })
        .finally(() => {
          if (!cancelled) setResolving(false);
        });
      return () => {
        cancelled = true;
      };
    }
    setResolvedUrl(activeStream.embedUrl || "");
    if (!activeStream.embedUrl) {
      setStatusNote(t("Stream offline or embed disabled"));
    }
    return () => {
      cancelled = true;
    };
  }, [activeStream, core, t]);

  const languages = Array.from(
    new Set(CURATED_LIVE_STREAMS.map((s) => s.lang)),
  );
  const channels = CURATED_LIVE_STREAMS.filter((s) => {
    if (regionFilter && s.region !== regionFilter) return false;
    if (langFilter && s.lang !== langFilter) return false;
    return true;
  });

  return (
    <article
      className="f-panel nws-cmd-card"
      data-testid="terminal-panel-livetv"
    >
      <div className={`nws-cmd-card-head ${compact ? "is-compact-end" : ""}`}>
        {!compact && (
          <strong className="nws-cmd-card-title">
            <Monitor size={13} aria-hidden="true" />
            <span>{t("Global Live TV")}</span>
          </strong>
        )}
        <div className="nws-cmd-head-controls">
          <select
            className="nws-cmd-mini-select"
            aria-label={t("Region")}
            value={regionFilter}
            onChange={(e) => setRegionFilter(e.target.value)}
          >
            {QUICK_REGIONS.map((r) => (
              <option key={r.id || "all"} value={r.id}>
                {r.id ? r.label : t("All regions")}
              </option>
            ))}
          </select>
          <select
            className="nws-cmd-mini-select"
            aria-label={t("Language")}
            value={langFilter}
            onChange={(e) => setLangFilter(e.target.value)}
          >
            <option value="">{t("All languages")}</option>
            {languages.map((code) => (
              <option key={code} value={code}>
                {formatLanguageLabel(code)}
              </option>
            ))}
          </select>
          {activeStream && (
            <button
              type="button"
              className="f-icon-btn"
              title={t("Hide embedded player")}
              aria-label={t("Hide embedded player")}
              onClick={() => setActiveId("")}
            >
              <Square size={11} aria-hidden="true" />
            </button>
          )}
          {onOpenFullModal && (
            <button
              type="button"
              className="wt-btn-soft nws-cmd-mini-btn"
              onClick={onOpenFullModal}
            >
              {t("All")}
            </button>
          )}
        </div>
      </div>

      <div className="nws-tv-channel-strip">
        {channels.slice(0, 12).map((ch) => {
          const isActive = activeId === ch.id;
          return (
            <button
              key={ch.id}
              type="button"
              data-testid={`inline-tv-${ch.id}`}
              className={`nws-tv-pill ${isActive ? "is-active" : ""}`}
              onClick={() =>
                setActiveId((prev) => (prev === ch.id ? "" : ch.id))
              }
            >
              <span>
                {ch.name.replace(/\s+(Television|Live|News|English)$/i, "")}
              </span>
              {ch.lang !== "en" && (
                <span className="f-mono nws-tv-lang">
                  {ch.lang.toUpperCase()}
                </span>
              )}
            </button>
          );
        })}
      </div>

      {activeStream ? (
        <div className="nws-tv-stage" data-testid="inline-tv-stage">
          {resolving ? (
            <div className="nws-stream-status f-mono">
              {t("Resolving live stream…")}
            </div>
          ) : resolvedUrl ? (
            <iframe
              className="nws-stream-iframe"
              src={resolvedUrl}
              title={activeStream.name}
              allow="autoplay; encrypted-media; picture-in-picture; fullscreen"
              referrerPolicy="strict-origin-when-cross-origin"
              allowFullScreen
            />
          ) : (
            <div className="nws-stream-status">
              {statusNote || t("Stream offline or embed disabled")}
            </div>
          )}
          <div className="nws-tv-foot">
            <span className="f-mono nws-pill-count">
              {`${activeStream.name} · ${activeStream.regionLabel} · ${activeStream.lang.toUpperCase()}`}
            </span>
            {safeHttpsHref(activeStream.watchUrl) && (
              <a
                href={safeHttpsHref(activeStream.watchUrl)}
                target="_blank"
                rel="noopener noreferrer"
                className="nws-tv-ext"
              >
                <ExternalLink size={11} aria-hidden="true" />
                <span>{t("Open official stream")}</span>
              </a>
            )}
          </div>
        </div>
      ) : (
        <div className="nws-tv-standby" data-testid="inline-tv-standby">
          <button
            type="button"
            className="wt-btn-soft"
            onClick={() => setActiveId(channels[0]?.id || "bloomberg")}
          >
            <Play size={12} aria-hidden="true" />
            <span>{t("Click a channel to stream live")}</span>
          </button>
          <span className="nws-tv-privacy">
            {t("Zero background connections until opened")}
          </span>
        </div>
      )}
    </article>
  );
}
