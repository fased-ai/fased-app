package onchain

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	WENMiningManifestDomain          = "wen-lean-v1-deployment-manifest:v1\x00"
	WENMiningManifestSchema          = "wen-lean-v1-deployment-manifest/1"
	WENMiningClientCompatVersion     = "0.6.0"
	WENMiningManifestDefaultURL      = "https://wen.network/.well-known/wen-lean-v1.json"
	WENMiningManifestMirrorURL       = "https://app.wen.network/.well-known/wen-lean-v1.json"
	WENMiningManifestGitHubMirrorURL = "https://raw.githubusercontent.com/fased-ai/fased-app/main/manifests/wen-lean-v1.json"
	WENMiningDevnetManifestMirrorURL = "https://devnet.app.wen.network/.well-known/wen-lean-v1.json"
	wenMiningManifestMaxSkewSec      = int64(300)
	wenMiningManifestMaxBytesSize    = 128 * 1024
)

// WENMiningManifestDefaultURLs returns the ordered deployment manifest endpoints:
// Cloudflare primary + mirror, neutral off-Cloudflare GitHub raw mirror, and Devnet staging mirror.
func WENMiningManifestDefaultURLs() []string {
	return []string{
		WENMiningManifestDefaultURL,
		WENMiningManifestMirrorURL,
		WENMiningManifestGitHubMirrorURL,
		WENMiningDevnetManifestMirrorURL,
	}
}

// Pinned offline Ed25519 trust keys published in WEN Phase 1.
var wenMiningManifestPinnedKeysHex = map[string]string{
	"2a7999659ee95287425ea6beba53b849857ca93e2ccb014ef699bd77bb7b53cb": "356d752909532f1899547ccf7c6b8cca267ab8ae0e777fcc5780d100b647c04f",
}

// WENMiningManifestEnvelope is the outer Ed25519-signed wrapper verified against pinned WEN trust keys.
type WENMiningManifestEnvelope struct {
	Version   int             `json:"version"`
	KeyID     string          `json:"keyId"`
	Payload   json.RawMessage `json:"payload"`
	Signature []byte          `json:"signature"`
}

// WENMiningManifestFcodPin captures pinned xFCOD staking program parameters in the signed manifest.
type WENMiningManifestFcodPin struct {
	ProgramID         string `json:"programId"`
	Mint              string `json:"mint"`
	ExpectedELFBytes  int    `json:"expectedElfBytes"`
	ExpectedELFSHA256 string `json:"expectedElfSha256"`
}

// WENMiningManifestCluster describes one deployed WEN mining cluster in a signed deployment manifest.
type WENMiningManifestCluster struct {
	Status                    string                    `json:"status"` // pending | active | deprecated
	GenesisHash               string                    `json:"genesisHash"`
	ProgramID                 string                    `json:"programId"`
	ProgramDataAddress        string                    `json:"programDataAddress"`
	LedgerID                  string                    `json:"ledgerId"`
	Mint                      string                    `json:"mint"`
	BTCMint                   string                    `json:"btcMint"`
	ExpectedELFBytes          int                       `json:"expectedElfBytes"`
	ExpectedELFSHA256         string                    `json:"expectedElfSha256"`
	DeploymentSlot            string                    `json:"deploymentSlot"`
	AllowedUpgradeAuthorities []string                  `json:"allowedUpgradeAuthorities"`
	AllowImmutable            bool                      `json:"allowImmutable"`
	MinStakeAtoms             string                    `json:"minStakeAtoms"`
	LookupTable               string                    `json:"lookupTable"`
	ReleaseNotesURL           string                    `json:"releaseNotesUrl"`
	OracleEndpoints           []string                  `json:"oracleEndpoints,omitempty"`
	OraclePubkeys             []string                  `json:"oraclePubkeys,omitempty"`
	FcodStaking               *WENMiningManifestFcodPin `json:"fcodStaking,omitempty"`
}

// WENMiningManifestPayload captures the signed inner deployment payload.
type WENMiningManifestPayload struct {
	// Signed deployment metadata only. It never grants a wallet or writer permission.
	PaidWriter         json.RawMessage                     `json:"paidWriter,omitempty"`
	Schema             string                              `json:"schema"`
	Sequence           string                              `json:"sequence"`
	IssuedAt           int64                               `json:"issuedAt"`
	ExpiresAt          int64                               `json:"expiresAt"`
	MinFasedVersion    string                              `json:"minFasedVersion"`
	ProtocolSchemaHash string                              `json:"protocolSchemaHash"`
	Clusters           map[string]WENMiningManifestCluster `json:"clusters"`
}

