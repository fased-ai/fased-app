import { useMemo, useRef, useState } from "react";
import { useUI } from "../../ui-preferences";

export type FasedScriptSnippet = {
  label: string;
  snippet: string;
};

export const FASED_SCRIPT_V2_SNIPPETS: readonly FasedScriptSnippet[] = [
  { label: "close[1]", snippet: "close[1]" },
  {
    label: "var",
    snippet: "var state = 0;\nstate = close > close[1] ? state[1] + 1 : 0;",
  },
  { label: "pivothigh", snippet: "pivothigh(high, 3, 2)" },
  { label: "pivotlow", snippet: "pivotlow(low, 3, 2)" },
  { label: "htf", snippet: 'htf("4h", ema(close, 21))' },
  {
    label: "for",
    snippet: "for (let i = 0; i < 5; i += 1) {\n  // loop step\n}",
  },
  { label: "fn", snippet: "fn mid(a, b) {\n  return (a + b) / 2;\n}" },
  {
    label: "partialTPs",
    snippet: "partialTPs: [{ pct: 2, qtyPct: 50 }, { pct: 4, qtyPct: 50 }]",
  },
];

export type HighlightTokenKind =
  | "plain"
  | "comment"
  | "string"
  | "keyword"
  | "builtin"
  | "series"
  | "number"
  | "operator";

export type HighlightSegment = {
  text: string;
  kind: HighlightTokenKind;
};

const KEYWORDS = new Set([
  "const",
  "let",
  "var",
  "if",
  "else",
  "for",
  "fn",
  "func",
  "function",
  "return",
  "break",
  "continue",
  "true",
  "false",
  "null",
]);

const SERIES_GLOBALS = new Set([
  "open",
  "high",
  "low",
  "close",
  "volume",
  "buyVolume",
  "sellVolume",
  "delta",
  "cvd",
  "trades",
  "time",
  "hl2",
  "hlc3",
  "ohlc4",
  "barCount",
  "barIndex",
  "Math",
]);

const BUILTINS = new Set([
  "input",
  "plot",
  "signal",
  "strategy",
  "sma",
  "ema",
  "rma",
  "wma",
  "dema",
  "tema",
  "hma",
  "vwma",
  "rsi",
  "atr",
  "vwap",
  "supertrend",
  "adx",
  "stochK",
  "stochD",
  "cci",
  "mfi",
  "obv",
  "cmf",
  "williamsR",
  "keltnerUpper",
  "keltnerLower",
  "ichimokuTenkan",
  "ichimokuKijun",
  "stddev",
  "stdDev",
  "bbBasis",
  "bbUpper",
  "bbLower",
  "macdLine",
  "macdSignal",
  "macdHist",
  "highest",
  "lowest",
  "roc",
  "shift",
  "zscore",
  "zScore",
  "pivothigh",
  "pivotHigh",
  "pivotlow",
  "pivotLow",
  "htf",
  "cum",
  "barsSince",
  "valueWhen",
  "volumeRatio",
  "volume_ratio",
  "crossover",
  "crossOver",
  "crossunder",
  "crossUnder",
  "rising",
  "falling",
  "nz",
  "abs",
  "min",
  "max",
  "clamp",
  "sqrt",
  "log",
  "pow",
  "round",
  "floor",
  "ceil",
]);

const TOKEN_RE =
  /\/\/[^\n]*|\/\*[\s\S]*?\*\/|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|\b\d+(?:\.\d+)?\b|\b[A-Za-z_$][A-Za-z0-9_$]*\b|[+\-*/%<>=!&|?:]+|\s+|[^\s]/g;

export function tokenizeFasedScriptLine(line: string): HighlightSegment[] {
  if (!line) return [{ text: "", kind: "plain" }];
  const out: HighlightSegment[] = [];
  TOKEN_RE.lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = TOKEN_RE.exec(line)) !== null) {
    const raw = match[0];
    let kind: HighlightTokenKind = "plain";
    if (raw.startsWith("//") || raw.startsWith("/*")) {
      kind = "comment";
    } else if (raw.startsWith('"') || raw.startsWith("'")) {
      kind = "string";
    } else if (/^\d/.test(raw)) {
      kind = "number";
    } else if (/^[A-Za-z_$]/.test(raw)) {
      if (KEYWORDS.has(raw)) kind = "keyword";
      else if (BUILTINS.has(raw)) kind = "builtin";
      else if (SERIES_GLOBALS.has(raw)) kind = "series";
    } else if (/^[+\-*/%<>=!&|?:]+$/.test(raw)) {
      kind = "operator";
    }
    const last = out[out.length - 1];
    if (last && last.kind === kind) {
      last.text += raw;
    } else {
      out.push({ text: raw, kind });
    }
  }
  return out;
}

export function extractErrorLineNumber(err?: string): number | null {
  if (!err) return null;
  const m = /\bline\s+(\d+)\b/i.exec(err);
  if (!m) return null;
  const n = Number(m[1]);
  return Number.isInteger(n) && n > 0 ? n : null;
}

