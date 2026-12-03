package core

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Legacy accounts compatibility stubs preserving SQLite schema v0 -> v36 migration
// compatibility for existing core.sqlite databases after retiring /api/v1/accounts
// and pre-Custody-V2 fixture wallets in Milestone M1.

const (
	swapRecoveryFeature  = "onchain-swap-recovery-v1"
	ordinaryTradeFeature = "ordinary-trade-v1"
)

type accountsCompatRecord struct {
	Version  int `json:"version"`
	Accounts []struct {
		Version int    `json:"version"`
		Mode    string `json:"mode"`
		RPC     *struct {
			Version int `json:"version"`
		} `json:"rpc,omitempty"`
		Signer *struct {
			Version int `json:"version"`
		} `json:"signer,omitempty"`
	} `json:"accounts"`
}

func defaultAccountsJSON() []byte {
	return []byte(`{"version":1,"accounts":[],"proposals":[]}`)
}

func hexValue(s string, n int) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == n && hex.EncodeToString(b) == s
}

func validName(s string) bool {
	if !utf8.ValidString(s) || len(s) < 1 || len(s) > 80 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func solanaGenesis(network string) string {
	switch network {
	case "mainnet-beta":
		return "5eykt4UsFv8P8NJdTREpY1vzqKqZKvdpKuc147dw2N9d"
	case "devnet":
		return "EtWTRABZaYq6iMfeYKouRu166VU2xqa1wcaWoxPkrZBG"
	default:
		return ""
	}
}

func publicRPCURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || strings.ContainsAny(raw, "?#") || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Host == "" || u.Host != u.Hostname() || u.Port() != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") || u.String() != raw {
		return nil, errors.New("RPC endpoint refused")
	}
	host := u.Hostname()
	if host != strings.ToLower(host) || len(host) > 253 || !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return nil, errors.New("RPC host refused")
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".invalid", ".test", ".example", ".onion"} {
		if strings.HasSuffix(host, suffix) {
			return nil, errors.New("RPC host refused")
		}
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return nil, errors.New("RPC host refused")
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return nil, errors.New("RPC host refused")
			}
		}
	}
	return u, nil
}

type rpcLookup func(context.Context, string, string) ([]netip.Addr, error)
type rpcDial func(context.Context, string, string) (net.Conn, error)

const maxPublicRPCDialTargets = 6

func orderPublicRPCTargets(ips []netip.Addr) []netip.Addr {
	var v4, v6 []netip.Addr
	seen := make(map[netip.Addr]struct{}, len(ips))
	for _, raw := range ips {
		ip := raw.Unmap()
		if _, ok := seen[ip]; ok {
			continue
		}
		seen[ip] = struct{}{}
		if ip.Is4() {
			v4 = append(v4, ip)
		} else if ip.Is6() {
			v6 = append(v6, ip)
		}
	}
	first, second := v4, v6
	if len(ips) > 0 && ips[0].Unmap().Is6() {
		first, second = v6, v4
	}
	targets := make([]netip.Addr, 0, min(len(first)+len(second), maxPublicRPCDialTargets))
	for i := 0; len(targets) < maxPublicRPCDialTargets && (i < len(first) || i < len(second)); i++ {
		if i < len(first) {
			targets = append(targets, first[i])
		}
		if len(targets) < maxPublicRPCDialTargets && i < len(second) {
			targets = append(targets, second[i])
		}
	}
	return targets
}

// Resolve once per connection, reject the entire answer set if any IP is not
// public, then dial checked numeric addresses across IPv4/IPv6. TLS still verifies the DNS name.
func dialPublicRPC(ctx context.Context, network, address string, lookup rpcLookup, dial rpcDial) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" || network != "tcp" {
		return nil, errors.New("RPC destination refused")
	}
	if _, err = publicRPCURL("https://" + host); err != nil {
		return nil, err
	}
	ips, err := lookup(ctx, "ip", host)
	if err != nil || len(ips) == 0 || len(ips) > 32 {
		return nil, errors.New("RPC DNS unavailable")
	}
	for _, ip := range ips {
		if !newsPublicIP(ip) {
			return nil, errors.New("RPC destination refused")
		}
	}
	targets := orderPublicRPCTargets(ips)
	for _, ip := range targets {
		if ctx.Err() != nil {
			break
		}
		attemptCtx := ctx
		var cancel context.CancelFunc
		if len(targets) > 1 {
			attemptCtx, cancel = context.WithTimeout(ctx, 2*time.Second)
		}
		conn, dialErr := dial(attemptCtx, network, net.JoinHostPort(ip.String(), port))
		if cancel != nil {
			cancel()
		}
		if dialErr == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, errors.New("RPC connection failed")
}

// Live read-only Solana RPC admission is enabled for verified balance/token reads.
const rpcActivationEnabled = true

func newPublicHTTPSClient(timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:               nil,
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
			DisableKeepAlives:   true,
			TLSHandshakeTimeout: 5 * time.Second,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				return dialPublicRPC(ctx, network, address, net.DefaultResolver.LookupNetIP, d.DialContext)
			},
		},
	}
}