// WENMiningManifestVerifyOptions parameterizes anti-rollback and client compatibility verification.
type WENMiningManifestVerifyOptions struct {
	NowUnix       int64
	MinSequence   uint64
	ClientVersion string
	ExtraKeysHex  map[string]string // test-only override keys; production leaves nil
}

// WENMiningVerifiedManifest is the parsed, signature-verified deployment manifest and compatibility verdict.
type WENMiningVerifiedManifest struct {
	KeyID              string                   `json:"keyId"`
	PayloadSHA256      string                   `json:"payloadSha256"`
	SequenceNum        uint64                   `json:"sequenceNum,string"`
	VerifiedAt         int64                    `json:"verifiedAt"`
	Compatible         bool                     `json:"compatible"`
	CompatibilityError string                   `json:"compatibilityError,omitempty"`
	Payload            WENMiningManifestPayload `json:"payload"`
	RawEnvelope        []byte                   `json:"-"`
}

func isValidPublicHTTPSURLSyntax(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
			return false
		}
	}
	return true
}

func decodeStrictJSONSingle(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON tokens")
	}
	return nil
}

// EffectiveClientSemver resolves Fased's runtime/compat semver for manifest minFasedVersion gating.
func EffectiveClientSemver(raw string) string {
	clean := strings.TrimSpace(strings.TrimPrefix(raw, "v"))
	if clean == "" || strings.HasPrefix(clean, "0.0.0-") {
		return WENMiningClientCompatVersion
	}
	return clean
}

func parseSemverTriple(v string) ([3]int, error) {
	clean := strings.TrimSpace(strings.TrimPrefix(v, "v"))
	if idx := strings.IndexAny(clean, "-+"); idx >= 0 {
		clean = clean[:idx]
	}
	parts := strings.Split(clean, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return [3]int{}, fmt.Errorf("invalid semver %q", v)
	}
	var out [3]int
	for i := 0; i < len(parts); i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil || n < 0 {
			return [3]int{}, fmt.Errorf("invalid semver component %q", parts[i])
		}
		out[i] = n
	}
	return out, nil
}

func semverGTE(a, b string) bool {
	va, errA := parseSemverTriple(a)
	vb, errB := parseSemverTriple(b)
	if errA != nil || errB != nil {
		return false
	}
	for i := 0; i < 3; i++ {
		if va[i] > vb[i] {
			return true
		}
		if va[i] < vb[i] {
			return false
		}
	}
	return true
}

