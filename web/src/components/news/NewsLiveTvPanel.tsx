import { useEffect, useState } from "react";
import { ExternalLink, Maximize2, Monitor, Play, Square } from "../../icons";
import { safeHttpsHref } from "../../agents-v2";
import { resolveLiveVideo } from "../../news";
import {
  CURATED_LIVE_STREAMS,
  type LiveNewsStream,
} from "./live-streams-catalog";
import { NewsLiveStreamsModal } from "./NewsLiveStreamsModal";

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
  selectedChannelId?: string;
  onSelectChannel?: (channelId: string) => void;
  /** Increment to programmatically open the built-in channel picker modal from an external pane header icon. */
  openChannelsNonce?: number;
}

export function NewsLiveTvPanel({
  core,
  t,
  compact = false,
  selectedChannelId,
  onSelectChannel,
  openChannelsNonce = 0,
}: NewsLiveTvPanelProps) {
  const [localActiveId, setLocalActiveId] = useState("");
  const activeId =
    selectedChannelId !== undefined ? selectedChannelId : localActiveId;
  const setActiveId = (next: string) => {
    setLocalActiveId(next);
    onSelectChannel?.(next);
  };
  const [modalOpen, setModalOpen] = useState(false);
  const [modalExpandId, setModalExpandId] = useState("");
  const [resolvedUrl, setResolvedUrl] = useState("");
  const [resolving, setResolving] = useState(false);
  const [statusNote, setStatusNote] = useState("");

  useEffect(() => {
    if (openChannelsNonce > 0) {
      setModalExpandId("");
      setModalOpen(true);
    }
  }, [openChannelsNonce]);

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

  function openChannelPicker() {
    setModalExpandId("");
    setModalOpen(true);
  }

  function openExpandedInModal(streamId: string) {
    setModalExpandId(streamId);
    setModalOpen(true);
  }

  return (
    <article
      className="f-panel nws-cmd-card nws-tv-clean-card"
      data-testid="terminal-panel-livetv"
    >
      {!compact && (
        <div className="nws-cmd-card-head">
          <strong className="nws-cmd-card-title">
            <Monitor size={13} aria-hidden="true" />
            <span>{t("Global Live TV")}</span>
          </strong>
          <div className="nws-cmd-head-controls">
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
            <button
              type="button"
              className="f-icon-btn"
              data-testid="livetv-channels-btn"
              title={t("Channels")}
              aria-label={t("Channels")}
              onClick={openChannelPicker}
            >
              <Monitor size={13} aria-hidden="true" />
            </button>
          </div>
        </div>
      )}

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
            <div className="nws-tv-foot-acts">
              <button
                type="button"
                className="nws-bento-act-btn"
                data-testid="livetv-switch-btn"
                title={t("Channels")}
                aria-label={t("Channels")}
                onClick={openChannelPicker}
              >
                <Monitor size={10} aria-hidden="true" />
              </button>
              <button
                type="button"
                className="nws-bento-act-btn"
                data-testid="livetv-expand-modal-btn"
                title={t("Expand")}
                aria-label={t("Expand")}
                onClick={() => openExpandedInModal(activeStream.id)}
              >
                <Maximize2 size={10} aria-hidden="true" />
              </button>
              <button
                type="button"
                className="nws-bento-act-btn"
                title={t("Hide embedded player")}
                aria-label={t("Hide embedded player")}
                onClick={() => setActiveId("")}
              >
                <Square size={10} aria-hidden="true" />
              </button>
              {safeHttpsHref(activeStream.watchUrl) && (
                <a
                  href={safeHttpsHref(activeStream.watchUrl)}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="nws-tv-ext"
                  title={t("Open official stream")}
                  aria-label={t("Open official stream")}
                >
                  <ExternalLink size={11} aria-hidden="true" />
                </a>
              )}
            </div>
          </div>
        </div>
      ) : (
        <div className="nws-tv-standby" data-testid="inline-tv-standby">
          <button
            type="button"
            className="wt-btn-soft"
            data-testid="livetv-choose-btn"
            onClick={openChannelPicker}
          >
            <Play size={12} aria-hidden="true" />
            <span>{t("Channels")}</span>
          </button>
          <span className="nws-tv-privacy">
            {t("Zero background connections until opened")}
          </span>
        </div>
      )}

      <NewsLiveStreamsModal
        open={modalOpen}
        core={core}
        t={t}
        selectedChannelId={activeId}
        initialExpandStreamId={modalExpandId}
        onPlayInPane={(nextId) => setActiveId(nextId)}
        onClose={() => {
          setModalOpen(false);
          setModalExpandId("");
        }}
      />
    </article>
  );
}