func migrateAccountRPC(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var phase, raw string
	if err = tx.QueryRowContext(ctx, "SELECT phase FROM update_pause WHERE id=1").Scan(&phase); err != nil {
		return err
	}
	if phase == "paused" {
		return errors.New("finish schema 19 recovery before RPC migration")
	}
	if err = tx.QueryRowContext(ctx, "SELECT document FROM accounts WHERE id=1").Scan(&raw); err != nil {
		return err
	}
	var prior struct {
		Version  int                          `json:"version"`
		Accounts []map[string]json.RawMessage `json:"accounts"`
	}
	if json.Unmarshal([]byte(raw), &prior) != nil || prior.Version != 1 {
		return errors.New("preserve invalid account records")
	}
	for _, a := range prior.Accounts {
		for key := range a {
			if strings.EqualFold(key, "rpc") {
				return errors.New("RPC fields present in unprotected schema; preserve records")
			}
		}
	}
	if _, err = tx.ExecContext(ctx, "PRAGMA user_version=20"); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateProviderRPC(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var phase, raw string
	if err = tx.QueryRowContext(ctx, "SELECT phase FROM update_pause WHERE id=1").Scan(&phase); err != nil {
		return err
	}
	if phase == "paused" {
		return errors.New("finish schema 20 recovery before RPC migration")
	}
	if err = tx.QueryRowContext(ctx, "SELECT document FROM accounts WHERE id=1").Scan(&raw); err != nil {
		return err
	}
	var r accountsCompatRecord
	if json.Unmarshal([]byte(raw), &r) != nil || r.Version != 1 {
		return errors.New("preserve invalid account records")
	}
	for _, a := range r.Accounts {
		if a.Version != 1 || (a.RPC != nil && a.RPC.Version != 1) {
			return errors.New("provider RPC data present before reader protection")
		}
	}
	if _, err = tx.ExecContext(ctx, "PRAGMA user_version=21"); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateManagedKeys(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var phase, raw string
	if err = tx.QueryRowContext(ctx, "SELECT phase FROM update_pause WHERE id=1").Scan(&phase); err != nil {
		return err
	}
	if phase == "paused" {
		return errors.New("finish schema 21 recovery before managed key migration")
	}
	if err = tx.QueryRowContext(ctx, "SELECT document FROM accounts WHERE id=1").Scan(&raw); err != nil {
		return err
	}
	var r accountsCompatRecord
	if json.Unmarshal([]byte(raw), &r) != nil || r.Version != 1 {
		return errors.New("preserve invalid account records")
	}
	for _, a := range r.Accounts {
		if a.Version < 1 || a.Version > 2 || a.Signer != nil && a.Signer.Version != 1 {
			return errors.New("managed identity present before reader protection")
		}
	}
	if _, err = tx.ExecContext(ctx, "PRAGMA user_version=22"); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateSchemaCompatStep(ctx context.Context, db *sql.DB, expectedFrom int, target int) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version != expectedFrom {
		return errors.New("unsupported schema version transition")
	}
	var phase string
	if err = tx.QueryRowContext(ctx, "SELECT phase FROM update_pause WHERE id=1").Scan(&phase); err != nil {
		return err
	}
	if phase == "paused" {
		return ErrCorePaused
	}
	var pragma string
	switch target {
	case 31:
		pragma = "PRAGMA user_version=31"
	case 32:
		pragma = "PRAGMA user_version=32"
	case 33:
		pragma = "PRAGMA user_version=33"
	default:
		return errors.New("unsupported schema target")
	}
	if _, err = tx.ExecContext(ctx, pragma); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateOnchain(ctx context.Context, db *sql.DB) error {
	return migrateSchemaCompatStep(ctx, db, 30, 31)
}

func migrateManagedSwaps(ctx context.Context, db *sql.DB) error {
	return migrateSchemaCompatStep(ctx, db, 31, 32)
}

func migrateVenueCredentials(ctx context.Context, db *sql.DB) error {
	return migrateSchemaCompatStep(ctx, db, 32, 33)
}

func migrateOrdinaryCustody(ctx context.Context, db *sql.DB, directory string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version != 35 {
		return errors.New("unsupported ordinary custody predecessor; preserve original state")
	}
	phase, _, err := readPause(ctx, tx)
	if err != nil {
		return err
	}
	if phase == "paused" {
		return ErrCorePaused
	}
	var raw string
	if err = tx.QueryRowContext(ctx, "SELECT document FROM accounts WHERE id=1").Scan(&raw); err != nil {
		return err
	}
	var accounts accountsCompatRecord
	if err = json.Unmarshal([]byte(raw), &accounts); err != nil {
		return err
	}
	for _, a := range accounts.Accounts {
		if a.Version > 3 || a.Mode == "managed" || a.Signer != nil && a.Signer.Version > 2 {
			return errors.New("predecessor cannot protect ordinary custody metadata")
		}
	}
	operation, _, err := readApplicationUpdate(ctx, tx)
	if err != nil {
		return err
	}
	switch operation.Phase {
	case "idle", "current", "available":
		if operation.OwnerLease != "" || operation.Receipt != nil {
			return ErrCorePaused
		}
	case "check-failed":
		if operation.Receipt != nil {
			return ErrCorePaused
		}
		if operation.OwnerLease != "" {
			if err = ordinaryCustodySettled(ctx, tx, directory, operation); err != nil {
				return err
			}
		}
	case "completed", "rolled-back":
		if err = ordinaryCustodySettled(ctx, tx, directory, operation); err != nil {
			return err
		}
	default:
		return ErrCorePaused
	}
	if _, err = tx.ExecContext(ctx, "PRAGMA user_version=36"); err != nil {
		return err
	}
	return tx.Commit()
}
