package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"golang.org/x/term"
)

const (
	custodyBackupArchiveEntry  = backup.CustodyArchiveEntry
	custodyBackupExclusionNote = "Custody wallet vault (custody.sqlite) is not included in app-state backups by default. Run `fased-app backup --full --out <file.fasedbackup>` for a complete encrypted portable backup, or re-run with --include-custody."
)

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

type backupCLI struct{ signer custody.Config }

func (cli backupCLI) command(action string, args []string, out, errOut io.Writer) error {
	defaultData, err := defaultDir()
	if err != nil {
		return err
	}
	if action == "backup" {
		if len(args) > 0 && args[0] == "signer-key" {
			f := flag.NewFlagSet("backup signer-key", flag.ContinueOnError)
			f.SetOutput(errOut)
			root := f.String("signer-data-dir", defaultData, "signer state root")
			dst := f.String("out", "", "save independent recovery key to a new private file")
			src := f.String("from", "", "import a separate signer recovery key")
			if err := f.Parse(args[1:]); err != nil {
				return err
			}
			if f.NArg() != 0 || strings.TrimSpace(*root) == "" || (*dst == "") == (*src == "") {
				return errors.New("usage: backup signer-key [--signer-data-dir dir] (--out file | --from file)")
			}
			rootPath, err := filepath.Abs(*root)
			if err != nil {
				return err
			}
			rootPath = normalizeSignerRootDir(rootPath)
			release, err := custody.AcquireSignerLock(rootPath)
			if err != nil {
				return errors.New("stop the signer before provisioning its recovery key")
			}
			defer release()
			return custody.ProvisionSignerRecovery(context.Background(), rootPath, cli.signer, *dst, *src)
		}
		if len(args) > 0 && args[0] == "verify" {
			return cli.runStateBackupVerify(args[1:], out, errOut)
		}
		return cli.runStateBackup(args, defaultData, out, errOut)
	}
	return cli.runStateRestore(args, defaultData, out, errOut)
}

// Publish only after the stream, sync and close have succeeded.
func publishBackup(ctx context.Context, dst string, write func(io.Writer) error) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(dst), ".fased-backup-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close(), ctx.Err()); err != nil {
		return err
	}
	return os.Rename(f.Name(), dst)
}

func extractOffline(ctx context.Context, src io.Reader, stage, pass string, recovery *custody.OfflineRecovery) (*backup.VerifiedArchive, core.BackupVerifyResult, error) {
	v, err := backup.ExtractForOffline(ctx, src, stage, pass, core.IsAllowedBackupStatePath, recovery.Legacy)
	if err != nil {
		return nil, core.BackupVerifyResult{}, err
	}
	return core.ValidateBackupFiles(ctx, stage, v, recovery.Verify)
}

