package onchain

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"strconv"
	"strings"
)

const (
	WENMiningOracleWindowDomain = "LV1-WINDOW-REPORT\x00\x01" // 19B matching oracle.rs:68
	WENMiningMaxQuorumDriftBps  = uint64(4)
	WENMiningMaxClockBoundUs    = uint32(250_000)
	WENMiningMaxOraclePriceP2   = uint64(2_000_000_000_000_000)
	WENMiningOracleReportBytes  = 103

	Ed25519ProgramID     = "Ed25519SigVerify111111111111111111111111111"
	SysvarInstructionsID = "Sysvar1nstructions1111111111111111111111111"
)

// WENMiningPriceWindowReport mirrors lean_v1::oracle::PriceWindowReport (103B packed LE).
type WENMiningPriceWindowReport struct {
	Slot            uint64
	Phase           uint8
	Recorder        uint8
	PricesP2        [7]uint64
	ValidMask       uint8
	WindowDigest    [32]byte
	MaxClockBoundUs uint32
}

// WENMiningOracleReportInner matches the JSON "report" field inside wen-lean-recorder-report/1.
type WENMiningOracleReportInner struct {
	Slot            string   `json:"slot"`
	Phase           uint8    `json:"phase"`
	Recorder        uint8    `json:"recorder"`
	PricesP2        []string `json:"pricesP2"`
	ValidMask       uint8    `json:"validMask"`
	WindowDigest    string   `json:"windowDigest"`
	MaxClockBoundUs uint32   `json:"maxClockBoundUs"`
}

// WENMiningOracleReportPayload mirrors GET /v1/oracle/report/{slot}/{phase} (`wen-lean-recorder-report/1`).
type WENMiningOracleReportPayload struct {
	Schema         string                     `json:"schema,omitempty"`
	RecorderIndex  uint8                      `json:"recorderIndex"`
	RecorderPubkey string                     `json:"recorderPubkey"`
	Report         WENMiningOracleReportInner `json:"report"`
	SignatureHex   string                     `json:"signatureHex"`
}

// WENMiningVerifiedOracleReport holds a cryptographically verified report ready for SubmitPriceWindow (Tag 8).
type WENMiningVerifiedOracleReport struct {
	Report         WENMiningPriceWindowReport
	RecorderPubkey [32]byte
	Digest         [32]byte
	Signature      [64]byte
	MedianP2       uint64
}

// EncodeWENMiningPriceWindowReport serializes r into the canonical 103-byte payload matching oracle.rs:31-41.
func EncodeWENMiningPriceWindowReport(r WENMiningPriceWindowReport) [WENMiningOracleReportBytes]byte {
	var out [WENMiningOracleReportBytes]byte
	binary.LittleEndian.PutUint64(out[0:8], r.Slot)
	out[8] = r.Phase
	out[9] = r.Recorder
	off := 10
	for i := 0; i < 7; i++ {
		binary.LittleEndian.PutUint64(out[off:off+8], r.PricesP2[i])
		off += 8
	}
	out[66] = r.ValidMask
	copy(out[67:99], r.WindowDigest[:])
	binary.LittleEndian.PutUint32(out[99:103], r.MaxClockBoundUs)
	return out
}

