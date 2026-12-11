import { describe, expect, it } from "vitest";
import {
  cleanDisplayTicker,
  isLiveTradableVenue,
  isPaperReferenceVenue,
  venueMatchesScope,
} from "./unified-markets";

describe("unified-markets helpers", () => {
  it("strips HIP-3 xyz: and contract suffixes cleanly", () => {
    expect(cleanDisplayTicker("xyz:SP500")).toBe("SP500");
    expect(cleanDisplayTicker("xyz:NVDA")).toBe("NVDA");
    expect(cleanDisplayTicker("xyz:GOLD")).toBe("GOLD");
    expect(cleanDisplayTicker("xyz:CL")).toBe("USOIL");
    expect(cleanDisplayTicker("xyz:XYZ100")).toBe("NDQ100");
    expect(cleanDisplayTicker("xyz:BRENTOIL")).toBe("BRENT");
    expect(cleanDisplayTicker("BTC-PERP")).toBe("BTC");
    expect(cleanDisplayTicker("ETH-USDC")).toBe("ETH");
    expect(cleanDisplayTicker("SOL/USDC")).toBe("SOL");
    expect(cleanDisplayTicker("kPEPE")).toBe("kPEPE");
    expect(cleanDisplayTicker("xyz:SP500", "xyz:SP500")).toBe("SP500");
  });

  it("classifies live tradable vs paper/reference venues", () => {
    expect(isLiveTradableVenue("hyperliquid")).toBe(true);
    expect(isLiveTradableVenue("lighter")).toBe(true);
    expect(isLiveTradableVenue("solana")).toBe(true);
    expect(isLiveTradableVenue("binance")).toBe(false);
    expect(isPaperReferenceVenue("binance")).toBe(true);
    expect(isPaperReferenceVenue("yahoo")).toBe(true);
    expect(isPaperReferenceVenue("hyperliquid")).toBe(false);
  });

  it("matches venue scopes accurately", () => {
    expect(venueMatchesScope("hyperliquid", "all")).toBe(true);
    expect(venueMatchesScope("hyperliquid", "hyperliquid")).toBe(true);
    expect(venueMatchesScope("lighter", "hyperliquid")).toBe(false);
    expect(venueMatchesScope("lighter", "lighter")).toBe(true);
    expect(venueMatchesScope("solana", "solana")).toBe(true);
    expect(venueMatchesScope("binance", "paper")).toBe(true);
    expect(venueMatchesScope("yahoo", "paper")).toBe(true);
    expect(venueMatchesScope("hyperliquid", "paper")).toBe(false);
  });
});
