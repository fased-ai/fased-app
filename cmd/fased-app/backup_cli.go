package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"golang.org/x/term"
)

const (
	maxRestoreArchiveFileBytes = 2 * 1024 * 1024 * 1024
	custodyBackupArchiveEntry  = backup.CustodyArchiveEntry
	custodyBackupExclusionNote = "Custody wallet vault (custody.sqlite) is not included in app-state backups by default. Run `fased-app backup --full --out <file.fasedbackup>` for a complete encrypted portable backup, or re-run with --include-custody."
)

type stateBackupManifest struct {
	Schema               int               `json:"schema"`
	Version              string            `json:"version"`
	CreatedAt            int64             `json:"createdAt"`
	Files                map[string]string `json:"files"`
	HasAIVault           bool              `json:"hasAiVault"`
	CustodyVaultIncluded bool              `json:"custodyVaultIncluded"`
}

func locateCustodySQLite(absData, explicitSignerDir string, srvCfg *serverConfig) string {
	var candidates []string
	if trimmed := strings.TrimSpace(explicitSignerDir); trimmed != "" {
		if abs, err := filepath.Abs(trimmed); err == nil {
			candidates = append(candidates,
				filepath.Join(abs, "signer-vault", "custody.sqlite"),
				filepath.Join(abs, "custody.sqlite"),
			)
		}
	}
	if srvCfg != nil && strings.TrimSpace(srvCfg.SignerDataDir) != "" {
		candidates = append(candidates,
			filepath.Join(srvCfg.SignerDataDir, "signer-vault", "custody.sqlite"),
			filepath.Join(srvCfg.SignerDataDir, "custody.sqlite"),
		)
	}
	candidates = append(candidates, filepath.Join(absData, "signer-vault", "custody.sqlite"))
	for _, p := range candidates {
		if info, err := os.Lstat(p); err == nil && info.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

func signerRootFromCustodyPath(custodyPath string) string {
	parent := filepath.Dir(custodyPath)
	if filepath.Base(parent) == "signer-vault" {
		return filepath.Dir(parent)
	}
	return parent
}

func normalizeSignerRootDir(signerDir string) string {
	clean := filepath.Clean(strings.TrimSpace(signerDir))
	if filepath.Base(clean) == "signer-vault" {
		return filepath.Dir(clean)
	}
	return clean
}

func readBackupPassphrase(passFile, passEnv string, confirm bool, errOut io.Writer) (string, error) {
	if p := strings.TrimSpace(passFile); p != "" {
		raw, err := os.ReadFile(p)
		if err != nil {
			return "", fmt.Errorf("read passphrase file: %w", err)
		}
		defer clear(raw)
		return strings.TrimRight(string(raw), "\r\n"), nil
	}
	envName := strings.TrimSpace(passEnv)
	if envName == "" {
		envName = "FASED_BACKUP_PASSPHRASE"
	}
	if val := os.Getenv(envName); val != "" {
		return strings.TrimRight(val, "\r\n"), nil
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", fmt.Errorf("backup passphrase required (set %s, pass --passphrase-file, or use --generate-recovery-key)", envName)
	}
	fmt.Fprint(errOut, "Enter backup passphrase (or 24-word recovery key): ")
	first, err := term.ReadPassword(fd)
	fmt.Fprintln(errOut)
	if err != nil {
		return "", err
	}
	defer clear(first)
	if confirm {
		fmt.Fprint(errOut, "Confirm backup passphrase: ")
		second, err := term.ReadPassword(fd)
		fmt.Fprintln(errOut)
		if err != nil {
			return "", err
		}
		defer clear(second)
		if string(first) != string(second) {
			return "", errors.New("backup passphrases did not match")
		}
	}
	return string(first), nil
}

func stateBackupCommand(action string, args []string, out, errOut io.Writer) error {
	defaultData, err := defaultDir()
	if err != nil {
		return err
	}
	if action == "backup" {
		if len(args) > 0 && args[0] == "verify" {
			return runStateBackupVerify(args[1:], out, errOut)
		}
		return runStateBackup(args, defaultData, out, errOut)
	}
	return runStateRestore(args, defaultData, out, errOut)
}

func fileSHA256(filePath string) (string, int64, error) {
	return backup.FileSHA256(filePath)
}

func writeTarFile(tw *tar.Writer, name, srcPath string) error {
	info, err := os.Stat(srcPath)
	if err != nil {
		return err
	}
	hdr := &tar.Header{
		Name:    name,
		Mode:    0o600,
		Size:    info.Size(),
		ModTime: info.ModTime().UTC(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, 32*1024)
	_, err = io.CopyBuffer(tw, f, buf)
	return err
}

func runStateBackupVerify(args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("backup verify", flag.ContinueOnError)
	f.SetOutput(errOut)
	fromPath := f.String("from", "", "source .fasedbackup archive path")
	passFile := f.String("passphrase-file", "", "read passphrase or recovery key from file")
	passEnv := f.String("passphrase-env", "FASED_BACKUP_PASSPHRASE", "environment variable holding backup passphrase")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || strings.TrimSpace(*fromPath) == "" {
		return errors.New("usage: fased-app backup verify --from <file.fasedbackup> [--passphrase-file <path>] [--passphrase-env <VAR>] [--json]")
	}
	absFrom, err := filepath.Abs(*fromPath)
	if err != nil {
		return err
	}
	passphrase, err := readBackupPassphrase(*passFile, *passEnv, false, errOut)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	res, err := core.VerifyEncryptedBackupFile(ctx, absFrom, passphrase)
	if err != nil {
		return err
	}
	if *jsonOut {
		return json.NewEncoder(out).Encode(res)
	}
	fmt.Fprintf(out, "Verified %s (%s, version=%s, files=%d, dbs=%d, deks=%d, custody=%t)\n",
		absFrom, res.Format, res.Version, res.FileCount, res.DatabaseCount, res.AppDEKCount, res.CustodyIncluded)
	if res.CustodyMeta != nil {
		fmt.Fprintf(out, "Custody vault: solana=%d hdRoots=%d evm=%d hyperliquid=%d vaults=%d (vaultKeysExcluded=%t)\n",
			res.CustodyMeta.SolanaWallets, res.CustodyMeta.HDRoots, res.CustodyMeta.EVMWallets, res.CustodyMeta.HyperliquidKeys, res.CustodyMeta.VaultWallets, res.CustodyMeta.VaultKeysExcluded)
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(errOut, "Note: %s\n", w)
	}
	return nil
}

func runStateBackup(args []string, defaultData string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("backup", flag.ContinueOnError)
	f.SetOutput(errOut)
	dataDir := f.String("data-dir", defaultData, "private instance state directory")
	signerDataDir := f.String("signer-data-dir", "", "optional isolated signer state directory")
	fullMode := f.Bool("full", false, "create passphrase-encrypted portable .fasedbackup (fased-backup/2) with all DBs, secrets, App DEKs, and custody vault")
	zeroSecrets := f.Bool("zero-secrets", false, "create unencrypted .tar.gz with ALL secrets, tokens, auth hashes, and salts scrubbed")
	includeCustody := f.Bool("include-custody", false, "include custody.sqlite wallet vault (default true with --full)")
	excludeVaultKeys := f.Bool("exclude-vault-keys", false, "with --full, scrub cold Vault private keys while retaining Trader wallets")
	includeMarketData := f.Bool("include-marketdata", false, "include bulky marketdata candle/recorder SQLite partitions")
	genRecoveryKey := f.Bool("generate-recovery-key", false, "with --full, generate a printable 24-word recovery key instead of prompting for a passphrase")
	passFile := f.String("passphrase-file", "", "read encryption passphrase from file (with --full)")
	passEnv := f.String("passphrase-env", "FASED_BACKUP_PASSPHRASE", "environment variable holding encryption passphrase (with --full)")
	outPath := f.String("out", "", "destination archive path (.fasedbackup or .tar.gz)")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || strings.TrimSpace(*outPath) == "" {
		return errors.New("usage: fased-app backup [--full | --zero-secrets] --out <archive> [--data-dir <dir>] [--signer-data-dir <dir>] [--include-custody] [--exclude-vault-keys] [--include-marketdata] [--generate-recovery-key] [--passphrase-file <path>] [--json]")
	}
	visited := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { visited[fl.Name] = true })
	if *fullMode && *zeroSecrets {
		return errors.New("--full and --zero-secrets cannot be combined")
	}
	if !visited["data-dir"] && runtime.GOOS == "linux" && os.Geteuid() == 0 {
		if hCfg, ok := loadDoctorServerConfig(hardenedDefaultAppDataDir); ok && hCfg.Hardened && strings.TrimSpace(hCfg.DataDir) != "" {
			*dataDir = hCfg.DataDir
		} else if _, err := os.Stat(hardenedDefaultAppDataDir); err == nil {
			*dataDir = hardenedDefaultAppDataDir
		}
	}
	absData, err := filepath.Abs(*dataDir)
	if err != nil {
		return err
	}
	absOut, err := filepath.Abs(*outPath)
	if err != nil {
		return err
	}
	coreDBPath := filepath.Join(absData, "core.sqlite")
	if _, err := os.Stat(coreDBPath); err != nil {
		return fmt.Errorf("core.sqlite not found in %s", absData)
	}
	srvCfg, _ := loadDoctorServerConfig(absData)
	fallbackServerCfg := ""
	if hCfgPath := hardenedConfigPath(absData); hCfgPath != filepath.Join(absData, serverConfigFile) {
		fallbackServerCfg = hCfgPath
	}

	// Auto-select full encrypted mode when --full is passed OR destination ends with .fasedbackup.
	useFull := *fullMode || (!*zeroSecrets && strings.HasSuffix(strings.ToLower(absOut), ".fasedbackup"))
	if useFull {
		wantCustody := true
		if visited["include-custody"] {
			wantCustody = *includeCustody
		}
		return runFullEncryptedCLIBackup(fullCLIBackupOpts{
			absData:           absData,
			absOut:            absOut,
			explicitSignerDir: *signerDataDir,
			srvCfg:            srvCfg,
			fallbackServerCfg: fallbackServerCfg,
			wantCustody:       wantCustody,
			explicitCustody:   visited["include-custody"] && *includeCustody,
			excludeVaultKeys:  *excludeVaultKeys,
			includeMarketData: *includeMarketData,
			genRecoveryKey:    *genRecoveryKey,
			passFile:          *passFile,
			passEnv:           *passEnv,
			jsonOut:           *jsonOut,
		}, out, errOut)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	stageDir, err := os.MkdirTemp(absData, ".fased-backup-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)
	_ = os.Chmod(stageDir, 0o700)

	// Legacy .tar.gz or --zero-secrets mode.
	includeSealed := !*zeroSecrets
	// Keep backwards compat: legacy tar.gz includes marketdata unless --zero-secrets and not requested.
	includeMD := *includeMarketData || (!*zeroSecrets && !visited["include-marketdata"])
	stagedFiles, hasAIVault, err := core.StageStateFilesForBackup(ctx, absData, stageDir, includeMD, includeSealed, fallbackServerCfg)
	if err != nil {
		return err
	}
	if *zeroSecrets {
		if err := core.ScrubZeroSecretsSnapshot(ctx, stageDir); err != nil {
			return err
		}
		hasAIVault = false
	}

	manifest := stateBackupManifest{
		Schema:     1,
		Version:    core.Version,
		CreatedAt:  time.Now().UTC().Unix(),
		Files:      map[string]string{},
		HasAIVault: hasAIVault,
	}
	for rel := range stagedFiles {
		p := filepath.Join(stageDir, filepath.FromSlash(rel))
		if _, sErr := os.Stat(p); errors.Is(sErr, os.ErrNotExist) {
			continue
		}
		sum, _, hErr := fileSHA256(p)
		if hErr != nil {
			return hErr
		}
		manifest.Files[rel] = sum
	}

	custodyPath := locateCustodySQLite(absData, *signerDataDir, srvCfg)
	if *includeCustody && !*zeroSecrets {
		if custodyPath == "" {
			return errors.New("--include-custody requested, but custody.sqlite was not found (specify --signer-data-dir if stored separately)")
		}
		dst := filepath.Join(stageDir, filepath.FromSlash(custodyBackupArchiveEntry))
		if mkErr := os.MkdirAll(filepath.Dir(dst), 0o700); mkErr != nil {
			return mkErr
		}
		if err := core.SnapshotSQLite(ctx, custodyPath, dst); err != nil {
			return err
		}
		sum, _, err := fileSHA256(dst)
		if err != nil {
			return err
		}
		manifest.Files[custodyBackupArchiveEntry] = sum
		manifest.CustodyVaultIncluded = true
	}

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	manifestPath := filepath.Join(stageDir, "backup-manifest.json")
	if err := os.WriteFile(manifestPath, append(manifestBytes, '\n'), 0o600); err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(absOut), 0o700); err != nil {
		return err
	}
	tmpArchive, err := os.CreateTemp(filepath.Dir(absOut), ".fased-backup-*.tar.gz")
	if err != nil {
		return err
	}
	tmpPath := tmpArchive.Name()
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmpArchive.Chmod(0o600); err != nil {
		tmpArchive.Close()
		return err
	}
	gz := gzip.NewWriter(tmpArchive)
	tw := tar.NewWriter(gz)

	names := make([]string, 0, len(manifest.Files)+1)
	names = append(names, "backup-manifest.json")
	for k := range manifest.Files {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := writeTarFile(tw, name, filepath.Join(stageDir, filepath.FromSlash(name))); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			_ = tmpArchive.Close()
			return err
		}
	}
	if err := errors.Join(tw.Close(), gz.Close(), tmpArchive.Sync(), tmpArchive.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, absOut); err != nil {
		return err
	}
	tmpPath = ""
	archiveSum, archiveBytes, err := fileSHA256(absOut)
	if err != nil {
		return err
	}
	result := map[string]any{
		"archive":              absOut,
		"sha256":               archiveSum,
		"bytes":                archiveBytes,
		"version":              manifest.Version,
		"files":                manifest.Files,
		"hasAiVault":           manifest.HasAIVault,
		"custodyVaultIncluded": manifest.CustodyVaultIncluded,
		"zeroSecrets":          *zeroSecrets,
	}
	if !manifest.CustodyVaultIncluded && custodyPath != "" && !*zeroSecrets {
		result["custodyVaultNote"] = custodyBackupExclusionNote
	}
	if *jsonOut {
		return json.NewEncoder(out).Encode(result)
	}
	fmt.Fprintf(out, "Backup written: %s (%d bytes, sha256=%s)\n", absOut, archiveBytes, archiveSum[:16])
	if !manifest.CustodyVaultIncluded && custodyPath != "" && !*zeroSecrets {
		fmt.Fprintf(errOut, "Note: %s\n", custodyBackupExclusionNote)
	}
	return nil
}

type fullCLIBackupOpts struct {
	absData           string
	absOut            string
	explicitSignerDir string
	srvCfg            *serverConfig
	fallbackServerCfg string
	wantCustody       bool
	explicitCustody   bool
	excludeVaultKeys  bool
	includeMarketData bool
	genRecoveryKey    bool
	passFile          string
	passEnv           string
	jsonOut           bool
}

func runFullEncryptedCLIBackup(opts fullCLIBackupOpts, out, errOut io.Writer) error {
	var passphrase string
	var generatedRecoveryKey string
	if opts.genRecoveryKey {
		_, rk, err := backup.GenerateRecoveryKey24()
		if err != nil {
			return err
		}
		passphrase = rk
		generatedRecoveryKey = rk
	} else {
		p, err := readBackupPassphrase(opts.passFile, opts.passEnv, true, errOut)
		if err != nil {
			return err
		}
		passphrase = p
	}
	if len(passphrase) < backup.MinPassphraseLength {
		return backup.ErrWeakPassphrase
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	stageDir, err := os.MkdirTemp(opts.absData, ".fased-backup-v2-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)
	_ = os.Chmod(stageDir, 0o700)

	files, hasAIVault, err := core.StageStateFilesForBackup(ctx, opts.absData, stageDir, opts.includeMarketData, true, opts.fallbackServerCfg)
	if err != nil {
		return err
	}

	deks, err := core.CollectPortableAppDEKs(ctx, opts.absData, providersecrets.Native{})
	if err != nil {
		return err
	}
	defer func() {
		for k, v := range deks {
			clear(v)
			delete(deks, k)
		}
	}()

	if hasAIVault {
		if instanceID := readCoreInstanceIDOffline(ctx, filepath.Join(stageDir, "core.sqlite")); instanceID != "" {
			if err := core.NormalizeStagedAIVaultForPortableBackup(ctx, opts.absData, stageDir, instanceID, providersecrets.Native{}, deks); err != nil {
				return err
			}
			sum, size, hErr := fileSHA256(filepath.Join(stageDir, "ai-credentials.json"))
			if hErr != nil {
				return hErr
			}
			files["ai-credentials.json"] = backup.FileRecord{SHA256: sum, Size: size}
		}
	}

	keybag := backup.PortableKeybag{
		Version: 2,
		AppDEKs: deks,
	}
	manifest := backup.ManifestV2{
		Format:             backup.FormatV2,
		Schema:             2,
		Version:            core.Version,
		CreatedAt:          time.Now().UTC().Unix(),
		Mode:               "full",
		HasAIVault:         hasAIVault,
		VaultKeysExcluded:  opts.excludeVaultKeys,
		MarketDataIncluded: opts.includeMarketData,
		Files:              files,
	}

	custodyPath := locateCustodySQLite(opts.absData, opts.explicitSignerDir, opts.srvCfg)
	if opts.wantCustody && custodyPath != "" {
		signerRoot := signerRootFromCustodyPath(custodyPath)
		masterKey, _, mkErr := custody.LoadMasterKeyFromDir(ctx, signerRoot, custody.Config{})
		if mkErr != nil {
			return fmt.Errorf("load signer master key from %s: %w", signerRoot, mkErr)
		}
		defer clear(masterKey)

		dstCustody := filepath.Join(stageDir, filepath.FromSlash(custodyBackupArchiveEntry))
		if err := os.MkdirAll(filepath.Dir(dstCustody), 0o700); err != nil {
			return err
		}
		if err := core.SnapshotSQLite(ctx, custodyPath, dstCustody); err != nil {
			return err
		}
		if opts.excludeVaultKeys {
			scrubDB, sErr := sql.Open("sqlite", dstCustody)
			if sErr != nil {
				return sErr
			}
			_, e1 := scrubDB.ExecContext(ctx, `UPDATE wallet_keys SET key_nonce = X'', key_ciphertext = X'' WHERE wallet_id IN (SELECT id FROM wallets WHERE role = 'vault')`)
			_, e2 := scrubDB.ExecContext(ctx, `UPDATE evm_wallets SET key_nonce = X'', key_ciphertext = X'' WHERE role = 'vault'`)
			_, e3 := scrubDB.ExecContext(ctx, `VACUUM`)
			cErr := scrubDB.Close()
			if err := errors.Join(e1, e2, e3, cErr); err != nil {
				return fmt.Errorf("scrub vault keys from custody snapshot: %w", err)
			}
		}
		cMeta, vErr := custody.VerifyCustodySnapshotWithMasterKey(ctx, dstCustody, masterKey)
		if vErr != nil {
			return vErr
		}
		sum, size, hErr := fileSHA256(dstCustody)
		if hErr != nil {
			return hErr
		}
		manifest.Files[custodyBackupArchiveEntry] = backup.FileRecord{SHA256: sum, Size: size}
		manifest.CustodyVaultIncluded = true
		manifest.CustodyMeta = &backup.CustodyMeta{
			SolanaWallets:     cMeta.SolanaWallets,
			HDRoots:           cMeta.HDRoots,
			EVMWallets:        cMeta.EVMWallets,
			HyperliquidKeys:   cMeta.HyperliquidKeys,
			LighterKeys:       cMeta.LighterKeys,
			VaultWallets:      cMeta.VaultWallets,
			VaultKeysExcluded: opts.excludeVaultKeys,
		}
		keybag.SignerMasterKey = masterKey
	} else if opts.explicitCustody && custodyPath == "" {
		return errors.New("--include-custody requested, but custody.sqlite was not found (specify --signer-data-dir if stored separately)")
	}

	if err := os.MkdirAll(filepath.Dir(opts.absOut), 0o700); err != nil {
		return err
	}
	tmpArchive, err := os.CreateTemp(filepath.Dir(opts.absOut), ".fased-backup-*.fasedbackup")
	if err != nil {
		return err
	}
	tmpPath := tmpArchive.Name()
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmpArchive.Chmod(0o600); err != nil {
		_ = tmpArchive.Close()
		return err
	}

	hdr := backup.ArchiveHeader{
		AppVersion:        core.Version,
		CreatedAt:         manifest.CreatedAt,
		Mode:              "full",
		CustodyIncluded:   manifest.CustodyVaultIncluded,
		VaultKeysExcluded: manifest.VaultKeysExcluded,
		MarketDataHistory: manifest.MarketDataIncluded,
	}
	written, err := backup.StreamEncryptedArchive(ctx, tmpArchive, stageDir, hdr, manifest, passphrase, &keybag)
	syncErr := tmpArchive.Sync()
	closeErr := tmpArchive.Close()
	if err := errors.Join(err, syncErr, closeErr); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, opts.absOut); err != nil {
		return err
	}
	tmpPath = ""
	archiveSum, _, err := fileSHA256(opts.absOut)
	if err != nil {
		return err
	}
	res := map[string]any{
		"archive":              opts.absOut,
		"format":               backup.FormatV2,
		"sha256":               archiveSum,
		"bytes":                written,
		"version":              manifest.Version,
		"fileCount":            len(manifest.Files),
		"appDekCount":          len(deks),
		"hasAiVault":           manifest.HasAIVault,
		"custodyVaultIncluded": manifest.CustodyVaultIncluded,
		"vaultKeysExcluded":    manifest.VaultKeysExcluded,
		"marketDataIncluded":   manifest.MarketDataIncluded,
	}
	if manifest.CustodyMeta != nil {
		res["custodyMeta"] = manifest.CustodyMeta
	}
	if generatedRecoveryKey != "" {
		res["recoveryKey"] = generatedRecoveryKey
	}
	if opts.jsonOut {
		return json.NewEncoder(out).Encode(res)
	}
	fmt.Fprintf(out, "Encrypted backup written: %s (%d bytes, format=%s, files=%d, deks=%d, custody=%t, sha256=%s)\n",
		opts.absOut, written, backup.FormatV2, len(manifest.Files), len(deks), manifest.CustodyVaultIncluded, archiveSum[:16])
	if generatedRecoveryKey != "" {
		fmt.Fprintf(out, "\n24-WORD RECOVERY KEY (write down offline; NEVER lose this):\n%s\n", generatedRecoveryKey)
	}
	return nil
}

func readCoreInstanceIDOffline(ctx context.Context, coreDBPath string) string {
	db, err := sql.Open("sqlite", coreDBPath)
	if err != nil {
		return ""
	}
	defer db.Close()
	var id string
	_ = db.QueryRowContext(ctx, `SELECT instance_id FROM instance WHERE id = 1`).Scan(&id)
	return strings.TrimSpace(id)
}

func runStateRestore(args []string, defaultData string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("restore", flag.ContinueOnError)
	f.SetOutput(errOut)
	dataDir := f.String("data-dir", defaultData, "target private instance state directory")
	signerDataDir := f.String("signer-data-dir", "", "optional target signer state directory if archive contains custody.sqlite")
	fromPath := f.String("from", "", "source .fasedbackup or .tar.gz backup archive path")
	passFile := f.String("passphrase-file", "", "read decryption passphrase from file (for .fasedbackup)")
	passEnv := f.String("passphrase-env", "FASED_BACKUP_PASSPHRASE", "environment variable holding decryption passphrase")
	force := f.Bool("force", false, "overwrite existing stopped state files in data-dir")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || strings.TrimSpace(*fromPath) == "" {
		return errors.New("usage: fased-app restore --from <archive> [--data-dir <dir>] [--signer-data-dir <dir>] [--passphrase-file <path>] [--force] [--json]")
	}
	visited := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { visited[fl.Name] = true })
	if !visited["data-dir"] && runtime.GOOS == "linux" && os.Geteuid() == 0 {
		if hCfg, ok := loadDoctorServerConfig(hardenedDefaultAppDataDir); ok && hCfg.Hardened && strings.TrimSpace(hCfg.DataDir) != "" {
			*dataDir = hCfg.DataDir
		} else if _, err := os.Stat(hardenedDefaultAppDataDir); err == nil {
			*dataDir = hardenedDefaultAppDataDir
		}
	}
	absData, err := filepath.Abs(*dataDir)
	if err != nil {
		return err
	}
	if err := ensureHardenedPrivateDir(absData); err != nil {
		return err
	}
	preserveUID, preserveGID := -1, -1
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		if uid, gid, ok := dirOwnerUIDGID(absData); ok && uid != 0 {
			preserveUID, preserveGID = uid, gid
		}
	}
	// Refuse restoring over a running core daemon.
	lockPath := filepath.Join(absData, "instance.lock")
	lock, err := core.LockInstance(lockPath)
	if err != nil {
		return errors.New("stop Fased before restoring into this data directory")
	}
	defer func() {
		_ = lock.Close()
		if preserveUID >= 0 && preserveGID >= 0 {
			_ = os.Chown(lockPath, preserveUID, preserveGID)
		}
	}()

	if !*force {
		if _, err := os.Stat(filepath.Join(absData, "core.sqlite")); err == nil {
			return errors.New("target data-dir already contains core.sqlite; pass --force to replace stopped state")
		}
	}

	isV2, err := core.IsBackupHeaderV2(*fromPath)
	if err != nil {
		return err
	}

	stageDir, err := os.MkdirTemp(absData, ".fased-restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)
	_ = os.Chmod(stageDir, 0o700)

	existingSrvCfg, _ := loadDoctorServerConfig(absData)
	resolveSignerRoot := func(stagedDir string) string {
		if s := strings.TrimSpace(*signerDataDir); s != "" {
			if abs, aErr := filepath.Abs(s); aErr == nil {
				return normalizeSignerRootDir(abs)
			}
		}
		if existingSrvCfg != nil && strings.TrimSpace(existingSrvCfg.SignerDataDir) != "" {
			return normalizeSignerRootDir(existingSrvCfg.SignerDataDir)
		}
		if stagedCfg, ok := loadDoctorServerConfig(stagedDir); ok && strings.TrimSpace(stagedCfg.SignerDataDir) != "" {
			return normalizeSignerRootDir(stagedCfg.SignerDataDir)
		}
		return absData
	}

	resolveRestoreTarget := func(name, signerRoot string) (string, int, int, error) {
		if name == custodyBackupArchiveEntry {
			if err := ensureHardenedPrivateDir(signerRoot); err != nil {
				return "", -1, -1, err
			}
			suid, sgid := preserveUID, preserveGID
			if runtime.GOOS == "linux" && os.Geteuid() == 0 {
				if u, g, ok := dirOwnerUIDGID(signerRoot); ok && u != 0 {
					suid, sgid = u, g
				}
			}
			return filepath.Join(signerRoot, "signer-vault", "custody.sqlite"), suid, sgid, nil
		}
		return filepath.Join(absData, filepath.FromSlash(name)), preserveUID, preserveGID, nil
	}

	if isV2 {
		passphrase, pErr := readBackupPassphrase(*passFile, *passEnv, false, errOut)
		if pErr != nil {
			return pErr
		}
		fIn, oErr := os.Open(*fromPath)
		if oErr != nil {
			return oErr
		}
		defer fIn.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		verified, vErr := backup.ExtractAndVerifyEncrypted(ctx, fIn, stageDir, passphrase, core.IsAllowedBackupStatePath)
		if vErr != nil {
			return vErr
		}
		defer func() {
			if verified.Keybag != nil {
				clear(verified.Keybag.SignerMasterKey)
				for k, v := range verified.Keybag.AppDEKs {
					clear(v)
					delete(verified.Keybag.AppDEKs, k)
				}
			}
		}()
		if verified.Manifest.Files["core.sqlite"].SHA256 == "" {
			return errors.New("backup archive is missing core.sqlite")
		}

		var dbNames []string
		for name := range verified.Manifest.Files {
			if name == "core.sqlite" || name == "agents.sqlite" || name == custodyBackupArchiveEntry || core.IsAllowedOptionalStateSQLitePath(name) {
				dbNames = append(dbNames, name)
				dbPath := filepath.Join(stageDir, filepath.FromSlash(name))
				if name == custodyBackupArchiveEntry {
					if verified.Keybag == nil || len(verified.Keybag.SignerMasterKey) != 32 {
						return errors.New("custody.sqlite present without signer master key in keybag")
					}
					if _, cErr := custody.VerifyCustodySnapshotWithMasterKey(ctx, dbPath, verified.Keybag.SignerMasterKey); cErr != nil {
						return cErr
					}
				} else {
					rep := core.InspectSQLiteHealth(ctx, dbPath)
					if !rep.Healthy {
						return fmt.Errorf("staged %s failed integrity check: %s", name, rep.QuickCheck)
					}
				}
			}
		}

		signerRoot := resolveSignerRoot(stageDir)
		if verified.Manifest.CustodyVaultIncluded {
			releaseSignerLock, lErr := custody.AcquireSignerLock(signerRoot)
			if lErr != nil {
				return errors.New("stop fased-signer before restoring custody.sqlite")
			}
			defer releaseSignerLock()
		}

		deksResealed := 0
		if verified.Keybag != nil && len(verified.Keybag.AppDEKs) > 0 {
			n, rErr := core.ResealPortableAppDEKs(ctx, absData, providersecrets.Native{}, verified.Keybag.AppDEKs, preserveUID, preserveGID)
			if rErr != nil {
				return rErr
			}
			deksResealed = n
		}

		if verified.Manifest.CustodyVaultIncluded && verified.Keybag != nil && len(verified.Keybag.SignerMasterKey) == 32 {
			if _, rErr := custody.ResealMasterKey(ctx, signerRoot, custody.Config{}, verified.Keybag.SignerMasterKey); rErr != nil {
				return fmt.Errorf("re-seal signer master key into %s: %w", signerRoot, rErr)
			}
		}

		for _, dbName := range dbNames {
			target, _, _, tErr := resolveRestoreTarget(dbName, signerRoot)
			if tErr != nil {
				return tErr
			}
			_ = os.Remove(target + "-wal")
			_ = os.Remove(target + "-shm")
		}

		restored := make([]string, 0, len(verified.Manifest.Files))
		for name := range verified.Manifest.Files {
			src := filepath.Join(stageDir, filepath.FromSlash(name))
			dst, uid, gid, tErr := resolveRestoreTarget(name, signerRoot)
			if tErr != nil {
				return tErr
			}
			if err := backup.CopyFileAtomicStreaming(src, dst, uid, gid); err != nil {
				return err
			}
			restored = append(restored, name)
		}
		sort.Strings(restored)
		res := map[string]any{
			"restored":        true,
			"format":          backup.FormatV2,
			"dataDir":         absData,
			"signerDataDir":   signerRoot,
			"files":           restored,
			"appDeksResealed": deksResealed,
			"custodyRestored": verified.Manifest.CustodyVaultIncluded,
			"version":         verified.Manifest.Version,
		}
		if *jsonOut {
			return json.NewEncoder(out).Encode(res)
		}
		fmt.Fprintf(out, "Restored %d file(s) and re-sealed %d app key(s) into %s (custody=%t)\n", len(restored), deksResealed, absData, verified.Manifest.CustodyVaultIncluded)
		return nil
	}

	// Legacy fased-backup/1 (.tar.gz) restore path.
	archiveFile, err := os.Open(*fromPath)
	if err != nil {
		return err
	}
	defer archiveFile.Close()
	gz, err := gzip.NewReader(archiveFile)
	if err != nil {
		return fmt.Errorf("invalid gzip backup archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	// Schema 1 backups may include this retired store. Verify it in staging
	// only, preserving the original archive and any existing target files.
	const retiredDecisionStore = "integrations/decision.sqlite"
	isAllowedArchiveEntry := func(rel string) bool {
		return rel == "backup-manifest.json" || rel == retiredDecisionStore || core.IsAllowedBackupStatePath(rel)
	}
	isSQLiteArchiveEntry := func(rel string) bool {
		return rel == "core.sqlite" || rel == "agents.sqlite" || rel == custodyBackupArchiveEntry || core.IsAllowedOptionalStateSQLitePath(rel)
	}
	extracted := map[string]string{}
	copyBuf := make([]byte, 32*1024)
	for {
		hdr, nextErr := tr.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return fmt.Errorf("corrupt tar backup archive: %w", nextErr)
		}
		if hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("refusing non-regular archive entry: %s", hdr.Name)
		}
		if strings.Contains(hdr.Name, "\\") {
			return fmt.Errorf("unexpected archive entry: %s", hdr.Name)
		}
		name := path.Clean(hdr.Name)
		if name != hdr.Name || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "..") || !isAllowedArchiveEntry(name) {
			return fmt.Errorf("unexpected archive entry: %s", hdr.Name)
		}
		if hdr.Size < 0 || hdr.Size > maxRestoreArchiveFileBytes {
			return fmt.Errorf("archive entry exceeds size bound: %s", name)
		}
		dst := filepath.Join(stageDir, filepath.FromSlash(name))
		if mkErr := os.MkdirAll(filepath.Dir(dst), 0o700); mkErr != nil {
			return mkErr
		}
		w, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, copyErr := io.CopyBuffer(io.MultiWriter(w, h), io.LimitReader(tr, maxRestoreArchiveFileBytes+1), copyBuf)
		closeErr := w.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			return err
		}
		if n != hdr.Size {
			return fmt.Errorf("truncated archive entry: %s", name)
		}
		extracted[name] = hex.EncodeToString(h.Sum(nil))
	}

	manifestRaw, err := os.ReadFile(filepath.Join(stageDir, "backup-manifest.json"))
	if err != nil {
		return errors.New("backup archive is missing backup-manifest.json")
	}
	var manifest stateBackupManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil || manifest.Schema != 1 || manifest.Files["core.sqlite"] == "" {
		return errors.New("invalid backup-manifest.json")
	}
	_, hasRetiredStore := extracted[retiredDecisionStore]
	if hasRetiredStore {
		if _, listed := manifest.Files[retiredDecisionStore]; !listed {
			return fmt.Errorf("%s missing from backup manifest", retiredDecisionStore)
		}
	}
	var dbNames []string
	hasCustody := false
	for name, wantSum := range manifest.Files {
		if !isAllowedArchiveEntry(name) || name == "backup-manifest.json" {
			return fmt.Errorf("disallowed file in backup manifest: %s", name)
		}
		gotSum, ok := extracted[name]
		if !ok || gotSum != wantSum {
			return fmt.Errorf("checksum mismatch for %s in backup archive", name)
		}
		if name == retiredDecisionStore || isSQLiteArchiveEntry(name) {
			dbNames = append(dbNames, name)
		}
		if name == custodyBackupArchiveEntry {
			hasCustody = true
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, dbName := range dbNames {
		rep := core.InspectSQLiteHealth(ctx, filepath.Join(stageDir, filepath.FromSlash(dbName)))
		if !rep.Healthy {
			return fmt.Errorf("staged %s failed integrity check: %s", dbName, rep.QuickCheck)
		}
	}

	signerRoot := resolveSignerRoot(stageDir)
	if hasCustody {
		releaseSignerLock, lErr := custody.AcquireSignerLock(signerRoot)
		if lErr != nil {
			return errors.New("stop fased-signer before restoring custody.sqlite")
		}
		defer releaseSignerLock()
	}

	for _, dbName := range dbNames {
		if dbName == retiredDecisionStore {
			continue
		}
		target, _, _, tErr := resolveRestoreTarget(dbName, signerRoot)
		if tErr != nil {
			return tErr
		}
		_ = os.Remove(target + "-wal")
		_ = os.Remove(target + "-shm")
	}

	restored := make([]string, 0, len(manifest.Files))
	for name := range manifest.Files {
		if name == retiredDecisionStore {
			continue
		}
		src := filepath.Join(stageDir, filepath.FromSlash(name))
		dst, uid, gid, tErr := resolveRestoreTarget(name, signerRoot)
		if tErr != nil {
			return tErr
		}
		if err := backup.CopyFileAtomicStreaming(src, dst, uid, gid); err != nil {
			return err
		}
		restored = append(restored, name)
	}
	sort.Strings(restored)
	res := map[string]any{
		"restored": true,
		"dataDir":  absData,
		"files":    restored,
		"version":  manifest.Version,
	}
	if hasRetiredStore {
		res["skippedFiles"] = []string{retiredDecisionStore}
	}
	if *jsonOut {
		return json.NewEncoder(out).Encode(res)
	}
	fmt.Fprintf(out, "Restored %d file(s) into %s\n", len(restored), absData)
	if hasRetiredStore {
		fmt.Fprintf(out, "Skipped retired database %s (verified and retained in the original archive)\n", retiredDecisionStore)
	}
	return nil
}
