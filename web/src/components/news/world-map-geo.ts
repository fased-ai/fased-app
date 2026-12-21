import type { CorrelatedCluster, IntelEvent } from "../../news";

export const MAP_WIDTH = 1000;
export const MAP_HEIGHT = 500;

export function projectLatLon(lat: number, lon: number): [number, number] {
  const clampedLat = Math.max(-82, Math.min(82, lat));
  const clampedLon = Math.max(-180, Math.min(180, lon));
  const x = ((clampedLon + 180) / 360) * MAP_WIDTH;
  const y = ((90 - clampedLat) / 180) * MAP_HEIGHT;
  return [Math.round(x * 10) / 10, Math.round(y * 10) / 10];
}

export type MapRegionPreset = {
  id: string;
  label: string;
  viewBox: [number, number, number, number]; // x, y, w, h
};

export const MAP_REGIONS: MapRegionPreset[] = [
  { id: "global", label: "Global", viewBox: [0, 20, 1000, 445] },
  { id: "na", label: "NA", viewBox: [40, 40, 340, 215] },
  { id: "eu", label: "EU", viewBox: [445, 42, 220, 145] },
  { id: "mena", label: "MENA", viewBox: [530, 130, 195, 130] },
  { id: "apac", label: "APAC", viewBox: [670, 95, 310, 245] },
  { id: "latam", label: "LATAM", viewBox: [175, 195, 250, 250] },
  { id: "africa", label: "Africa", viewBox: [445, 160, 220, 215] },
];

export type StrategicChokepoint = {
  id: string;
  name: string;
  shortName: string;
  lat: number;
  lon: number;
  region: string;
  tickers: string[];
  keywords: string[];
  note: string;
};

export const STRATEGIC_CHOKEPOINTS: StrategicChokepoint[] = [
  {
    id: "hormuz",
    name: "Strait of Hormuz",
    shortName: "Hormuz",
    lat: 26.57,
    lon: 56.25,
    region: "mena",
    tickers: ["OIL", "XAU", "BTC"],
    keywords: [
      "hormuz",
      "iran",
      "persian gulf",
      "tehran",
      "irgc",
      "tanker",
      "oman",
    ],
    note: "~20% of global petroleum & LNG transit",
  },
  {
    id: "bab-el-mandeb",
    name: "Bab el-Mandeb / Red Sea",
    shortName: "Red Sea",
    lat: 12.6,
    lon: 43.35,
    region: "mena",
    tickers: ["OIL", "SPY"],
    keywords: [
      "red sea",
      "houthi",
      "yemen",
      "bab el-mandeb",
      "aden",
      "maritime",
    ],
    note: "Primary Asia–Europe maritime corridor",
  },
  {
    id: "suez",
    name: "Suez Canal",
    shortName: "Suez",
    lat: 30.58,
    lon: 32.27,
    region: "mena",
    tickers: ["OIL", "EUR"],
    keywords: ["suez", "egypt", "canal", "mediterranean", "container"],
    note: "~12% of global seaborne trade",
  },
  {
    id: "taiwan",
    name: "Taiwan Strait",
    shortName: "Taiwan",
    lat: 24.15,
    lon: 119.5,
    region: "apac",
    tickers: ["NVDA", "TSM", "AAPL", "SPY"],
    keywords: ["taiwan", "taipei", "pla", "tsmc", "semiconductor", "strait"],
    note: "Global leading-edge semiconductor hub",
  },
  {
    id: "malacca",
    name: "Strait of Malacca",
    shortName: "Malacca",
    lat: 2.5,
    lon: 101.2,
    region: "apac",
    tickers: ["OIL", "BTC"],
    keywords: ["malacca", "singapore", "south china sea", "asean"],
    note: "Key Indian–Pacific energy artery",
  },
  {
    id: "panama",
    name: "Panama Canal",
    shortName: "Panama",
    lat: 9.08,
    lon: -79.68,
    region: "latam",
    tickers: ["OIL", "SPY"],
    keywords: ["panama", "canal", "shipping"],
    note: "Atlantic–Pacific container & LNG link",
  },
];

// Tactical sea-lane corridors connecting key chokepoints ([lat, lon] waypoints).
export const MARITIME_CORRIDORS: [number, number][][] = [
  [
    [26.57, 56.25],
    [15.0, 58.0],
    [12.6, 43.35],
    [22.0, 38.0],
    [30.58, 32.27],
    [35.5, 18.0],
  ],
  [
    [26.57, 56.25],
    [10.0, 72.0],
    [2.5, 101.2],
    [12.0, 113.0],
    [24.15, 119.5],
  ],
];

export type ChokepointStatus = {
  point: StrategicChokepoint;
  level: "normal" | "elevated" | "critical";
  nearbyEvents: IntelEvent[];
  maxUrgency: number;
};

function haversineKm(
  lat1: number,
  lon1: number,
  lat2: number,
  lon2: number,
): number {
  const toRad = (d: number) => (d * Math.PI) / 180;
  const dLat = toRad(lat2 - lat1);
  const dLon = toRad(lon2 - lon1);
  const a =
    Math.sin(dLat / 2) ** 2 +
    Math.cos(toRad(lat1)) * Math.cos(toRad(lat2)) * Math.sin(dLon / 2) ** 2;
  return 6371 * 2 * Math.atan2(Math.sqrt(a), Math.sqrt(1 - a));
}

export function computeChokepointStatuses(
  events: IntelEvent[],
  clusters: CorrelatedCluster[],
): ChokepointStatus[] {
  return STRATEGIC_CHOKEPOINTS.map((point) => {
    const nearby: IntelEvent[] = [];
    let maxUrgency = 0;
    for (const ev of events) {
      const text = `${ev.title} ${ev.summary ?? ""}`.toLowerCase();
      const kwHit = point.keywords.some((kw) => text.includes(kw));
      const hasCoords = ev.lat !== 0 || ev.lon !== 0;
      const dist = hasCoords
        ? haversineKm(point.lat, point.lon, ev.lat, ev.lon)
        : 99999;
      if (kwHit || dist <= 950) {
        nearby.push(ev);
        if (ev.urgency > maxUrgency) maxUrgency = ev.urgency;
      }
    }
    const nearbyCluster = clusters.some((cl) => {
      const hasCoords = cl.lat !== 0 || cl.lon !== 0;
      const dist = hasCoords
        ? haversineKm(point.lat, point.lon, cl.lat, cl.lon)
        : 99999;
      const topic = cl.topic.toLowerCase();
      return dist <= 1100 || point.keywords.some((kw) => topic.includes(kw));
    });
    let level: "normal" | "elevated" | "critical" = "normal";
    if (
      (nearby.length >= 2 && maxUrgency >= 0.72) ||
      (nearbyCluster && maxUrgency >= 0.78)
    ) {
      level = "critical";
    } else if (nearby.length >= 1 && (maxUrgency >= 0.5 || nearbyCluster)) {
      level = "elevated";
    }
    return {
      point,
      level,
      nearbyEvents: nearby.slice(0, 8),
      maxUrgency,
    };
  });
}

export function corridorToPath(points: [number, number][]): string {
  return points
    .map(([lat, lon], idx) => {
      const [x, y] = projectLatLon(lat, lon);
      return `${idx === 0 ? "M" : "L"}${x},${y}`;
    })
    .join(" ");
}