export function FasedScriptEditor({
  value,
  onChange,
  ariaLabel,
  snippets,
  errorMessage,
  testId,
  minHeightPx = 220,
}: {
  value: string;
  onChange: (next: string) => void;
  ariaLabel: string;
  snippets?: readonly FasedScriptSnippet[];
  errorMessage?: string;
  testId?: string;
  minHeightPx?: number;
}) {
  const { t } = useUI();
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const preRef = useRef<HTMLPreElement | null>(null);
  const gutterRef = useRef<HTMLDivElement | null>(null);
  const [activeLine, setActiveLine] = useState<number>(1);

  const lines = useMemo(() => value.split("\n"), [value]);
  const tokenizedLines = useMemo(
    () => lines.map((line) => tokenizeFasedScriptLine(line)),
    [lines],
  );
  const errorLine = useMemo(
    () => extractErrorLineNumber(errorMessage),
    [errorMessage],
  );

  function syncScroll() {
    const ta = textareaRef.current;
    if (!ta) return;
    if (preRef.current) {
      preRef.current.scrollTop = ta.scrollTop;
      preRef.current.scrollLeft = ta.scrollLeft;
    }
    if (gutterRef.current) {
      gutterRef.current.scrollTop = ta.scrollTop;
    }
  }

  function updateCursorLine() {
    const ta = textareaRef.current;
    if (!ta) return;
    const pos = ta.selectionStart ?? 0;
    const before = value.slice(0, pos);
    const ln = before.split("\n").length;
    setActiveLine(ln);
  }

  function insertSnippet(snippet: string) {
    const el = textareaRef.current;
    if (!el) {
      onChange(value ? `${value}\n${snippet}` : snippet);
      return;
    }
    const start = el.selectionStart ?? value.length;
    const end = el.selectionEnd ?? value.length;
    const next = `${value.slice(0, start)}${snippet}${value.slice(end)}`;
    onChange(next);
    window.requestAnimationFrame(() => {
      el.focus();
      const caret = start + snippet.length;
      el.setSelectionRange(caret, caret);
      updateCursorLine();
      syncScroll();
    });
  }

  function handleKeyDown(e: React.KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === "Tab") {
      e.preventDefault();
      const el = e.currentTarget;
      const start = el.selectionStart ?? value.length;
      const end = el.selectionEnd ?? value.length;
      const next = `${value.slice(0, start)}  ${value.slice(end)}`;
      onChange(next);
      window.requestAnimationFrame(() => {
        el.selectionStart = start + 2;
        el.selectionEnd = start + 2;
        updateCursorLine();
      });
    }
  }

  const resolvedSnippets =
    snippets && snippets.length > 0 ? snippets : FASED_SCRIPT_V2_SNIPPETS;

  return (
    <div className="trd-script-editor-root" data-testid={testId}>
      <div className="trd-snippet-bar" role="group" aria-label={t("Functions")}>
        {resolvedSnippets.map((item) => (
          <button
            key={item.label}
            type="button"
            className="trd-snippet-chip mono"
            onClick={() => insertSnippet(item.snippet)}
          >
            {item.label}
          </button>
        ))}
      </div>
      <div className="trd-code-wrap" style={{ minHeight: `${minHeightPx}px` }}>
        <div
          ref={gutterRef}
          className="trd-code-gutter mono"
          aria-hidden="true"
        >
          {lines.map((_, idx) => {
            const ln = idx + 1;
            return (
              <div
                key={ln}
                className={`trd-code-ln ${ln === errorLine ? "is-error" : ln === activeLine ? "is-active" : ""}`}
              >
                {ln}
              </div>
            );
          })}
        </div>
        <div className="trd-code-surface">
          <pre
            ref={preRef}
            className="trd-code-highlight mono"
            aria-hidden="true"
          >
            {tokenizedLines.map((segs, idx) => {
              const ln = idx + 1;
              return (
                <div
                  key={ln}
                  className={`trd-code-line ${ln === errorLine ? "is-error" : ""}`}
                >
                  {segs.length === 1 && segs[0].text === ""
                    ? "\u200B"
                    : segs.map((seg, sIdx) =>
                        seg.kind === "plain" ? (
                          seg.text
                        ) : (
                          <span key={sIdx} className={`trd-tok-${seg.kind}`}>
                            {seg.text}
                          </span>
                        ),
                      )}
                </div>
              );
            })}
          </pre>
          <textarea
            ref={textareaRef}
            aria-label={ariaLabel}
            className="trd-code-editor trd-code-input mono"
            spellCheck={false}
            autoCapitalize="off"
            autoComplete="off"
            autoCorrect="off"
            value={value}
            onChange={(e) => {
              onChange(e.target.value);
              updateCursorLine();
            }}
            onScroll={syncScroll}
            onClick={updateCursorLine}
            onKeyUp={updateCursorLine}
            onKeyDown={handleKeyDown}
          />
        </div>
      </div>
    </div>
  );
}