// WENMiningWindowReportDigest computes SHA-256(domain[19] || program[32] || ledger[32] || report[103]).
func WENMiningWindowReportDigest(program, ledger [32]byte, r WENMiningPriceWindowReport) [32]byte {
	enc := EncodeWENMiningPriceWindowReport(r)
	h := sha256.New()
	h.Write([]byte(WENMiningOracleWindowDomain))
	h.Write(program[:])
	h.Write(ledger[:])
	h.Write(enc[:])
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

// WENMiningReportMedianP2 returns the middle sample sorted(PricesP2)[3].
func WENMiningReportMedianP2(prices [7]uint64) uint64 {
	cp := prices
	slices.Sort(cp[:])
	return cp[3]
}

// WENMiningOraclePricesAgree checks 4 bps pairwise agreement without uint64 overflow.
func WENMiningOraclePricesAgree(a, b uint64) bool {
	if a == 0 || b == 0 {
		return false
	}
	lo, hi := a, b
	if hi < lo {
		lo, hi = b, a
	}
	hiDiff, loDiff := bits.Mul64(hi-lo, 10_000)
	hiBound, loBound := bits.Mul64(lo, WENMiningMaxQuorumDriftBps)
	if hiDiff != hiBound {
		return hiDiff < hiBound
	}
	return loDiff <= loBound
}

// VerifyWENMiningWindowReport validates bounds, authoritative Runtime recorder key, and Ed25519 signature.
func VerifyWENMiningWindowReport(
	program, ledger [32]byte,
	rtRecorders [3][32]byte,
	payload WENMiningOracleReportPayload,
) (WENMiningVerifiedOracleReport, error) {
	if payload.Report.Phase > 1 {
		return WENMiningVerifiedOracleReport{}, fmt.Errorf("invalid oracle report phase %d", payload.Report.Phase)
	}
	if payload.Report.Recorder >= 3 {
		return WENMiningVerifiedOracleReport{}, fmt.Errorf("invalid oracle recorder index %d", payload.Report.Recorder)
	}
	if payload.RecorderIndex != payload.Report.Recorder {
		return WENMiningVerifiedOracleReport{}, fmt.Errorf("oracle recorderIndex %d != report.recorder %d", payload.RecorderIndex, payload.Report.Recorder)
	}
	if payload.Report.ValidMask != 0x7f {
		return WENMiningVerifiedOracleReport{}, fmt.Errorf("invalid oracle validMask 0x%02x (want 0x7f)", payload.Report.ValidMask)
	}
	if payload.Report.MaxClockBoundUs > WENMiningMaxClockBoundUs {
		return WENMiningVerifiedOracleReport{}, fmt.Errorf("oracle maxClockBoundUs %d exceeds %d", payload.Report.MaxClockBoundUs, WENMiningMaxClockBoundUs)
	}
	slot, err := strconv.ParseUint(strings.TrimSpace(payload.Report.Slot), 10, 64)
	if err != nil {
		return WENMiningVerifiedOracleReport{}, fmt.Errorf("invalid oracle report slot: %w", err)
	}
	if len(payload.Report.PricesP2) != 7 {
		return WENMiningVerifiedOracleReport{}, fmt.Errorf("oracle report pricesP2 length %d != 7", len(payload.Report.PricesP2))
	}
	var prices [7]uint64
	for i, s := range payload.Report.PricesP2 {
		v, pErr := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
		if pErr != nil || v == 0 || v > WENMiningMaxOraclePriceP2 {
			return WENMiningVerifiedOracleReport{}, fmt.Errorf("oracle pricesP2[%d] out of bounds", i)
		}
		prices[i] = v
	}
	digBytes, err := hex.DecodeString(strings.TrimSpace(payload.Report.WindowDigest))
	if err != nil || len(digBytes) != 32 {
		return WENMiningVerifiedOracleReport{}, errors.New("invalid oracle windowDigest hex")
	}
	var winDigest [32]byte
	copy(winDigest[:], digBytes)
	if winDigest == [32]byte{} {
		return WENMiningVerifiedOracleReport{}, errors.New("oracle windowDigest cannot be zero")
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(payload.SignatureHex))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return WENMiningVerifiedOracleReport{}, errors.New("invalid oracle signatureHex")
	}
	var sig [64]byte
	copy(sig[:], sigBytes)

	pkRaw, err := Key(strings.TrimSpace(payload.RecorderPubkey))
	if err != nil {
		return WENMiningVerifiedOracleReport{}, fmt.Errorf("invalid oracle recorderPubkey: %w", err)
	}
	var pk [32]byte
	copy(pk[:], pkRaw)
	expectedPK := rtRecorders[payload.Report.Recorder]
	if expectedPK == [32]byte{} || pk != expectedPK {
		return WENMiningVerifiedOracleReport{}, errors.New("oracle recorderPubkey does not match on-chain Runtime recorder")
	}

	report := WENMiningPriceWindowReport{
		Slot:            slot,
		Phase:           payload.Report.Phase,
		Recorder:        payload.Report.Recorder,
		PricesP2:        prices,
		ValidMask:       payload.Report.ValidMask,
		WindowDigest:    winDigest,
		MaxClockBoundUs: payload.Report.MaxClockBoundUs,
	}
	digest := WENMiningWindowReportDigest(program, ledger, report)
	if !ed25519.Verify(pk[:], digest[:], sig[:]) {
		return WENMiningVerifiedOracleReport{}, errors.New("oracle report Ed25519 signature verification failed")
	}
	return WENMiningVerifiedOracleReport{
		Report:         report,
		RecorderPubkey: pk,
		Digest:         digest,
		Signature:      sig,
		MedianP2:       WENMiningReportMedianP2(prices),
	}, nil
}

