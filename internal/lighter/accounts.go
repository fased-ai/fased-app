package lighter

import (
	"cmp"
	"context"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
	"net/url"
	"strconv"
	"strings"
)

// SubAccountSummary represents an account returned by Lighter GET /api/v1/accountsByL1Address.
type SubAccountSummary struct {
	Index               int64   `json:"index"`
	AccountType         int     `json:"accountType"`
	L1Address           string  `json:"l1Address,omitempty"`
	CollateralUSD       float64 `json:"collateralUsd"`
	AvailableBalanceUSD float64 `json:"availableBalanceUsd"`
	PendingOrderCount   int     `json:"pendingOrderCount,omitempty"`
	Status              int     `json:"status"`
	AccountTradingMode  int     `json:"accountTradingMode,omitempty"`
}

// L1LookupResult returns Lighter accounts discovered for a given L1 Ethereum address.
type L1LookupResult struct {
	Network     string              `json:"network"`
	ChainID     uint32              `json:"chainId"`
	L1Address   string              `json:"l1Address"`
	SubAccounts []SubAccountSummary `json:"subAccounts"`
}

// APIKeyInfo mirrors a single entry from Lighter GET /api/v1/apikeys.
type APIKeyInfo struct {
	AccountIndex int64  `json:"accountIndex"`
	ApiKeyIndex  uint8  `json:"apiKeyIndex"`
	Nonce        int64  `json:"nonce"`
	PublicKey    string `json:"publicKey"`
	KeyType      uint8  `json:"keyType"`
}

func (c *Client) LookupAddress(ctx context.Context, canonAddr string) (L1LookupResult, error) {
	netNorm := c.Network()
	chainID, err := venuecrypto.LighterChainIDForNetwork(netNorm)
	if err != nil {
		return L1LookupResult{}, err
	}
	var raw struct {
		L1Address   string `json:"l1_address"`
		SubAccounts []struct {
			Index              int64  `json:"index"`
			AccountType        int    `json:"account_type"`
			L1Address          string `json:"l1_address"`
			Collateral         string `json:"collateral"`
			AvailableBalance   string `json:"available_balance"`
			PendingOrderCount  int    `json:"pending_order_count"`
			Status             int    `json:"status"`
			AccountTradingMode int    `json:"account_trading_mode"`
		} `json:"sub_accounts"`
	}
	q := url.Values{}
	q.Set("l1_address", canonAddr)
	if err := c.getJSON(ctx, "/api/v1/accountsByL1Address", q, "", &raw); err != nil {
		errLower := strings.ToLower(err.Error())
		if strings.Contains(errLower, "21100") || strings.Contains(errLower, "account not found") {
			return L1LookupResult{
				Network:     netNorm,
				ChainID:     chainID,
				L1Address:   canonAddr,
				SubAccounts: []SubAccountSummary{},
			}, nil
		}
		return L1LookupResult{}, err
	}
	subs := make([]SubAccountSummary, 0, len(raw.SubAccounts))
	for _, item := range raw.SubAccounts {
		col, _ := strconv.ParseFloat(strings.TrimSpace(item.Collateral), 64)
		avail, _ := strconv.ParseFloat(strings.TrimSpace(item.AvailableBalance), 64)
		if avail == 0 && strings.TrimSpace(item.AvailableBalance) == "" && col > 0 {
			avail = col
		}
		subs = append(subs, SubAccountSummary{
			Index:               item.Index,
			AccountType:         item.AccountType,
			L1Address:           cmp.Or(item.L1Address, canonAddr),
			CollateralUSD:       col,
			AvailableBalanceUSD: avail,
			PendingOrderCount:   item.PendingOrderCount,
			Status:              item.Status,
			AccountTradingMode:  item.AccountTradingMode,
		})
	}
	return L1LookupResult{
		Network:     netNorm,
		ChainID:     chainID,
		L1Address:   cmp.Or(raw.L1Address, canonAddr),
		SubAccounts: subs,
	}, nil
}

func (c *Client) APIKeys(ctx context.Context, accountIndex int64) ([]APIKeyInfo, error) {
	var raw struct {
		ApiKeys []struct {
			AccountIndex int64  `json:"account_index"`
			ApiKeyIndex  uint8  `json:"api_key_index"`
			Nonce        int64  `json:"nonce"`
			PublicKey    string `json:"public_key"`
			KeyType      uint8  `json:"key_type"`
		} `json:"api_keys"`
	}
	q := url.Values{}
	q.Set("account_index", strconv.FormatInt(accountIndex, 10))
	if err := c.getJSON(ctx, "/api/v1/apikeys", q, "", &raw); err != nil {
		return nil, err
	}
	out := make([]APIKeyInfo, 0, len(raw.ApiKeys))
	for _, k := range raw.ApiKeys {
		out = append(out, APIKeyInfo{
			AccountIndex: k.AccountIndex,
			ApiKeyIndex:  k.ApiKeyIndex,
			Nonce:        k.Nonce,
			PublicKey:    strings.TrimPrefix(strings.ToLower(strings.TrimSpace(k.PublicKey)), "0x"),
			KeyType:      k.KeyType,
		})
	}
	return out, nil
}
