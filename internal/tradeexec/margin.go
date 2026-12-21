package tradeexec

import (
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
)

func (hl *HyperliquidAdapter) CachedWebData(id, ref string) *hyperliquid.UserStreamEvent {
	hl.hlUserStreamsMu.Lock()
	r := hl.hlUserStreams[id+"|mainnet|"+ref]
	hl.hlUserStreamsMu.Unlock()
	if r == nil {
		return nil
	}
	r.mu.Lock()
	ev := r.lastWebData2
	r.mu.Unlock()
	return ev
}
func (lt *LighterAdapter) CachedAccountAll(id, ref string) *lighter.UserWSEvent {
	lt.lighterUserStreamsMu.Lock()
	r := lt.lighterUserStreams[id+"|mainnet|"+ref]
	lt.lighterUserStreamsMu.Unlock()
	if r == nil {
		return nil
	}
	r.mu.Lock()
	ev := r.lastAccountAll
	r.mu.Unlock()
	return ev
}
