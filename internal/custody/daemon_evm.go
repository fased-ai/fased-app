package custody

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func (s *SocketServer) handleEVMDefaultRPC(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		st, err := s.svc.GetDefaultEVMRPC(r.Context())
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, st)
	case http.MethodPut:
		var req struct {
			PrimaryURL  string `json:"primaryUrl"`
			FallbackURL string `json:"fallbackUrl"`
			Actor       string `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireOwnerProof(w, r, "default-rpc", "*") {
			return
		}
		st, err := s.svc.SetDefaultEVMRPC(r.Context(), req.PrimaryURL, req.FallbackURL, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, st)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *SocketServer) handleEVMWallets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	list, err := s.svc.ListEVMWallets(r.Context())
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, map[string]any{"wallets": list})
}

func (s *SocketServer) handleEVMCreateWallet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req EVMCreateWalletRequest
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	wallet, err := s.svc.CreateNativeEVMWallet(r.Context(), req)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, wallet)
}

func (s *SocketServer) handleEVMAttachWatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req EVMAttachWatchRequest
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	wallet, err := s.svc.AttachWatchEVMWallet(r.Context(), req)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, wallet)
}

func (s *SocketServer) handleEVMRestoreWallet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Archive       json.RawMessage `json:"archive"`
		Passphrase    string          `json:"passphrase"`
		Name          string          `json:"name"`
		Role          string          `json:"role"`
		PrimaryRPCURL string          `json:"primaryRpcUrl"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	if !s.requireOwnerProof(w, r, "restore", "*") {
		return
	}
	wallet, err := s.svc.ImportEVMEncryptedRecovery(r.Context(), req.Archive, req.Passphrase, req.Name, req.Role, req.PrimaryRPCURL)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, wallet)
}

func (s *SocketServer) handleEVMWalletSubroute(w http.ResponseWriter, r *http.Request) {
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/evm/wallets/"), "/")
	parts := strings.Split(rel, "/")
	if len(parts) == 0 || parts[0] == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	walletID, err := url.PathUnescape(parts[0])
	if err != nil {
		writeSockErr(w, err)
		return
	}

	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			wp, err := s.svc.GetEVMWallet(r.Context(), walletID)
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, wp)
		case http.MethodPatch:
			var req struct {
				Name  string `json:"name"`
				Actor string `json:"actor"`
			}
			if err := decodeSockBody(r, &req); err != nil {
				writeSockErr(w, err)
				return
			}
			wp, err := s.svc.RenameEVMWallet(r.Context(), walletID, req.Name, req.Actor)
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, wp)
		case http.MethodDelete:
			if !s.requireOwnerProof(w, r, "delete", walletID) {
				return
			}
			deleted, err := s.svc.DeleteEVMWallet(r.Context(), walletID)
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, map[string]bool{"deleted": deleted})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	if len(parts) != 2 {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	switch parts[1] {
	case "balance":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var tokens []string
		if raw := strings.TrimSpace(r.URL.Query().Get("tokens")); raw != "" {
			for _, tok := range strings.Split(raw, ",") {
				if trimmed := strings.TrimSpace(tok); trimmed != "" {
					tokens = append(tokens, trimmed)
				}
			}
		}
		bal, err := s.svc.FetchEVMBalance(r.Context(), walletID, tokens)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, bal)
	case "policy":
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Policy        EVMPolicy `json:"policy"`
			ConfirmLoosen bool      `json:"confirmLoosen"`
			Actor         string    `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		cur, gErr := s.svc.GetEVMWallet(r.Context(), walletID)
		if gErr != nil {
			writeSockErr(w, gErr)
			return
		}
		norm, nErr := normalizeEVMPolicy(cur.Role, req.Policy)
		if nErr != nil {
			writeSockErr(w, nErr)
			return
		}
		if !isEVMPolicyTighterOrEqual(cur.Policy, norm) {
			if !s.requireOwnerProofBound(w, r, "policy", cur.ID, ComputeEVMPolicyHash(cur.Role, norm)) {
				return
			}
			req.ConfirmLoosen = true
		}
		wp, err := s.svc.UpdateEVMPolicy(r.Context(), walletID, req.Policy, req.ConfirmLoosen, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, wp)
	case "freeze":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Frozen bool   `json:"frozen"`
			Reason string `json:"reason"`
			Actor  string `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !req.Frozen {
			if !s.requireOwnerProof(w, r, "unfreeze", walletID) {
				return
			}
		}
		wp, err := s.svc.SetEVMFreeze(r.Context(), walletID, req.Frozen, req.Reason, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, wp)
	case "rpc":
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			PrimaryURL  string `json:"primaryUrl"`
			FallbackURL string `json:"fallbackUrl"`
			Actor       string `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireOwnerProof(w, r, "rpc", walletID) {
			return
		}
		wp, err := s.svc.SetEVMWalletRPC(r.Context(), walletID, req.PrimaryURL, req.FallbackURL, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, wp)
	case "send":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Request EVMSendRequest `json:"request"`
			Actor   string         `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !req.Request.DryRun {
			if !s.requireOwnerProofBound(w, r, "evm-send", walletID, EVMSendProofDigest(walletID, req.Request)) {
				return
			}
		}
		entry, err := s.svc.SendEVMTransfer(r.Context(), walletID, req.Request, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, entry)
	case "sign-typed-data":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Request EVMSignTypedDataRequest `json:"request"`
			Actor   string                  `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireOwnerProofBound(w, r, "evm-sign", walletID, EVMSignTypedDataProofDigest(walletID, req.Request)) {
			return
		}
		out, err := s.svc.SignEVMTypedData(r.Context(), walletID, req.Request, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)
	case "polymarket-approve":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Request PolymarketApprovalRequest `json:"request"`
			Actor   string                    `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !req.Request.DryRun {
			if !s.requireOwnerProofBound(w, r, "polymarket-approve", walletID, PolymarketApproveProofDigest(walletID, req.Request)) {
				return
			}
		}
		out, err := s.svc.ApprovePolymarketContracts(r.Context(), walletID, req.Request, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)
	case "polymarket-redeem":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Request PolymarketRedeemRequest `json:"request"`
			Actor   string                  `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !req.Request.DryRun {
			if !s.requireOwnerProofBound(w, r, "polymarket-redeem", walletID, PolymarketRedeemProofDigest(walletID, req.Request)) {
				return
			}
		}
		out, err := s.svc.RedeemPolymarketPosition(r.Context(), walletID, req.Request, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)
	case "ledger":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		limit := 30
		if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
			if n, pErr := strconv.Atoi(rawLim); pErr == nil && n > 0 && n <= 100 {
				limit = n
			}
		}
		entries, err := s.svc.ListEVMLedger(r.Context(), walletID, limit)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"entries": entries})
	case "backup":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Passphrase string `json:"passphrase"`
			Actor      string `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireOwnerProof(w, r, "backup", walletID) {
			return
		}
		archive, fp, err := s.svc.ExportEVMEncryptedRecovery(r.Context(), walletID, req.Passphrase, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"archive": json.RawMessage(archive), "fingerprint": fp})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}
