export interface LiveNewsStream {
  id: string;
  name: string;
  region: "na" | "eu" | "mena" | "apac" | "africa";
  regionLabel: string;
  lang: string;
  category: "markets" | "global" | "regional";
  channelId?: string;
  fallbackVideoId?: string;
  watchUrl: string;
  embedUrl: string;
}

function buildEmbedUrl(videoId?: string, channelId?: string): string {
  if (videoId) {
    return `https://www.youtube-nocookie.com/embed/${videoId}?autoplay=1&mute=1&rel=0`;
  }
  if (channelId) {
    return `https://www.youtube-nocookie.com/embed/live_stream?channel=${channelId}&autoplay=1&mute=1&rel=0`;
  }
  return "";
}

type RawStreamSeed = Omit<LiveNewsStream, "embedUrl">;

const RAW_STREAMS: readonly RawStreamSeed[] = [
  {
    id: "bloomberg",
    name: "Bloomberg Television",
    region: "na",
    regionLabel: "Markets",
    lang: "en",
    category: "markets",
    channelId: "UCIALMKvObZNtJ6AmdCLP7Lg",
    fallbackVideoId: "iEpJwprxDdk",
    watchUrl: "https://www.youtube.com/@markets/streams",
  },
  {
    id: "yahoo-finance",
    name: "Yahoo Finance Live",
    region: "na",
    regionLabel: "Markets",
    lang: "en",
    category: "markets",
    channelId: "UCEAZeUIeJs0IjQiqTCdVSIg",
    fallbackVideoId: "KQp-e_XQnDE",
    watchUrl: "https://www.youtube.com/@YahooFinance/streams",
  },
  {
    id: "skynews",
    name: "Sky News Live",
    region: "eu",
    regionLabel: "Europe",
    lang: "en",
    category: "global",
    channelId: "UCoMdktPbSTixAyNGwb-UYkQ",
    fallbackVideoId: "YDvsBbKfLPA",
    watchUrl: "https://news.sky.com/watch-live",
  },
  {
    id: "aljazeera-en",
    name: "Al Jazeera English",
    region: "mena",
    regionLabel: "MENA / Global",
    lang: "en",
    category: "global",
    channelId: "UCNye-wNBqNL5ZzHSJj3l8Bg",
    fallbackVideoId: "gCNeDWCI0vo",
    watchUrl: "https://www.aljazeera.com/live",
  },
  {
    id: "dw-en",
    name: "DW News English",
    region: "eu",
    regionLabel: "Europe",
    lang: "en",
    category: "global",
    channelId: "UCknLrEdhRCp1aegoMqRaCZg",
    fallbackVideoId: "LuKwFajn37U",
    watchUrl: "https://www.dw.com/en/live-tv/channel-english",
  },
  {
    id: "france24-en",
    name: "France 24 English",
    region: "eu",
    regionLabel: "Europe / Global",
    lang: "en",
    category: "global",
    channelId: "UCQfwfsi5VrQ8yKZ-UWmAEFg",
    fallbackVideoId: "Ap-UM1O9RBU",
    watchUrl: "https://www.france24.com/en/live",
  },
  {
    id: "euronews-en",
    name: "Euronews Live",
    region: "eu",
    regionLabel: "Europe",
    lang: "en",
    category: "global",
    channelId: "UCSrZ3UV4jOidv8ppoVuvW9Q",
    fallbackVideoId: "pykpO5kQJ98",
    watchUrl: "https://www.euronews.com/live",
  },
  {
    id: "abc-news-us",
    name: "ABC News Live",
    region: "na",
    regionLabel: "US",
    lang: "en",
    category: "global",
    channelId: "UCBi2mrWuNuyYy4gbM6fU18Q",
    watchUrl: "https://abcnews.go.com/Live",
  },
  {
    id: "nbc-news-now",
    name: "NBC News NOW",
    region: "na",
    regionLabel: "US",
    lang: "en",
    category: "global",
    channelId: "UCeY0bbntWzzVIaj2z3QigXg",
    watchUrl: "https://www.nbcnews.com/now",
  },
  {
    id: "cnbc",
    name: "CNBC Television",
    region: "na",
    regionLabel: "Macro",
    lang: "en",
    category: "markets",
    channelId: "UCrp_UI8XtuYfpiqluWLD7Lw",
    watchUrl: "https://www.youtube.com/@CNBCtelevision/streams",
  },
  {
    id: "cnn",
    name: "CNN Live",
    region: "na",
    regionLabel: "US",
    lang: "en",
    category: "global",
    fallbackVideoId: "GotlA1KKWoo",
    watchUrl: "https://www.cnn.com/live-tv",
  },
  {
    id: "nhk-world",
    name: "NHK World Japan",
    region: "apac",
    regionLabel: "APAC",
    lang: "en",
    category: "regional",
    channelId: "UCSPEjw8F2nQDtmUKPFNF7_A",
    watchUrl: "https://www3.nhk.or.jp/nhkworld/en/live/",
  },
  {
    id: "abc-news-au",
    name: "ABC News Australia",
    region: "apac",
    regionLabel: "APAC",
    lang: "en",
    category: "regional",
    fallbackVideoId: "vOTiJkg1voo",
    watchUrl: "https://www.abc.net.au/news/newschannel",
  },
  {
    id: "india-today",
    name: "India Today Live",
    region: "apac",
    regionLabel: "APAC",
    lang: "en",
    category: "regional",
    fallbackVideoId: "sYZtOFzM78M",
    watchUrl: "https://www.indiatoday.in/livetv",
  },
  {
    id: "trt-world",
    name: "TRT World",
    region: "mena",
    regionLabel: "MENA / Global",
    lang: "en",
    category: "global",
    channelId: "UC7fWeaHhqgM4Ry-RMpM2YYw",
    watchUrl: "https://www.trtworld.com/live",
  },
  {
    id: "aljazeera-ar",
    name: "Al Jazeera Arabic",
    region: "mena",
    regionLabel: "MENA",
    lang: "ar",
    category: "regional",
    channelId: "UCfiwzLy-8yKzIbsmZTzxDgw",
    fallbackVideoId: "bNyUyrR0PHo",
    watchUrl: "https://www.aljazeera.net/live",
  },
  {
    id: "alarabiya",
    name: "Al Arabiya Live",
    region: "mena",
    regionLabel: "MENA",
    lang: "ar",
    category: "regional",
    fallbackVideoId: "n7eQejkXbnM",
    watchUrl: "https://www.alarabiya.net/live-stream",
  },
  {
    id: "asharq",
    name: "Asharq Bloomberg AR",
    region: "mena",
    regionLabel: "MENA Markets",
    lang: "ar",
    category: "markets",
    fallbackVideoId: "f6VpkfV7m4Y",
    watchUrl: "https://asharqbusiness.com/live/",
  },
  {
    id: "iran-intl",
    name: "Iran International",
    region: "mena",
    regionLabel: "MENA",
    lang: "fa",
    category: "regional",
    fallbackVideoId: "5JDxjsAVaGk",
    watchUrl: "https://www.iranintl.com/live",
  },
  {
    id: "france24-fr",
    name: "France 24 Français",
    region: "eu",
    regionLabel: "Europe",
    lang: "fr",
    category: "regional",
    channelId: "UCCCPCZNChQdGa9EkATeye4g",
    fallbackVideoId: "l8PMl7tUDIE",
    watchUrl: "https://www.france24.com/fr/direct",
  },
  {
    id: "euronews-fr",
    name: "Euronews Français",
    region: "eu",
    regionLabel: "Europe",
    lang: "fr",
    category: "regional",
    fallbackVideoId: "NiRIbKwAejk",
    watchUrl: "https://fr.euronews.com/live",
  },
  {
    id: "welt-de",
    name: "WELT News DE",
    region: "eu",
    regionLabel: "Europe",
    lang: "de",
    category: "regional",
    channelId: "UCZMsvbAhhRblVGXmEXW8TSA",
    watchUrl: "https://www.welt.de/tv-programm-live-stream/",
  },
  {
    id: "euronews-gr",
    name: "Euronews Greek",
    region: "eu",
    regionLabel: "Europe",
    lang: "el",
    category: "regional",
    channelId: "UC8HJZNfDPoySgW9DN3YGNaA",
    watchUrl: "https://gr.euronews.com/live",
  },
  {
    id: "africanews",
    name: "Africanews Live",
    region: "africa",
    regionLabel: "Africa",
    lang: "en",
    category: "regional",
    channelId: "UC1_E8NeF5QHY2dtdLRBCCLA",
    watchUrl: "https://www.africanews.com/live/",
  },
];