// SelectMaximalOracleClique selects the largest pairwise-agreeing subset (within 4 bps),
// breaking size ties by smallest spread and preferring agreement with any existing on-chain votes.
func SelectMaximalOracleClique(reports []WENMiningVerifiedOracleReport, existing *WENMiningWindowVotes) []WENMiningVerifiedOracleReport {
	byIdx := make(map[uint8]WENMiningVerifiedOracleReport, 3)
	for _, r := range reports {
		if r.Report.Recorder < 3 {
			byIdx[r.Report.Recorder] = r
		}
	}
	uniq := make([]WENMiningVerifiedOracleReport, 0, len(byIdx))
	for i := uint8(0); i < 3; i++ {
		if r, ok := byIdx[i]; ok {
			uniq = append(uniq, r)
		}
	}
	if len(uniq) <= 1 {
		return uniq
	}

	var best []WENMiningVerifiedOracleReport
	bestAgreeOnchain := -1
	bestSpreadHi := uint64(0)
	bestSpreadLo := uint64(1)

	n := len(uniq)
	for mask := 1; mask < (1 << n); mask++ {
		var sub []WENMiningVerifiedOracleReport
		for i := 0; i < n; i++ {
			if mask&(1<<i) != 0 {
				sub = append(sub, uniq[i])
			}
		}
		valid := true
		lo, hi := sub[0].MedianP2, sub[0].MedianP2
		for i := 0; i < len(sub) && valid; i++ {
			if sub[i].MedianP2 < lo {
				lo = sub[i].MedianP2
			}
			if sub[i].MedianP2 > hi {
				hi = sub[i].MedianP2
			}
			for j := i + 1; j < len(sub); j++ {
				if !WENMiningOraclePricesAgree(sub[i].MedianP2, sub[j].MedianP2) {
					valid = false
					break
				}
			}
		}
		if !valid {
			continue
		}
		// Must also agree with any already committed on-chain vote when quorum isn't finalized yet.
		agreeOnchain := 0
		if existing != nil {
			for bit := uint8(0); bit < 3; bit++ {
				if existing.VotedMask&(1<<bit) != 0 && existing.Medians[bit] > 0 {
					for _, cand := range sub {
						if WENMiningOraclePricesAgree(cand.MedianP2, existing.Medians[bit]) {
							agreeOnchain++
							break
						}
					}
				}
			}
		}
		spreadDiff := hi - lo
		better := false
		if len(sub) != len(best) {
			better = len(sub) > len(best)
		} else if agreeOnchain != bestAgreeOnchain {
			better = agreeOnchain > bestAgreeOnchain
		} else {
			// Compare spreadDiff/lo < bestSpreadHi/bestSpreadLo without overflow.
			h1, l1 := bits.Mul64(spreadDiff, bestSpreadLo)
			h2, l2 := bits.Mul64(bestSpreadHi, lo)
			better = h1 < h2 || (h1 == h2 && l1 < l2)
		}
		if better {
			best = sub
			bestAgreeOnchain = agreeOnchain
			bestSpreadHi = spreadDiff
			bestSpreadLo = lo
		}
	}
	return best
}

// BuildEd25519VerifyIxData builds the exact 144-byte inline Ed25519 precompile ix payload matching oracle.rs:74-92.
func BuildEd25519VerifyIxData(pubkey [32]byte, digest [32]byte, sig [64]byte) [144]byte {
	var data [144]byte
	// num_sigs=1, pad=0, sig_off=16, sig_ix=0xFFFF, pk_off=80, pk_ix=0xFFFF, msg_off=112, msg_len=32, msg_ix=0xFFFF
	hdr := [16]byte{1, 0, 16, 0, 255, 255, 80, 0, 255, 255, 112, 0, 32, 0, 255, 255}
	copy(data[0:16], hdr[:])
	copy(data[16:80], sig[:])
	copy(data[80:112], pubkey[:])
	copy(data[112:144], digest[:])
	return data
}
