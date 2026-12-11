import { useState } from "react";
import { Dialog } from "../shared";
import { ExternalLink, Monitor } from "../../icons";
import { safeHttpsHref } from "../../agents-v2";

export interface LiveNewsStream {
  id: string;
  name: string;
  region: string;
  watchUrl: string;
  embedUrl: string;
}

export const CURATED_LIVE_STREAMS: readonly LiveNewsStream[] = [
  {
    id: "bloomberg",
    name: "Bloomberg Television",
    region: "Markets",
    watchUrl: "https://www.youtube.com/@markets/streams",
    embedUrl:
      "https://www.youtube-nocookie.com/embed/live_stream?channel=UCIALMKvObZNtJ6AmdCLP7Lg",
  },
  {
    id: "reuters",
    name: "Reuters Live",
    region: "Global",
    watchUrl: "https://www.reuters.com/video/",
    embedUrl:
      "https://www.youtube-nocookie.com/embed/live_stream?channel=UChqUTb7kYRX8-EiaN3XFrSQ",
  },
  {
    id: "cnbc",
    name: "CNBC Television",
    region: "Macro",
    watchUrl: "https://www.youtube.com/@CNBCtelevision/streams",
    embedUrl:
      "https://www.youtube-nocookie.com/embed/live_stream?channel=UCrp_UI8XtuYfpiqluWLD7Lw",
  },
  {
    id: "aljazeera",
    name: "Al Jazeera English",
    region: "MENA / Global",
    watchUrl: "https://www.aljazeera.com/live",
    embedUrl:
      "https://www.youtube-nocookie.com/embed/live_stream?channel=UCNye-wNBqNL5ZzHSJj3l8Bg",
  },
  {
    id: "skynews",
    name: "Sky News Live",
    region: "Europe",
    watchUrl: "https://news.sky.com/watch-live",
    embedUrl:
      "https://www.youtube-nocookie.com/embed/live_stream?channel=UCoMdktPbSTixAyNGwb-UYkQ",
  },
  {
    id: "france24",
    name: "France 24 English",
    region: "Europe / Global",
    watchUrl: "https://www.france24.com/en/live",
    embedUrl:
      "https://www.youtube-nocookie.com/embed/live_stream?channel=UCQfwfsi5VrQ8yKZ-UWmAEFg",
  },
];

export interface NewsLiveStreamsModalProps {
  open: boolean;
  t: (key: string) => string;
  onClose: () => void;
}

export function NewsLiveStreamsModal({
  open,
  t,
  onClose,
}: NewsLiveStreamsModalProps) {
  const [embedId, setEmbedId] = useState<string>("");

  if (!open) return null;

  const activeEmbed =
    CURATED_LIVE_STREAMS.find((s) => s.id === embedId) ?? null;

  return (
    <Dialog
      title={t("Live Streams")}
      onClose={() => {
        setEmbedId("");
        onClose();
      }}
      wide
    >
      <div className="nws-streams-modal" data-testid="news-live-streams-modal">
        <p className="nws-streams-note">
          {t("Zero background connections until opened")}
        </p>

        {activeEmbed && (
          <div className="nws-stream-player-wrap">
            <div className="nws-stream-player-head">
              <strong>{activeEmbed.name}</strong>
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => setEmbedId("")}
              >
                {t("Hide embedded player")}
              </button>
            </div>
            <iframe
              className="nws-stream-iframe"
              src={activeEmbed.embedUrl}
              title={activeEmbed.name}
              allow="autoplay; encrypted-media; picture-in-picture"
              referrerPolicy="no-referrer"
              allowFullScreen
            />
          </div>
        )}

        <div className="nws-streams-grid">
          {CURATED_LIVE_STREAMS.map((stream) => {
            const safeUrl = safeHttpsHref(stream.watchUrl);
            const isActive = embedId === stream.id;
            return (
              <div key={stream.id} className="nws-stream-card">
                <div className="nws-stream-meta">
                  <strong>{stream.name}</strong>
                  <span className="nws-pill-count f-mono">{stream.region}</span>
                </div>
                <div className="nws-stream-actions">
                  <button
                    type="button"
                    className={isActive ? "wt-btn-rose-sm" : "wt-btn-soft"}
                    data-testid={`stream-embed-${stream.id}`}
                    onClick={() =>
                      setEmbedId((prev) =>
                        prev === stream.id ? "" : stream.id,
                      )
                    }
                  >
                    <Monitor size={12} aria-hidden="true" />
                    <span>
                      {isActive
                        ? t("Hide embedded player")
                        : t("Load embedded player")}
                    </span>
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
