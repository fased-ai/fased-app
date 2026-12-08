package fasedscript

// Templates returns the curated built-in FasedScript starter scripts.
func Templates() []Template {
	return []Template{
		{
			ID:          "ema-rsi-trend",
			Name:        "EMA + RSI Momentum",
			Category:    "trend",
			Description: "Fast/slow EMA crossover filtered by RSI regime with ATR trailing risk.",
			Source: `const fast = input("fast", 9, 5, 17, 4);
const slow = input("slow", 21, 18, 34, 4);
const rsiMax = input("rsiMax", 72, 65, 80, 5);

const emaFast = ema(close, fast);
const emaSlow = ema(close, slow);
const r = rsi(close, 14);

plot("EMA Fast", emaFast, "accent", "overlay");
plot("EMA Slow", emaSlow, "muted", "overlay");
plot("RSI 14", r, "warn", "oscillator");

strategy({
  long: crossover(emaFast, emaSlow) && r < rsiMax,
  exitLong: crossunder(emaFast, emaSlow),
  short: crossunder(emaFast, emaSlow) && r > 32,
  exitShort: crossover(emaFast, emaSlow),
  stopLossPct: 2.5,
  takeProfitPct: 6.0,
  trailingAtrMult: 2.0,
  sizePct: 25
});`,
		},
		{
			ID:          "vwap-mean-reversion",
			Name:        "VWAP + Z-Score Mean Reversion",
			Category:    "mean_reversion",
			Description: "Fades short-term z-score deviations back toward session VWAP.",
			Source: `const period = input("period", 20, 14, 30, 4);
const zEntry = input("zEntry", 1.8, 1.2, 2.4, 0.4);

const sessionVwap = vwap();
const z = zscore(close, period);

plot("VWAP", sessionVwap, "accent", "overlay");
plot("Z-Score", z, "warn", "oscillator");

strategy({
  long: z < -zEntry && rising(close, 1),
  exitLong: close >= sessionVwap,
  short: z > zEntry && falling(close, 1),
  exitShort: close <= sessionVwap,
  stopLossPct: 2.0,
  takeProfitPct: 4.0,
  sizePct: 20
});`,
		},
		{
			ID:          "donchian-breakout",
			Name:        "Donchian Channel Breakout",
			Category:    "breakout",
			Description: "Enters on prior-bar high/low channel breakouts confirmed by volume.",
			Source: `const lookback = input("lookback", 14, 8, 26, 6);
const volMult = input("volMult", 1.1, 0.9, 1.5, 0.2);

const upperBand = shift(highest(high, lookback), 1);
const lowerBand = shift(lowest(low, lookback), 1);
const vRatio = volumeRatio(20);

plot("Upper Channel", upperBand, "ok", "overlay");
plot("Lower Channel", lowerBand, "danger", "overlay");

strategy({
  long: close > upperBand && vRatio >= volMult,
  exitLong: close < sma(close, lookback),
  short: close < lowerBand && vRatio >= volMult,
  exitShort: close > sma(close, lookback),
  trailingAtrMult: 2.5,
  sizePct: 25
});`,
		},
		{
			ID:          "bollinger-squeeze",
			Name:        "Bollinger + MACD Regime",
			Category:    "volatility",
			Description: "Combines Bollinger mean re-entry with positive MACD histogram.",
			Source: `const bbLen = input("bbLen", 20, 14, 28, 4);
const bbMult = input("bbMult", 2.0, 1.5, 2.5, 0.5);

const upper = bbUpper(close, bbLen, bbMult);
const basis = bbBasis(close, bbLen);
const lower = bbLower(close, bbLen, bbMult);
const hist = macdHist(close, 12, 26, 9);

plot("BB Upper", upper, "warn", "overlay");
plot("BB Basis", basis, "muted", "overlay");
  plot("BB Lower", lower, "ok", "overlay");

strategy({
  long: crossover(close, lower) && hist > shift(hist, 1),
  exitLong: crossunder(close, upper) || crossunder(hist, 0),
  stopLossPct: 2.2,
  takeProfitPct: 5.0,
  sizePct: 20
});`,
		},
		{
			ID:          "ind-ma-ribbon",
			Name:        "Moving Average Ribbon",
			Category:    "indicator",
			Description: "Triple exponential ribbon (8 / 21 / 55) overlay for multi-timeframe trend structure.",
			Source: `const fastLen = input("fastLen", 8, 4, 20, 4);
const midLen = input("midLen", 21, 13, 34, 7);
const slowLen = input("slowLen", 55, 34, 89, 13);

const fastLine = ema(close, fastLen);
const midLine = ema(close, midLen);
const slowLine = ema(close, slowLen);

plot("Fast Line", fastLine, "accent", "overlay");
plot("Mid Line", midLine, "warn", "overlay");
plot("Slow Line", slowLine, "muted", "overlay");`,
		},
		{
			ID:          "ind-vwap-bands",
			Name:        "VWAP Volatility Bands",
			Category:    "indicator",
			Description: "Session VWAP anchored with +/- rolling standard deviation volatility envelopes.",
			Source: `const period = input("period", 20, 10, 40, 5);
const mult = input("mult", 1.5, 1.0, 2.5, 0.5);

const basis = vwap();
const dev = stddev(close, period);
const upper = basis + mult * dev;
const lower = basis - mult * dev;

plot("VWAP Basis", basis, "accent", "overlay");
plot("Upper Band", upper, "ok", "overlay");
plot("Lower Band", lower, "danger", "overlay");`,
		},
		{
			ID:          "ind-rsi-regime",
			Name:        "RSI Regime Oscillator",
			Category:    "indicator",
			Description: "Wilder RSI with smoothed signal line and extreme momentum shift markers.",
			Source: `const rsiLen = input("rsiLen", 14, 7, 21, 7);
const smoothLen = input("smoothLen", 6, 3, 12, 3);

const r = rsi(close, rsiLen);
const sig = ema(r, smoothLen);

plot("RSI", r, "accent", "oscillator");
plot("RSI Signal", sig, "warn", "oscillator");
signal("long", crossover(r, 30));
signal("short", crossunder(r, 70));`,
		},
		{
			ID:          "ind-macd-momentum",
			Name:        "MACD Momentum",
			Category:    "indicator",
			Description: "12/26/9 MACD line, signal line, and histogram momentum oscillator.",
			Source: `const fast = input("fast", 12, 8, 16, 4);
const slow = input("slow", 26, 20, 34, 4);
const sig = input("sig", 9, 5, 13, 4);

const line = macdLine(close, fast, slow, sig);
const signalLine = macdSignal(close, fast, slow, sig);
const hist = macdHist(close, fast, slow, sig);

plot("MACD Line", line, "accent", "oscillator");
plot("Signal Line", signalLine, "warn", "oscillator");
plot("Histogram", hist, "ok", "oscillator");`,
		},
		{
			ID:          "ind-bollinger-bands",
			Name:        "Bollinger Bands (20, 2)",
			Category:    "indicator",
			Description: "20-period SMA basis enclosed by +/- 2 standard deviation volatility envelopes.",
			Source: `const len = input("len", 20, 10, 50, 5);
const mult = input("mult", 2.0, 1.0, 3.5, 0.5);

const upper = bbUpper(close, len, mult);
const basis = bbBasis(close, len);
const lower = bbLower(close, len, mult);

plot("BB Upper", upper, "warn", "overlay");
plot("BB Basis", basis, "muted", "overlay");
plot("BB Lower", lower, "ok", "overlay");`,
		},
		{
			ID:          "ind-supertrend",
			Name:        "Supertrend (10, 3)",
			Category:    "indicator",
			Description: "ATR-based causal trailing trend line with flip markers.",
			Source: `const period = input("period", 10, 5, 30, 1);
const mult = input("mult", 3.0, 1.5, 5.0, 0.5);

const st = supertrend(period, mult);

plot("Supertrend", st, "accent", "overlay");
signal("long", crossover(close, st));
signal("short", crossunder(close, st));`,
		},
		{
			ID:          "ind-keltner-channels",
			Name:        "Keltner Channels (20, 2)",
			Category:    "indicator",
			Description: "EMA 20 midline with +/- 2 ATR volatility envelope.",
			Source: `const len = input("len", 20, 10, 40, 5);
const mult = input("mult", 2.0, 1.0, 3.5, 0.5);

const basis = ema(close, len);
const upper = keltnerUpper(len, mult);
const lower = keltnerLower(len, mult);

plot("Keltner Upper", upper, "warn", "overlay");
plot("Keltner Basis", basis, "muted", "overlay");
plot("Keltner Lower", lower, "ok", "overlay");`,
		},
		{
			ID:          "ind-donchian-channel",
			Name:        "Donchian Channel (20)",
			Category:    "indicator",
			Description: "20-bar highest high, midline, and lowest low breakout envelope.",
			Source: `const len = input("len", 20, 10, 55, 5);

const upper = highest(high, len);
const lower = lowest(low, len);
const mid = (upper + lower) / 2;

plot("Donchian Upper", upper, "ok", "overlay");
plot("Donchian Mid", mid, "muted", "overlay");
plot("Donchian Lower", lower, "danger", "overlay");`,
		},
		{
			ID:          "ind-ichimoku-baseline",
			Name:        "Ichimoku Tenkan / Kijun",
			Category:    "indicator",
			Description: "Conversion (9) and Base (26) equilibrium lines with crossover signals.",
			Source: `const tenkanLen = input("tenkanLen", 9, 5, 15, 1);
const kijunLen = input("kijunLen", 26, 18, 36, 2);

const tenkan = ichimokuTenkan(tenkanLen);
const kijun = ichimokuKijun(kijunLen);

plot("Tenkan", tenkan, "accent", "overlay");
plot("Kijun", kijun, "warn", "overlay");
signal("long", crossover(tenkan, kijun));
signal("short", crossunder(tenkan, kijun));`,
		},
		{
			ID:          "ind-hull-ma",
			Name:        "Hull Moving Average (21)",
			Category:    "indicator",
			Description: "Low-lag weighted moving average tracking short-term price slope.",
			Source: `const len = input("len", 21, 9, 55, 2);

const h = hma(close, len);
const prev = shift(h, 1);

plot("HMA", h, "accent", "overlay");
signal("long", crossover(h, prev));
signal("short", crossunder(h, prev));`,
		},
		{
			ID:          "ind-dema-tema",
			Name:        "DEMA / TEMA Fast Trend",
			Category:    "indicator",
			Description: "Double and Triple EMA trend-following lines with minimal lag.",
			Source: `const fastLen = input("fastLen", 13, 5, 34, 2);
const slowLen = input("slowLen", 26, 14, 55, 3);

const d = dema(close, fastLen);
const tr = tema(close, slowLen);

plot("DEMA", d, "accent", "overlay");
plot("TEMA", tr, "warn", "overlay");`,
		},
		{
			ID:          "ind-vwma-trend",
			Name:        "Volume Weighted MA (20)",
			Category:    "indicator",
			Description: "20-bar volume-weighted moving average paired with plain SMA reference.",
			Source: `const len = input("len", 20, 10, 50, 5);

const v = vwma(close, len);
const s = sma(close, len);

plot("VWMA", v, "accent", "overlay");
plot("SMA", s, "muted", "overlay");`,
		},
		{
			ID:          "ind-adx-trend",
			Name:        "ADX Trend Strength (14)",
			Category:    "indicator",
			Description: "Wilder Average Directional Index gauging trend intensity (0-100).",
			Source: `const len = input("len", 14, 7, 28, 1);

const a = adx(len);
const smooth = ema(a, 5);

plot("ADX", a, "accent", "oscillator");
plot("ADX Smooth", smooth, "warn", "oscillator");`,
		},
		{
			ID:          "ind-stochastic",
			Name:        "Stochastic Oscillator (14, 3)",
			Category:    "indicator",
			Description: "%K and smoothed %D momentum oscillator bounded between 0 and 100.",
			Source: `const kLen = input("kLen", 14, 5, 28, 1);
const dLen = input("dLen", 3, 2, 9, 1);

const k = stochK(kLen);
const d = stochD(kLen, dLen);

plot("%K", k, "accent", "oscillator");
plot("%D", d, "warn", "oscillator");
signal("long", crossover(k, d) && k < 30);
signal("short", crossunder(k, d) && k > 70);`,
		},
		{
			ID:          "ind-cci-oscillator",
			Name:        "Commodity Channel Index (20)",
			Category:    "indicator",
			Description: "Measures typical price deviation from statistical mean.",
			Source: `const len = input("len", 20, 10, 40, 2);

const c = cci(len);
const sig = ema(c, 5);

plot("CCI", c, "accent", "oscillator");
plot("CCI Signal", sig, "warn", "oscillator");
signal("long", crossover(c, -100));
signal("short", crossunder(c, 100));`,
		},
		{
			ID:          "ind-williams-r",
			Name:        "Williams %R (14)",
			Category:    "indicator",
			Description: "Momentum oscillator measuring close position within recent high-low range.",
			Source: `const len = input("len", 14, 7, 28, 1);

const wr = williamsR(len);
const avg = ema(wr, 5);

plot("Williams %R", wr, "accent", "oscillator");
plot("Signal", avg, "warn", "oscillator");
signal("long", crossover(wr, -80));
signal("short", crossunder(wr, -20));`,
		},
		{
			ID:          "ind-atr-volatility",
			Name:        "ATR Volatility (14)",
			Category:    "indicator",
			Description: "Wilder Average True Range with slow baseline for volatility expansion.",
			Source: `const len = input("len", 14, 5, 30, 1);

const a = atr(len);
const base = sma(a, len);

plot("ATR", a, "warn", "oscillator");
plot("ATR Baseline", base, "muted", "oscillator");`,
		},
		{
			ID:          "ind-mfi-flow",
			Name:        "Money Flow Index (14)",
			Category:    "indicator",
			Description: "Volume-weighted RSI tracking buying and selling pressure.",
			Source: `const len = input("len", 14, 7, 28, 1);

const m = mfi(len);
const sig = ema(m, 5);

plot("MFI", m, "ok", "oscillator");
plot("MFI Signal", sig, "warn", "oscillator");
signal("long", crossover(m, 20));
signal("short", crossunder(m, 80));`,
		},
		{
			ID:          "ind-cmf-obv",
			Name:        "Chaikin Money Flow (20)",
			Category:    "indicator",
			Description: "Volume accumulation/distribution flow oscillator (-1 to +1).",
			Source: `const len = input("len", 20, 10, 40, 2);

const flow = cmf(len);
const avg = ema(flow, 7);

plot("CMF", flow, "ok", "oscillator");
plot("CMF Signal", avg, "warn", "oscillator");`,
		},
		{
			ID:          "ind-cvd-orderflow",
			Name:        "Orderflow Delta & CVD",
			Category:    "indicator",
			Description: "Cumulative Volume Delta and per-bar net delta momentum using live taker orderflow.",
			Source: `const smoothLen = input("smoothLen", 14, 5, 40, 1);

const cvdLine = cvd;
const cvdEma = ema(cvdLine, smoothLen);

plot("CVD", cvdLine, "accent", "oscillator");
plot("CVD EMA", cvdEma, "warn", "oscillator");
plot("Bar Delta", delta, "ok", "oscillator");
signal("long", crossover(cvdLine, cvdEma));
signal("short", crossunder(cvdLine, cvdEma));`,
		},
	}
}
