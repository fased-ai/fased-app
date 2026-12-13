import { useEffect, useState } from "react";
import { Dialog } from "../shared";
import { ExternalLink, Maximize2, Monitor, Play } from "../../icons";
import { safeHttpsHref } from "../../agents-v2";
import { resolveLiveVideo } from "../../news";
import {
  CURATED_LIVE_STREAMS,
  formatLanguageLabel,
  type LiveNewsStream,
} from "./live-streams-catalog";

export { CURATED_LIVE_STREAMS, type LiveNewsStream };

type LiveVideoCore = {
  mode: string;
  request: <T>(
    route: string,
    method?: string,
    body?: unknown,
    signal?: AbortSignal,
  ) => Promise<T>;
};

export interface NewsLiveStreamsModalProps {
  open: boolean;
  core?: LiveVideoCore;
  t: (key: string) => string;
  selectedChannelId?: string;
  initialExpandStreamId?: string;
  onPlayInPane?: (channelId: string) => void;
  onClose: () => void;
}

const REGION_OPTIONS = [
  { id: "", label: "All regions" },
  { id: "na", label: "NA" },
  { id: "eu", label: "EU" },
  { id: "mena", label: "MENA" },
  { id: "apac", label: "APAC" },
  { id: "africa", label: "Africa" },
] as const;

export function NewsLiveStreamsModal({
  open,
  core,
  t,
  selectedChannelId,
  initialExpandStreamId,
  onPlayInPane,
  onClose,
}: NewsLiveStreamsModalProps) {
  const [expandedId, setExpandedId] = useState<string>(
    initialExpandStreamId ?? "",
  );
  const [resolvedUrl, setResolvedUrl] = useState<string>("");
  const [resolving, setResolving] = useState(false);
  const [resolveNote, setResolveNote] = useState("");
  const [regionFilter, setRegionFilter] = useState("");
  const [langFilter, setLangFilter] = useState("");

  useEffect(() => {
    if (open) {
      setExpandedId(initialExpandStreamId ?? "");
    } else {
      setExpandedId("");
      setResolvedUrl("");
    }
  }, [open, initialExpandStreamId]);

  const activeStream =
    CURATED_LIVE_STREAMS.find((s) => s.id === expandedId) ?? null;

  useEffect(() => {
    if (!open || !activeStream) {
      setResolvedUrl("");
      setResolving(false);
      setResolveNote("");
      return;
    }
    let cancelled = false;
    setResolveNote("");

    // Use Go backend live video ID resolver for channels so YouTube live embeds never hit Error 150.
    if (activeStream.channelId && core?.mode === "ready") {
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
            setResolveNote(t("Stream offline or embed disabled"));
          }
        })
        .catch(() => {
          if (cancelled) return;
          if (activeStream.embedUrl) {
            setResolvedUrl(activeStream.embedUrl);
          } else {
            setResolveNote(t("Stream offline or embed disabled"));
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
      setResolveNote(t("Stream offline or embed disabled"));
    }
    return () => {
      cancelled = true;
    };
  }, [open, activeStream, core, t]);

  if (!open) return null;

  const languages = Array.from(
    new Set(CURATED_LIVE_STREAMS.map((s) => s.lang)),
  );
  const filtered = CURATED_LIVE_STREAMS.filter((s) => {
    if (regionFilter && s.region !== regionFilter) return false;
    if (langFilter && s.lang !== langFilter) return false;
    return true;
  });

  return (
    <Dialog
      title={t("Global Live TV")}
      onClose={() => {
        setExpandedId("");
        setResolvedUrl("");
        onClose();
      }}
      wide
    >
      <div className="nws-streams-modal" data-testid="news-live-streams-modal">
        <div className="nws-streams-toolbar">
          <div
            className="nws-streams-pills"
            role="group"
            aria-label={t("Region")}
          >
            {REGION_OPTIONS.map((r) => (
              <button
                key={r.id || "all"}
                type="button"
                className={`nws-cat-pill ${regionFilter === r.id ? "is-active" : ""}`}
                onClick={() => setRegionFilter(r.id)}
              >
                {r.id ? r.label : t(r.label)}
              </button>
            ))}
          </div>
          <select
            className="nws-streams-lang-select"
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
        </div>

        <p className="nws-streams-note">
          {t("Zero background connections until opened")}
        </p>

        {activeStream && (
          <div
            className="nws-stream-player-wrap"
            data-testid="news-live-stream-player"
          >
            <div className="nws-stream-player-head">
              <strong>
                {`${activeStream.name} · ${formatLanguageLabel(activeStream.lang)}`}
              </strong>
              <div className="nws-stream-actions">
                {safeHttpsHref(activeStream.watchUrl) && (
                  <a
                    href={safeHttpsHref(activeStream.watchUrl)}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="wt-btn-soft"
                  >
                    <ExternalLink size={12} aria-hidden="true" />
                    <span>{t("Open official stream")}</span>
                  </a>
                )}
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => setExpandedId("")}
                >
                  {t("Hide embedded player")}
                </button>
              </div>
            </div>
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
                {resolveNote || t("Stream offline or embed disabled")}
              </div>
            )}
          </div>
        )}

        <div className="nws-streams-grid">
          {filtered.map((stream) => {
            const safeUrl = safeHttpsHref(stream.watchUrl);
            const isSelectedInPane = selectedChannelId === stream.id;
            const isExpandedHere = expandedId === stream.id;
            return (
              <div key={stream.id} className="nws-stream-card">
                <div className="nws-stream-meta">
                  <strong>{stream.name}</strong>
                  <span className="nws-pill-count f-mono">
                    {`${stream.regionLabel} · ${stream.lang.toUpperCase()}`}
                  </span>
                </div>
                <div className="nws-stream-actions">
                  <button
                    type="button"
                    className={
                      isSelectedInPane ? "wt-btn-soft is-active" : "wt-btn-soft"
                    }
                    data-testid={`stream-embed-${stream.id}`}
                    onClick={() => {
                      if (onPlayInPane) {
                        onPlayInPane(isSelectedInPane ? "" : stream.id);
                        setExpandedId("");
                        onClose();
                      } else {
                        setExpandedId((prev) =>
                          prev === stream.id ? "" : stream.id,
                        );
                      }
                    }}
                  >
                    {isSelectedInPane ? (
                      <Monitor size={12} aria-hidden="true" />
                    ) : (
                      <Play size={12} aria-hidden="true" />
                    )}
                    <span>{isSelectedInPane ? t("Watching") : t("Play")}</span>
                  </button>
                  <button
                    type="button"
                    className={`f-icon-btn ${isExpandedHere ? "is-active" : ""}`}
                    data-testid={`stream-expand-${stream.id}`}
                    title={t("Expand")}
                    aria-label={`${t("Expand")} ${stream.name}`}
                    onClick={() =>
                      setExpandedId((prev) =>
                        prev === stream.id ? "" : stream.id,
                      )
                    }
                  >
                    <Maximize2 size={12} aria-hidden="true" />
                  </button>
                  {safeUrl && (
                    <a
                      href={safeUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="f-icon-btn"
                      title={t("Open official stream")}
                      aria-label={t("Open official stream")}
                    >
                      <ExternalLink size={12} aria-hidden="true" />
                    </a>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      </div>
    </Dialog>
  );
}