// VerifyWENMiningManifest strictly parses and verifies a signed WEN WEN mining deployment manifest.
// Cryptographic or anti-rollback violations return an error; schema/version mismatches set Compatible=false.
func VerifyWENMiningManifest(raw []byte, opts WENMiningManifestVerifyOptions) (WENMiningVerifiedManifest, error) {
	if len(raw) == 0 || len(raw) > wenMiningManifestMaxBytesSize {
		return WENMiningVerifiedManifest{}, errors.New("manifest size out of bounds")
	}
	var env WENMiningManifestEnvelope
	if err := decodeStrictJSONSingle(raw, &env); err != nil {
		return WENMiningVerifiedManifest{}, fmt.Errorf("manifest envelope decode failed: %w", err)
	}
	if env.Version != 1 {
		return WENMiningVerifiedManifest{}, fmt.Errorf("unsupported manifest envelope version %d", env.Version)
	}
	keyID := strings.ToLower(strings.TrimSpace(env.KeyID))
	pubHex, ok := wenMiningManifestPinnedKeysHex[keyID]
	if !ok && len(opts.ExtraKeysHex) > 0 {
		pubHex, ok = opts.ExtraKeysHex[keyID]
	}
	if !ok {
		return WENMiningVerifiedManifest{}, fmt.Errorf("untrusted manifest keyId %q", keyID)
	}
	pubBytes, err := hex.DecodeString(strings.TrimSpace(pubHex))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return WENMiningVerifiedManifest{}, errors.New("invalid pinned manifest Ed25519 public key")
	}
	pubSum := sha256.Sum256(pubBytes)
	if hex.EncodeToString(pubSum[:]) != keyID {
		return WENMiningVerifiedManifest{}, errors.New("manifest keyId does not match public key digest")
	}
	if len(env.Signature) != ed25519.SignatureSize {
		return WENMiningVerifiedManifest{}, errors.New("invalid Ed25519 signature length")
	}
	if len(env.Payload) == 0 {
		return WENMiningVerifiedManifest{}, errors.New("empty manifest payload")
	}
	signedBytes := make([]byte, 0, len(WENMiningManifestDomain)+len(env.Payload))
	signedBytes = append(signedBytes, WENMiningManifestDomain...)
	signedBytes = append(signedBytes, env.Payload...)
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), signedBytes, env.Signature) {
		return WENMiningVerifiedManifest{}, errors.New("manifest Ed25519 signature verification failed")
	}

	var payload WENMiningManifestPayload
	if err := decodeStrictJSONSingle(env.Payload, &payload); err != nil {
		return WENMiningVerifiedManifest{}, fmt.Errorf("manifest payload decode failed: %w", err)
	}
	if strings.TrimSpace(payload.Schema) != WENMiningManifestSchema {
		return WENMiningVerifiedManifest{}, fmt.Errorf("unexpected manifest schema %q", payload.Schema)
	}
	if len(payload.PaidWriter) != 0 {
		if err := validatePaidWriter(payload.PaidWriter); err != nil {
			return WENMiningVerifiedManifest{}, fmt.Errorf("invalid paidWriter: %w", err)
		}
	}
	seqNum, err := strconv.ParseUint(strings.TrimSpace(payload.Sequence), 10, 63)
	if err != nil || seqNum == 0 || strconv.FormatUint(seqNum, 10) != payload.Sequence {
		return WENMiningVerifiedManifest{}, fmt.Errorf("invalid manifest sequence %q", payload.Sequence)
	}
	if opts.MinSequence > 0 && seqNum < opts.MinSequence {
		return WENMiningVerifiedManifest{}, fmt.Errorf("manifest sequence rollback rejected (%d < %d)", seqNum, opts.MinSequence)
	}
	nowUnix := opts.NowUnix
	if nowUnix <= 0 {
		nowUnix = time.Now().UTC().Unix()
	}
	if payload.IssuedAt <= 0 || payload.ExpiresAt <= payload.IssuedAt {
		return WENMiningVerifiedManifest{}, errors.New("invalid manifest timestamps")
	}
	if payload.IssuedAt > nowUnix+wenMiningManifestMaxSkewSec {
		return WENMiningVerifiedManifest{}, errors.New("manifest issuedAt is in the future")
	}
	if nowUnix >= payload.ExpiresAt {
		return WENMiningVerifiedManifest{}, errors.New("manifest expired")
	}
	for cname, cl := range payload.Clusters {
		switch cl.Status {
		case "pending", "active", "deprecated":
		default:
			return WENMiningVerifiedManifest{}, fmt.Errorf("invalid cluster %s status %q", cname, cl.Status)
		}
		if _, err := Key(cl.GenesisHash); err != nil {
			return WENMiningVerifiedManifest{}, fmt.Errorf("invalid cluster %s genesisHash: %w", cname, err)
		}
		if cl.Status == "active" {
			if _, err := Key(cl.ProgramID); err != nil {
				return WENMiningVerifiedManifest{}, fmt.Errorf("active cluster %s invalid programId: %w", cname, err)
			}
			if _, err := Key(cl.LedgerID); err != nil {
				return WENMiningVerifiedManifest{}, fmt.Errorf("active cluster %s invalid ledgerId: %w", cname, err)
			}
			if _, err := Key(cl.Mint); err != nil {
				return WENMiningVerifiedManifest{}, fmt.Errorf("active cluster %s invalid mint: %w", cname, err)
			}
			if _, err := Key(cl.BTCMint); err != nil {
				return WENMiningVerifiedManifest{}, fmt.Errorf("active cluster %s invalid btcMint: %w", cname, err)
			}
		}
		if cl.ExpectedELFBytes <= 0 || len(cl.ExpectedELFSHA256) != 64 {
			return WENMiningVerifiedManifest{}, fmt.Errorf("cluster %s missing ELF pin", cname)
		}
		if _, err := hex.DecodeString(cl.ExpectedELFSHA256); err != nil {
			return WENMiningVerifiedManifest{}, fmt.Errorf("cluster %s invalid ELF sha256", cname)
		}
		if len(cl.OracleEndpoints) > 0 {
			if len(cl.OracleEndpoints) != 3 {
				return WENMiningVerifiedManifest{}, fmt.Errorf("cluster %s oracleEndpoints must have length 3", cname)
			}
			for _, ep := range cl.OracleEndpoints {
				if !isValidPublicHTTPSURLSyntax(ep) {
					return WENMiningVerifiedManifest{}, fmt.Errorf("cluster %s invalid oracleEndpoint %q", cname, ep)
				}
			}
		}
		if len(cl.OraclePubkeys) > 0 {
			if len(cl.OraclePubkeys) != 3 {
				return WENMiningVerifiedManifest{}, fmt.Errorf("cluster %s oraclePubkeys must have length 3", cname)
			}
			seenPK := make(map[string]bool, 3)
			for _, pk := range cl.OraclePubkeys {
				if _, err := Key(pk); err != nil {
					return WENMiningVerifiedManifest{}, fmt.Errorf("cluster %s invalid oraclePubkey: %w", cname, err)
				}
				if seenPK[pk] {
					return WENMiningVerifiedManifest{}, fmt.Errorf("cluster %s duplicate oraclePubkey %q", cname, pk)
				}
				seenPK[pk] = true
			}
		}
		if cl.FcodStaking != nil {
			if _, err := Key(cl.FcodStaking.ProgramID); err != nil {
				return WENMiningVerifiedManifest{}, fmt.Errorf("cluster %s invalid fcodStaking.programId: %w", cname, err)
			}
			if _, err := Key(cl.FcodStaking.Mint); err != nil {
				return WENMiningVerifiedManifest{}, fmt.Errorf("cluster %s invalid fcodStaking.mint: %w", cname, err)
			}
			if cl.FcodStaking.ExpectedELFBytes <= 0 || len(cl.FcodStaking.ExpectedELFSHA256) != 64 {
				return WENMiningVerifiedManifest{}, fmt.Errorf("cluster %s fcodStaking missing ELF pin", cname)
			}
			if _, err := hex.DecodeString(cl.FcodStaking.ExpectedELFSHA256); err != nil {
				return WENMiningVerifiedManifest{}, fmt.Errorf("cluster %s invalid fcodStaking ELF sha256", cname)
			}
		}
	}

	payloadSum := sha256.Sum256(env.Payload)
	compat := true
	compatErr := ""
	clientVer := EffectiveClientSemver(opts.ClientVersion)
	if !strings.EqualFold(strings.TrimSpace(payload.ProtocolSchemaHash), WENMiningProtocolSchemaHash) {
		compat = false
		compatErr = fmt.Sprintf("Fased Update Required: WEN protocol schema changed (%s)", payload.ProtocolSchemaHash)
	} else if !semverGTE(clientVer, payload.MinFasedVersion) {
		compat = false
		compatErr = fmt.Sprintf("Fased Update Required: WEN manifest requires >= v%s (current v%s)", payload.MinFasedVersion, clientVer)
	}

	cpRaw := append([]byte(nil), raw...)
	return WENMiningVerifiedManifest{
		KeyID:              keyID,
		PayloadSHA256:      hex.EncodeToString(payloadSum[:]),
		SequenceNum:        seqNum,
		VerifiedAt:         nowUnix,
		Compatible:         compat,
		CompatibilityError: compatErr,
		Payload:            payload,
		RawEnvelope:        cpRaw,
	}, nil
}