export const CURATED_LIVE_STREAMS: readonly LiveNewsStream[] = RAW_STREAMS.map(
  (s) => {
    const cleanChannel =
      s.channelId && /^UC[A-Za-z0-9_-]{18,28}$/.test(s.channelId)
        ? s.channelId
        : undefined;
    return {
      ...s,
      channelId: cleanChannel,
      embedUrl: buildEmbedUrl(s.fallbackVideoId, cleanChannel),
    };
  },
);

export const LANGUAGE_LABELS: Record<string, string> = {
  en: "English",
  es: "Español",
  fr: "Français",
  de: "Deutsch",
  ru: "Русский",
  zh: "中文",
  ko: "한국어",
  tr: "Türkçe",
  ar: "العربية",
  pt: "Português",
  ja: "日本語",
  it: "Italiano",
  nl: "Nederlands",
  uk: "Українська",
  pl: "Polski",
  el: "Ελληνικά",
  fa: "فارسی",
  hi: "हिन्दी",
  sv: "Svenska",
  ro: "Română",
  hu: "Magyar",
  cs: "Čeština",
  vi: "Tiếng Việt",
  th: "ไทย",
  id: "Bahasa",
};

export function formatLanguageLabel(code: string): string {
  const clean = (code || "en").trim().toLowerCase();
  return LANGUAGE_LABELS[clean] || clean.toUpperCase();
}
