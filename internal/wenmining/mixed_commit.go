package wenmining

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/qa8"
)

// Opt in only on a coordinated four-shard Devnet deployment. This local
// scheduling preference confers no exclusivity or transaction authority.
func mixedTaskEnabled(cluster string) bool {
	return cluster == "devnet" && (qa8.Enabled || os.Getenv("FASED_WEN_MIXED_FOUR") == "1")
}

func mixedCommitDelay(walletID string, round uint64) time.Duration {
	h := sha256.Sum256([]byte(fmt.Sprintf("wen/mixed/%d/%s", round, walletID)))
	return time.Millisecond * time.Duration(binary.LittleEndian.Uint32(h[:4])%20000)
}

func mixedTaskBusy(round *onchain.WENMiningRoundAccount, busy map[uint8]bool) map[uint8]bool {
	if round == nil || round.ShardCount != 4 {
		return busy
	}
	if busy == nil {
		busy = make(map[uint8]bool)
	}
	for i := uint8(1); i < 4; i++ {
		busy[i] = true
	}
	return busy
}

// mixedPageRetry only replans a full Wide batch after a finalized failed
// instruction and a fresh finalized nonce read. It grants no signing authority.
// The caller must retain the original budget, wallet, nonces and deadline.
func mixedPageRetry(old, current uint32, failedLeg, attempts int, failedSlot, bankSlot uint64, nonceUsed uint64, remaining time.Duration) bool {
	if attempts < 1 || attempts > 2 || failedSlot == 0 || bankSlot < failedSlot || failedLeg < 0 || failedLeg >= 5 ||
		current <= old || current > onchain.WENMiningMaxPagesPerShard*onchain.WENMiningPageEntries-5 ||
		nonceUsed != 0 || remaining < 5*time.Second {
		return false
	}
	for leg := 0; leg < 5; leg++ {
		if (old+uint32(leg))/onchain.WENMiningPageEntries != (current+uint32(leg))/onchain.WENMiningPageEntries {
			return leg == failedLeg
		}
	}
	return false
}