// Keep the v1 extension narrow. A future schema must be reviewed before use.
func validatePaidWriter(raw json.RawMessage) error {
	var w struct {
		Schema        string `json:"schema"`
		Previous      string `json:"previous"`
		Admission     *bool  `json:"admission"`
		Broadcast     *bool  `json:"broadcast"`
		Reimbursement *bool  `json:"reimbursement"`
		Executor      string `json:"executor"`
		Effective     uint64 `json:"effective"`
		Revision      uint64 `json:"revision"`
		Shards        uint32 `json:"shards"`
		Tariff        uint64 `json:"tariff"`
		Profile       string `json:"profile"`
		ProfileHash   string `json:"profileHash"`
		Horizon       uint64 `json:"horizon"`
		FundingSlots  uint64 `json:"fundingSlots"`
		Primary       string `json:"primary"`
		Standby       string `json:"standby"`
	}
	if err := decodeStrictJSONSingle(raw, &w); err != nil {
		return err
	}
	if w.Schema != "wen-paid-writer/1" || w.Admission == nil || w.Broadcast == nil || w.Reimbursement == nil ||
		w.Effective == 0 || w.Revision == 0 || w.Shards == 0 || w.Tariff == 0 || w.Horizon == 0 || w.FundingSlots == 0 ||
		w.Primary == w.Standby || w.Profile == w.Executor {
		return errors.New("unsupported or incomplete writer profile")
	}
	for _, addr := range []string{w.Executor, w.Profile} {
		if _, err := Key(addr); err != nil {
			return fmt.Errorf("invalid writer address: %w", err)
		}
	}
	for _, digest := range []string{w.Previous, w.ProfileHash, w.Primary, w.Standby} {
		b, err := hex.DecodeString(digest)
		if err != nil || len(b) != sha256.Size || hex.EncodeToString(b) != digest {
			return errors.New("invalid writer digest")
		}
	}
	return nil
}