func (cli backupCLI) runStateBackupVerify(args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("backup verify", flag.ContinueOnError)
	f.SetOutput(errOut)
	fromPath := f.String("from", "", "source .fasedbackup archive path")
	defaultRoot, err := defaultDir()
	if err != nil {
		return err
	}
	signerDir := f.String("signer-data-dir", defaultRoot, "signer state root for vault verification")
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

	input, err := os.Open(absFrom)
	if err != nil {
		return err
	}
	defer input.Close()
	stage, cleanup, err := backup.NewStage("")
	if err != nil {
		return err
	}
	defer cleanup()
	recovery := custody.OfflineRecovery{Config: cli.signer, Root: normalizeSignerRootDir(*signerDir)}
	defer recovery.Clear()
	archive, res, err := extractOffline(ctx, input, stage, passphrase, &recovery)
	if err == nil {
		archive.Keybag.Clear()
	}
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

func (cli backupCLI) runStateBackup(args []string, defaultData string, out, errOut io.Writer) error {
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
		return cli.runFullEncryptedCLIBackup(fullCLIBackupOpts{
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

	stageDir, cleanup, err := backup.NewStage(absData)
	if err != nil {
		return err
	}
	defer cleanup()

	// Legacy .tar.gz or --zero-secrets mode.
	includeSealed := !*zeroSecrets
	// Keep backwards compat: legacy tar.gz includes marketdata unless --zero-secrets and not requested.
	includeMD := *includeMarketData || (!*zeroSecrets && !visited["include-marketdata"])
	stagedFiles, err := core.StageStateFilesForBackup(ctx, absData, stageDir, includeMD, includeSealed, fallbackServerCfg)
	if err != nil {
		return err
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
		if err := stagedFiles.Record(stageDir, custodyBackupArchiveEntry); err != nil {
			return err
		}
	}
	var manifest backup.ManifestV1
	if err := publishBackup(ctx, absOut, func(w io.Writer) error {
		var streamErr error
		_, manifest, streamErr = backup.StreamPlainArchive(ctx, w, stageDir, stagedFiles, core.Version, time.Now().Unix(), *zeroSecrets)
		return streamErr
	}); err != nil {
		return err
	}
	archiveSum, archiveBytes, err := backup.FileSHA256(absOut)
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

func (cli backupCLI) runFullEncryptedCLIBackup(opts fullCLIBackupOpts, out, errOut io.Writer) error {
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

	stageDir, cleanup, err := backup.NewStage(opts.absData)
	if err != nil {
		return err
	}
	defer cleanup()

	files, err := core.StageStateFilesForBackup(ctx, opts.absData, stageDir, opts.includeMarketData, true, opts.fallbackServerCfg)
	if err != nil {
		return err
	}

	var instanceID string
	if _, ok := files["ai-credentials.json"]; ok {
		instanceID = readCoreInstanceIDOffline(ctx, filepath.Join(stageDir, "core.sqlite"))
	}
	keybag, err := core.PreparePortableKeybag(ctx, opts.absData, stageDir, instanceID, providersecrets.Native{}, files)
	if err != nil {
		return err
	}
	defer keybag.Clear()
	manifest := files.FullManifest(core.Version, time.Now().Unix(), opts.excludeVaultKeys, opts.includeMarketData)
	custodyPath := locateCustodySQLite(opts.absData, opts.explicitSignerDir, opts.srvCfg)
	if opts.wantCustody && custodyPath != "" {
		signerRoot := signerRootFromCustodyPath(custodyPath)
		dstCustody := filepath.Join(stageDir, filepath.FromSlash(custodyBackupArchiveEntry))
		if err := os.MkdirAll(filepath.Dir(dstCustody), 0o700); err != nil {
			return err
		}
		if err := core.SnapshotSQLite(ctx, custodyPath, dstCustody); err != nil {
			return err
		}
		if opts.excludeVaultKeys {
			if err := custody.ExcludeVaultKeysFromSnapshot(ctx, dstCustody); err != nil {
				return err
			}
		}
		bundle, vErr := custody.SealOfflineSnapshot(ctx, signerRoot, dstCustody, cli.signer)
		cMeta := bundle.Meta
		if vErr != nil {
			return vErr
		}
		if err := files.Record(stageDir, custodyBackupArchiveEntry); err != nil {
			return err
		}
		manifest.CustodyVaultIncluded = true
		cMeta.VaultKeysExcluded = opts.excludeVaultKeys
		manifest.CustodyMeta = (*backup.CustodyMeta)(&cMeta)
		keybag.SignerBundle = bundle.SealedKey
	} else if opts.explicitCustody && custodyPath == "" {
		return errors.New("--include-custody requested, but custody.sqlite was not found (specify --signer-data-dir if stored separately)")
	}

	var written int64
	if err := publishBackup(ctx, opts.absOut, func(w io.Writer) error {
		var streamErr error
		written, streamErr = backup.StreamEncryptedArchive(ctx, w, stageDir, manifest, passphrase, &keybag)
		return streamErr
	}); err != nil {
		return err
	}
	archiveSum, _, err := backup.FileSHA256(opts.absOut)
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
		"appDekCount":          len(keybag.AppDEKs),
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
		opts.absOut, written, backup.FormatV2, len(manifest.Files), len(keybag.AppDEKs), manifest.CustodyVaultIncluded, archiveSum[:16])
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

func (cli backupCLI) runStateRestore(args []string, defaultData string, out, errOut io.Writer) error {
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

	stageDir, cleanup, err := backup.NewStage(absData)
	if err != nil {
		return err
	}
	defer cleanup()

	existingSrvCfg, _ := loadDoctorServerConfig(absData)
	resolveSignerRoot := func() string {
		if s := strings.TrimSpace(*signerDataDir); s != "" {
			if abs, aErr := filepath.Abs(s); aErr == nil {
				return normalizeSignerRootDir(abs)
			}
		}
		if existingSrvCfg != nil && strings.TrimSpace(existingSrvCfg.SignerDataDir) != "" {
			return normalizeSignerRootDir(existingSrvCfg.SignerDataDir)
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

	addFiles := func(ctx context.Context, plan *backup.Restore, names []string, signerRoot string) error {
		var databases []string
		for _, name := range names {
			dst, uid, gid, err := resolveRestoreTarget(name, signerRoot)
			if err != nil {
				return err
			}
			sqlite := core.IsSQLiteStateRelPath(name)
			if sqlite {
				databases = append(databases, dst)
			}
			plan.Add(filepath.Join(stageDir, filepath.FromSlash(name)), dst, uid, gid, sqlite)
		}
		if err := core.PrepareRestoredState(ctx, plan, stageDir, absData, names); err != nil {
			return err
		}
		// Even opening a WAL can change its sidecars. Validate every target
		// before touching the stopped databases, including those earlier in the plan.
		if err := plan.ValidateTargets(); err != nil {
			return err
		}
		for _, dst := range databases {
			if err := sqliteutil.Checkpoint(ctx, nil, dst, true); err != nil {
				return fmt.Errorf("checkpoint %s: %w", filepath.Base(dst), err)
			}
		}
		return nil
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

		recovery := custody.OfflineRecovery{Config: cli.signer, Root: resolveSignerRoot()}
		defer recovery.Clear()
		verified, summary, vErr := extractOffline(ctx, fIn, stageDir, passphrase, &recovery)
		if vErr != nil {
			return vErr
		}
		defer verified.Keybag.Clear()

		signerRoot := resolveSignerRoot()
		if verified.Manifest.CustodyVaultIncluded {
			releaseSignerLock, lErr := custody.AcquireSignerLock(signerRoot)
			if lErr != nil {
				return errors.New("stop fased-signer before restoring custody.sqlite")
			}
			defer releaseSignerLock()
		}

		var restore backup.Restore
		if verified.Keybag != nil {
			if err := restore.StageAppKeys(ctx, stageDir, absData, providersecrets.Native{}, verified.Keybag.AppDEKs, preserveUID, preserveGID); err != nil {
				return err
			}
		}
		restored := summary.Files
		if err := addFiles(ctx, &restore, restored, signerRoot); err != nil {
			return err
		}
		if err := restore.Apply(ctx, func() error {
			if !verified.Manifest.CustodyVaultIncluded {
				return nil
			}
			return recovery.Reseal(ctx)
		}); err != nil {
			return err
		}
		deksResealed := summary.AppDEKCount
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
	// The retired schema 1 store is checked in staging and never installed.
	const retiredDecisionStore = "integrations/decision.sqlite"
	manifest, err := backup.ExtractAndVerifyPlain(context.Background(), archiveFile, stageDir, func(rel string) bool {
		return rel == retiredDecisionStore || core.IsAllowedBackupStatePath(rel)
	})
	if err != nil {
		return err
	}
	_, hasRetiredStore := manifest.Files[retiredDecisionStore]
	_, hasCustody := manifest.Files[custodyBackupArchiveEntry]
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for dbName := range manifest.Files {
		if dbName != retiredDecisionStore && !core.IsSQLiteStateRelPath(dbName) {
			continue
		}
		rep := core.InspectSQLiteHealth(ctx, filepath.Join(stageDir, filepath.FromSlash(dbName)))
		if !rep.Healthy {
			return fmt.Errorf("staged %s failed integrity check: %s", dbName, rep.QuickCheck)
		}
	}

	signerRoot := resolveSignerRoot()
	if hasCustody {
		releaseSignerLock, lErr := custody.AcquireSignerLock(signerRoot)
		if lErr != nil {
			return errors.New("stop fased-signer before restoring custody.sqlite")
		}
		defer releaseSignerLock()
	}

	restored := make([]string, 0, len(manifest.Files))
	for name := range manifest.Files {
		if name != retiredDecisionStore {
			restored = append(restored, name)
		}
	}
	sort.Strings(restored)
	var restore backup.Restore
	if err := addFiles(ctx, &restore, restored, signerRoot); err != nil {
		return err
	}
	if err := restore.Apply(ctx, nil); err != nil {
		return err
	}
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
