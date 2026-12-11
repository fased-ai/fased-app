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

function ringToPath(coords: [number, number][]): string {
  if (coords.length === 0) return "";
  return (
    coords
      .map(([lon, lat], idx) => {
        const [x, y] = projectLatLon(lat, lon);
        return `${idx === 0 ? "M" : "L"}${x},${y}`;
      })
      .join(" ") + " Z"
  );
}

// Simplified Natural Earth continent/region outlines ([lon, lat] rings) for zero-dependency offline vector rendering.
const LANDMASS_RINGS: { id: string; coords: [number, number][] }[] = [
  {
    id: "north-america",
    coords: [
      [-168, 66],
      [-162, 70],
      [-140, 70],
      [-124, 70],
      [-95, 69],
      [-79, 63],
      [-64, 59],
      [-55, 52],
      [-65, 44],
      [-70, 41],
      [-76, 35],
      [-81, 25],
      [-84, 30],
      [-90, 29],
      [-97, 26],
      [-96, 19],
      [-87, 21],
      [-83, 10],
      [-78, 8],
      [-84, 9],
      [-92, 15],
      [-105, 20],
      [-110, 24],
      [-117, 32],
      [-124, 41],
      [-125, 49],
      [-136, 58],
      [-152, 60],
      [-164, 55],
    ],
  },
  {
    id: "greenland",
    coords: [
      [-44, 60],
      [-20, 70],
      [-18, 81],
      [-52, 82],
      [-70, 76],
      [-54, 66],
    ],
  },
  {
    id: "south-america",
    coords: [
      [-78, 9],
      [-71, 12],
      [-62, 10],
      [-50, 1],
      [-35, -6],
      [-38, -14],
      [-43, -23],
      [-53, -34],
      [-65, -42],
      [-68, -54],
      [-74, -52],
      [-72, -36],
      [-71, -18],
      [-81, -5],
      [-79, 2],
    ],
  },
  {
    id: "uk-ireland",
    coords: [
      [-6, 50],
      [2, 51],
      [-2, 58],
      [-7, 57],
      [-10, 52],
    ],
  },
  {
    id: "europe",
    coords: [
      [-9, 37],
      [-9, 43],
      [-2, 43],
      [-4, 48],
      [3, 51],
      [8, 54],
      [10, 57],
      [6, 61],
      [15, 68],
      [28, 71],
      [32, 69],
      [29, 60],
      [22, 60],
      [20, 55],
      [14, 54],
      [24, 54],
      [30, 46],
      [28, 41],
      [23, 37],
      [19, 40],
      [14, 45],
      [16, 40],
      [12, 41],
      [8, 44],
      [3, 42],
      [-5, 36],
    ],
  },
  {
    id: "africa",
    coords: [
      [-17, 15],
      [-13, 28],
      [-6, 36],
      [10, 37],
      [12, 33],
      [25, 32],
      [33, 31],
      [35, 24],
      [43, 12],
      [51, 12],
      [49, 5],
      [41, -2],
      [40, -15],
      [35, -24],
      [28, -33],
      [18, -34],
      [14, -22],
      [12, -6],
      [9, 4],
      [2, 6],
      [-8, 5],
      [-16, 11],
    ],
  },
  {
    id: "madagascar",
    coords: [
      [49, -12],
      [50, -18],
      [46, -25],
      [44, -24],
      [44, -17],
    ],
  },
  {
    id: "eurasia",
    coords: [
      [28, 41],
      [36, 41],
      [41, 41],
      [38, 45],
      [30, 46],
      [32, 69],
      [45, 68],
      [68, 72],
      [105, 76],
      [140, 73],
      [172, 66],
      [162, 56],
      [142, 54],
      [135, 44],
      [129, 35],
      [124, 40],
      [121, 31],
      [117, 23],
      [109, 20],
      [109, 12],
      [103, 2],
      [99, 8],
      [96, 16],
      [88, 22],
      [80, 8],
      [73, 19],
      [67, 25],
      [57, 26],
      [59, 22],
      [53, 16],
      [44, 13],
      [36, 28],
      [35, 36],
      [27, 37],
    ],
  },
  {
    id: "japan",
    coords: [
      [130, 31],
      [136, 34],
      [141, 36],
      [145, 44],
      [141, 45],
      [139, 38],
      [131, 34],
    ],
  },
  {
    id: "taiwan-philippines",
    coords: [
      [120, 22],
      [122, 25],
      [122, 22],
    ],
  },
  {
    id: "philippines",
    coords: [
      [120, 18],
      [123, 15],
      [126, 7],
      [122, 7],
      [120, 14],
    ],
  },
  {
    id: "indonesia-sumatra-java",
    coords: [
      [95, 5],
      [105, -6],
      [115, -8],
      [114, -9],
      [103, -6],
      [95, 2],
    ],
  },
  {
    id: "borneo",
    coords: [
      [109, 2],
      [118, 6],
      [119, -3],
      [111, -3],
    ],
  },
  {
    id: "australia",
    coords: [
      [114, -22],
      [122, -17],
      [131, -12],
      [136, -12],
      [142, -11],
      [146, -18],
      [153, -27],
      [150, -37],
      [141, -38],
      [131, -32],
      [115, -34],
      [113, -26],
    ],
  },
  {
    id: "new-zealand",
    coords: [
      [173, -35],
      [178, -38],
      [172, -44],
      [167, -46],
      [171, -41],
    ],
  },
];

export const LANDMASS_PATHS = LANDMASS_RINGS.map((r) => ({
  id: r.id,
  d: ringToPath(r.coords),
}));

export function corridorToPath(points: [number, number][]): string {
  return points
    .map(([lat, lon], idx) => {
      const [x, y] = projectLatLon(lat, lon);
      return `${idx === 0 ? "M" : "L"}${x},${y}`;
    })
    .join(" ");
}
