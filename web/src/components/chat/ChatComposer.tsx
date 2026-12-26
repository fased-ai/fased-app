import { SchedulePrompt } from "./SchedulePrompt";
import { DataAccessLink } from "../DataPermissions";

import { type FormEvent } from "react";
import { ArrowUp, Mic, MicOff, Plug, Square, Zap } from "../../icons";
import { ModelPicker } from "../../pages/AIConnectionPickers";
import type { Connection } from "../../ai-connection";
import { useUI } from "../../ui-preferences";
import type { ChatModelDraft } from "../../workspace";

export function ChatComposer({
  value,
  historyCount,
  loading,
  streaming,
  toolsEnabled,

  modelSummaryLabel,
  activeConnectionRef,
  activeModel,
  voiceSupported,
  voiceListening,
  onChange,
  onSubmit,
  onToggleTools,
  onModelSelect,
  onOpenProviders,
  onToggleVoice,
  onStopStreaming,
}: {
  value: string;
  historyCount: number;
  loading: boolean;
  streaming: boolean;
  toolsEnabled: boolean;

  modelSummaryLabel: string;
  activeConnectionRef: string;
  activeModel: string;
  connection: Connection | null;
  voiceSupported: boolean;
  voiceListening: boolean;
  onChange: (next: string) => void;
  onSubmit: (e: FormEvent) => void;
  onToggleTools: () => void;
  onModelSelect: (sel?: ChatModelDraft) => void;
  onOpenProviders: () => void;
  onToggleVoice: () => void;
  onStopStreaming: () => void;
}) {
  const { t } = useUI();

  return (
    <form className="cht-composer" onSubmit={onSubmit}>
      <label className="cht-input">
        <span className="sr-only">{t("Message")}</span>
        <textarea
          name="message"
          aria-label={t("Message")}
          placeholder={t("Message your agent…")}
          disabled={loading}
          required
          maxLength={32000}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={(e) => {
            if (
              e.key === "Enter" &&
              !e.shiftKey &&
              !e.nativeEvent.isComposing &&
              !e.repeat
            ) {
              e.preventDefault();
              e.currentTarget.form?.requestSubmit();
            }
          }}
        />
      </label>

      <div className="cht-composer-toolbar">
        <SchedulePrompt value={value} />
        <ModelPicker
          reply={modelSummaryLabel}
          pin={{ connectionRef: activeConnectionRef, model: activeModel }}
          empty="No AI"
          onPick={(pin) => onModelSelect(pin)}
          onReset={() => onModelSelect(undefined)}
        />
        <DataAccessLink
          connectionRef={activeConnectionRef}
          model={activeModel}
          context={{ message: value, historyCount, toolsEnabled }}
        />
        <button
          type="button"
          className={`cht-tools-chip ${toolsEnabled ? "is-on" : ""}`}
          aria-pressed={toolsEnabled}
          title={t("Tools")}
          onClick={onToggleTools}
        >
          <Zap size={13} aria-hidden="true" />
          <span>
            {t("Tools")} · {t(toolsEnabled ? "Enabled" : "Disabled")}
          </span>
        </button>

        <button
          type="button"
          className="wt-icon-btn cht-provider-btn"
          aria-label={t("Providers")}
          title={t("Providers")}
          onClick={onOpenProviders}
        >
          <Plug size={15} aria-hidden="true" />
        </button>
      </div>

      <div className="composer-actions cht-composer-actions">
        {voiceSupported && !streaming && (
          <button
            type="button"
            className={`wt-icon-btn cht-voice-btn ${voiceListening ? "is-listening" : ""}`}
            aria-label={voiceListening ? t("Stop recording") : t("Voice input")}
            title={voiceListening ? t("Stop recording") : t("Voice input")}
            aria-pressed={voiceListening}
            disabled={loading}
            onClick={onToggleVoice}
          >
            {voiceListening ? (
              <MicOff size={15} aria-hidden="true" />
            ) : (
              <Mic size={15} aria-hidden="true" />
            )}
          </button>
        )}

        {streaming ? (
          <button
            type="button"
            className="cht-stop-btn"
            aria-label={t("Stop")}
            title={t("Stop")}
            onClick={onStopStreaming}
          >
            <Square size={14} aria-hidden="true" />
          </button>
        ) : (
          <button
            type="submit"
            className="cht-send-btn"
            aria-label={t("Send")}
            title={t("Send")}
            disabled={!value.trim()}
          >
            <ArrowUp size={18} aria-hidden="true" />
          </button>
        )}
      </div>
    </form>
  );
}
