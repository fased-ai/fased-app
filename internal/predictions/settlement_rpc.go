package predictions

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type polygonRead struct {
	Method  string `json:"method"`
	Params  []any  `json:"params"`
	ID      int    `json:"id"`
	Version string `json:"jsonrpc"`
}

// Require exactly one answer per request, including the network check.
func (c *PolymarketClient) polygonRead(ctx context.Context, calls ...polygonRead) ([]json.RawMessage, error) {
	calls = append([]polygonRead{{Method: "eth_chainId", Params: []any{}}}, calls...)
	for i := range calls {
		calls[i].ID = i + 1
		calls[i].Version = "2.0"
	}
	body, e := json.Marshal(calls)
	if e != nil {
		return nil, e
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, PolygonDefaultPublicRPC, bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", "application/json")
	res, e := c.httpClient.Do(req)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	var replies []struct {
		ID            int
		Result, Error json.RawMessage
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if e != nil || len(raw) >= 1<<20 || res.StatusCode != 200 || json.Unmarshal(raw, &replies) != nil || len(replies) != len(calls) {
		return nil, errSettlement
	}
	out := make([]json.RawMessage, len(calls))
	for _, r := range replies {
		if r.ID < 1 || r.ID > len(out) || r.Error != nil || r.Result == nil || out[r.ID-1] != nil {
			return nil, errSettlement
		}
		out[r.ID-1] = r.Result
	}
	if string(out[0]) != `"0x89"` {
		return nil, errSettlement
	}
	return out[1:], nil
}

func (c *PolymarketClient) VenueBalance(ctx context.Context, maker, exchange, token, side string) (int64, uint64, error) {
	calls := []polygonRead{{Method: "eth_blockNumber", Params: []any{}}}
	add := func(to, data string) {
		calls = append(calls, polygonRead{Method: "eth_call", Params: []any{map[string]string{"to": to, "data": data}, "latest"}})
	}
	switch side {
	case "buy":
		add(PolygonPUSD, encodeBalanceOfCalldata(maker))
		add(PolygonPUSD, encodeAllowanceCalldata(maker, exchange))
	case "sell":
		id, ok := new(big.Int).SetString(token, 10)
		if !ok || id.Sign() <= 0 || id.BitLen() > 256 {
			return 0, 0, errFunds
		}
		contract := PolygonCTF
		if strings.EqualFold(exchange, venuecrypto.PositionExchange) {
			contract = venuecrypto.PositionManager
		}
		add(contract, "0x00fdd58e"+padAddress32Hex(maker)+fmt.Sprintf("%064x", id))
	default:
		return 0, 0, errFunds
	}
	out, e := c.polygonRead(ctx, calls...)
	if e != nil {
		return 0, 0, e
	}
	var value string
	if json.Unmarshal(out[0], &value) != nil || !strings.HasPrefix(value, "0x") {
		return 0, 0, errFunds
	}
	block, e := strconv.ParseUint(value[2:], 16, 63)
	if e != nil {
		return 0, 0, errFunds
	}
	limit := int64(1 << 53)
	for _, raw := range out[1:] {
		if json.Unmarshal(raw, &value) != nil || !validWord(value) {
			return 0, 0, errFunds
		}
		n, _ := new(big.Int).SetString(value[2:], 16)
		if n.IsInt64() {
			limit = min(limit, n.Int64())
		}
	}
	return limit, block, nil
}

func validWord(v string) bool {
	if len(v) != 66 || !strings.HasPrefix(v, "0x") {
		return false
	}
	_, e := hex.DecodeString(v[2:])
	return e == nil
}

var orderFilledTopic = fmt.Sprintf("0x%x", venuecrypto.Keccak256([]byte("OrderFilled(bytes32,address,address,uint8,uint256,uint256,uint256,uint256,bytes32,bytes32)")))

type venueHold struct {
	r               OrderRecord
	maker, exchange string
	first           uint64
}

func (c *PolymarketClient) finalFills(ctx context.Context, h venueHold) ([]venueFill, error) {
	r := h.r
	topics := []string{orderFilledTopic, r.OrderHash, "0x" + padAddress32Hex(h.maker)}
	filter := map[string]any{"address": h.exchange, "fromBlock": fmt.Sprintf("0x%x", h.first), "toBlock": "finalized", "topics": topics}
	out, e := c.polygonRead(ctx, polygonRead{Method: "eth_getLogs", Params: []any{filter}})
	if e != nil {
		return nil, e
	}
	var logs []struct {
		Topics                                                []string
		Address, TransactionHash, LogIndex, Data, BlockNumber string
		Removed                                               *bool
	}
	if json.Unmarshal(out[0], &logs) != nil || len(logs) == 0 {
		return nil, errSettlement
	}
	// Log indices are block-wide. A transaction can emit several logs
	// but can appear in only one finalized block.
	seen := make(map[[2]uint64]bool, len(logs))
	blocks := make(map[string]uint64)
	var fills []venueFill
	for _, log := range logs {
		if log.Removed == nil || *log.Removed || !strings.EqualFold(log.Address, h.exchange) || !validWord(log.TransactionHash) || len(log.Topics) != 4 || !validWord(log.Topics[3]) || len(log.Data) != 2+7*64 || !strings.HasPrefix(log.Data, "0x") {
			return nil, errSettlement
		}
		for i, v := range topics {
			if !strings.EqualFold(v, log.Topics[i]) {
				return nil, errSettlement
			}
		}
		block, e := strconv.ParseUint(log.BlockNumber, 0, 63)
		if e != nil || block < h.first {
			return nil, errSettlement
		}
		idx, e := strconv.ParseUint(log.LogIndex, 0, 63)
		if e != nil {
			return nil, errSettlement
		}
		tx := strings.ToLower(log.TransactionHash)
		key := [2]uint64{block, idx}
		if prior, ok := blocks[tx]; (ok && prior != block) || seen[key] || tx == "0x"+strings.Repeat("0", 64) {
			return nil, errSettlement
		}
		seen[key], blocks[tx] = true, block
		data, e := hex.DecodeString(log.Data[2:])
		if e != nil {
			return nil, errSettlement
		}
		word := func(i int) *big.Int { return new(big.Int).SetBytes(data[32*i : 32*i+32]) }
		if word(1).String() != r.TokenID || !word(2).IsInt64() || !word(3).IsInt64() || !word(4).IsInt64() {
			return nil, errSettlement
		}
		f := venueFill{Tx: tx, Index: int64(idx), Cash: word(2).Int64(), Shares: word(3).Int64(), Fee: word(4).Int64()}
		if r.Side == "sell" && word(0).String() == "1" {
			f.Cash, f.Shares = f.Shares, f.Cash
		} else if r.Side != "buy" || word(0).Sign() != 0 {
			return nil, errSettlement
		}
		price, ok := new(big.Rat).SetString(strconv.FormatFloat(r.LimitPrice, 'f', -1, 64))
		if !ok || f.Shares <= 0 {
			return nil, errSettlement
		}
		cmp := big.NewRat(f.Cash, f.Shares).Cmp(price)
		if r.Side == "sell" && cmp < 0 || r.Side == "buy" && cmp > 0 {
			return nil, errSettlement
		}
		fills = append(fills, f)
	}
	return fills, nil
}

// A terminal CLOB match is not proof of settlement. Retry reads even after a
// restart, independently of the pending order list. Never replay submission.
func (s *Store) ReconcileVenue(ctx context.Context, c *PolymarketClient, wallet, signer string) error {
	rows, e := s.db.QueryContext(ctx, `SELECT h.id,o.status,o.payload_json,h.maker,h.exchange,h.first_block FROM polygon_holds h JOIN polymarket_orders o ON h.id=o.id
 WHERE h.settled=0 AND json_extract(o.payload_json,'$.walletId')=? AND o.status IN ('cancelled','filled_live','partially_filled_cancelled')`, wallet)
	if e != nil {
		return e
	}
	defer rows.Close()
	var pending []venueHold
	for rows.Next() {
		var h venueHold
		var id, status, raw string
		if e = rows.Scan(&id, &status, &raw, &h.maker, &h.exchange, &h.first); e != nil {
			return e
		}
		if json.Unmarshal([]byte(raw), &h.r) != nil || h.r.ID != id || h.r.Status != status || h.first == 0 || !strings.EqualFold(h.r.SignerAddress, signer) || !validWord(h.r.OrderHash) || !strings.EqualFold(h.r.OrderHash, h.r.VenueOrderID) {
			return errSettlement
		}
		pending = append(pending, h)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	var result error
	for _, h := range pending {
		var fills []venueFill
		if h.r.Status != "cancelled" {
			fills, e = c.finalFills(ctx, h)
			if e != nil {
				result = errors.Join(result, e)
				continue
			}
		}
		if e = s.settle(ctx, h, fills); e != nil {
			result = errors.Join(result, e)
		}
	}
	return result
}
