package main

import (
	"bytes"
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
	"path/filepath"
	"runtime"
	"slices"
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

// Unlike doctor, backup and recovery must distinguish absent configuration
// from a broken location. Never guess a signer after a read or parse failure.
func selectedSignerDir(data, explicit string) (string, error) {
	if dir := strings.TrimSpace(explicit); dir != "" {
		return filepath.Abs(dir)
	}
	local := filepath.Join(data, serverConfigFile)
	path := hardenedConfigPath(data)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) && path != local {
		path = local
		info, err = os.Lstat(path)
	}
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	invalid := errors.New("cannot determine signer from server-config.json; specify --signer-data-dir")
	if !info.Mode().IsRegular() {
		return "", invalid
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if first, err := d.Token(); err != nil || first != json.Delim('{') {
		return "", invalid
	}
	var dir *string
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return "", invalid
		}
		name, ok := key.(string)
		if !ok {
			return "", invalid
		}
		if strings.EqualFold(name, "signerDataDir") {
			if dir != nil || d.Decode(&dir) != nil || dir == nil || !filepath.IsAbs(*dir) || strings.TrimSpace(*dir) != *dir {
				return "", invalid
			}
		} else if d.Decode(new(json.RawMessage)) != nil {
			return "", invalid
		}
	}
	if _, err := d.Token(); err != nil {
		return "", invalid
	}
	if _, err := d.Token(); err != io.EOF {
		return "", invalid
	}
	if dir == nil {
		return "", nil
	}
	return filepath.Clean(*dir), nil
}

func signerCandidates(data, signerDir string) []string {
	if signerDir == "" {
		return []string{filepath.Join(data, "signer-vault", "custody.sqlite")}
	}
	return []string{filepath.Join(signerDir, "signer-vault", "custody.sqlite"), filepath.Join(signerDir, "custody.sqlite")}
}

// A selected signer is authoritative. Never substitute a co-located vault
// when an isolated signer is missing or inaccessible.
func locateCustodySQLite(absData, signerDir string) (string, error) {
	var selected string
	for _, p := range signerCandidates(absData, signerDir) {
		if err := backup.CheckRestoreComplete(p); err != nil {
			return "", err
		}
		info, err := os.Lstat(p)
		if os.IsNotExist(err) {
			// A missing main file with a surviving SQLite sidecar is not an empty profile.
			for _, suffix := range []string{"-wal", "-shm", "-journal"} {
				if _, err := os.Lstat(p + suffix); !os.IsNotExist(err) {
					return "", errors.New("custody.sqlite missing or unreadable alongside SQLite recovery files")
				}
			}
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() || selected != "" {
			return "", errors.New("expected one regular custody.sqlite in the signer directory")
		}
		selected = p
	}
	return selected, nil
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
		if len(args) > 0 && args[0] == "retirement-policy" {
			if runtime.GOOS != "linux" {
				return errors.New("host retirement policy requires Linux")
			}
			self, e := os.Executable()
			if e != nil {
				return e
			}
			return retirementPolicy(args[1:], out, errOut, readEngineHashes, self)
		}
		if len(args) > 0 && args[0] == "retire-binary" {
			if len(args) != 5 || args[1] != "--binary" || args[3] != "--expect-sha256" {
				return errors.New("usage: fased-app backup retire-binary --binary <absolute-path> --expect-sha256 <trusted-digest>")
			}
			if err := core.RetireBinary(args[2], args[4]); err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, "Execute permission removed from the selected Fased engine only. Check other executables and automatic reinstalls separately.")
			return err
		}
		if len(args) > 0 && args[0] == "reserve-copy" {
			if len(args) != 3 || args[1] != "--data-dir" {
				return errors.New("usage: fased-app backup reserve-copy --data-dir <new-absolute-path>")
			}
			if err := core.ReserveRetiredCopy(args[2]); err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, "Reserved offline Core and signer destination. Keep both lock directories and retirement markers intact. No data copied.")
			return err
		}
		if len(args) > 0 && args[0] == "retire-source" {
			f := flag.NewFlagSet("backup retire-source", flag.ContinueOnError)
			f.SetOutput(errOut)
			var dir, signer, scan, expected string
			var copies, signerCopies []string
			selectRoot := func(single *string, extra *[]string) func(string) error {
				return func(path string) error {
					if !filepath.IsAbs(path) || filepath.Clean(path) != path {
						return errors.New("expected a clean absolute retirement path")
					}
					if single != nil {
						if *single != "" {
							return errors.New("repeated primary root; use a copy flag for additional roots")
						}
						*single = path
					} else {
						*extra = append(*extra, path)
					}
					return nil
				}
			}
			f.Func("data-dir", "stopped Core source to retire permanently", selectRoot(&dir, nil))
			f.Func("signer-data-dir", "stopped signer root to retire with Core (Linux)", selectRoot(&signer, nil))
			f.Func("scan-dir", "review a private offline source-only tree (Linux)", selectRoot(&scan, nil))
			f.Func("expect-inventory", "retire the reviewed inventory", func(s string) error {
				if len(s) != 64 || expected != "" {
					return errors.New("expected one inventory SHA-256")
				}
				expected = s
				return nil
			})
			f.Func("copy-data-dir", "additional stopped Core copy (repeatable)", selectRoot(nil, &copies))
			f.Func("copy-signer-data-dir", "additional stopped signer copy (repeatable)", selectRoot(nil, &signerCopies))
			if err := f.Parse(args[1:]); err != nil {
				return err
			}
			if f.NArg() != 0 || dir == "" {
				return errors.New("usage: fased-app backup retire-source --data-dir <absolute-path> [--signer-data-dir <absolute-root>] [--copy-data-dir <path>] [--copy-signer-data-dir <root>]")
			}
			if scan == "" && expected != "" || scan != "" && len(copies)+len(signerCopies) > 0 {
				return errors.New("use --scan-dir with optional --expect-inventory separately from manual copies")
			}
			if scan != "" {
				report, e := core.DiscoverRetirement(dir, signer, scan)
				if e != nil {
					return e
				}
				if expected == "" {
					return json.NewEncoder(out).Encode(report)
				}
				if expected != report.InventorySHA256 {
					return errors.New("retirement inventory changed, review again")
				}
				copies, signerCopies = report.CoreCopies, report.SignerCopies
			}
			for _, root := range append([]string{dir}, copies...) {
				configured, e := selectedSignerDir(root, "")
				if e != nil {
					return e
				}
				if configured != "" && configured != signer && !slices.Contains(signerCopies, configured) {
					return errors.New("include every configured signer root explicitly")
				}
			}
			if err := core.RetireReviewedSources(dir, signer, copies, signerCopies, scan, expected); err != nil {
				return err
			}
			if len(copies)+len(signerCopies) > 0 {
				n := len(signerCopies)
				if signer != "" {
					n++
				}
				_, err = fmt.Fprintf(out, "Retired %d selected Core and %d selected signer directories. Keep any other copies offline.\n", 1+len(copies), n)
				return err
			}
			if signer != "" {
				_, err = fmt.Fprintln(out, "Core and selected signer retired locally. Keep other copies offline.")
			} else {
				_, err = fmt.Fprintln(out, "Core source retired locally. Keep other copies and independent signers offline.")
			}
			return err
		}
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
	// A second writer can win after the CLI preflight. Publish only if the
	// destination is still absent, without exposing a partially written file.
	return publishNewArchive(f.Name(), dst)
}

func extractOffline(ctx context.Context, src io.Reader, stage, pass string, recovery *custody.OfflineRecovery) (*backup.VerifiedArchive, core.BackupVerifyResult, error) {
	digest := sha256.New()
	v, err := backup.ExtractForOffline(ctx, io.TeeReader(src, digest), stage, pass, core.IsAllowedBackupStatePath, recovery.Legacy)
	if err != nil {
		return nil, core.BackupVerifyResult{}, err
	}
	v, res, err := core.ValidateBackupFiles(ctx, stage, v, recovery.Verify)
	if err == nil {
		res.ArchiveSHA256 = hex.EncodeToString(digest.Sum(nil))
	}
	return v, res, err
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
	if f.NArg() != 0 || strings.TrimSpace(*fromPath) == "" || strings.TrimSpace(*signerDir) == "" {
		return errors.New("usage: fased-app backup verify --from <file.fasedbackup> [--signer-data-dir <dir>] [--passphrase-file <path>] [--passphrase-env <VAR>] [--json]")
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
	fmt.Fprintf(out, "Archive SHA-256: %s\n", res.ArchiveSHA256)
	fmt.Fprintf(out, "Verified %s (%s, version=%s, files=%d, dbs=%d, deks=%d, custody=%t)\n",
		absFrom, res.Format, res.Version, res.FileCount, res.DatabaseCount, res.AppDEKCount, res.CustodyIncluded)
	if res.CustodyMeta != nil {
		fmt.Fprintf(out, "Custody vault: solana=%d hdRoots=%d evm=%d hyperliquid=%d lighter=%d vaults=%d (vaultKeysExcluded=%t)\n",
			res.CustodyMeta.SolanaWallets, res.CustodyMeta.HDRoots, res.CustodyMeta.EVMWallets, res.CustodyMeta.HyperliquidKeys, res.CustodyMeta.LighterKeys, res.CustodyMeta.VaultWallets, res.CustodyMeta.VaultKeysExcluded)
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
	outPath := f.String("out", "", "new archive path (.fasedbackup or .tar.gz), must not already exist")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || strings.TrimSpace(*outPath) == "" {
		return errors.New("usage: fased-app backup [--full | --zero-secrets] --out <archive> [--data-dir <dir>] [--signer-data-dir <dir>] [--include-custody] [--exclude-vault-keys] [--include-marketdata] [--generate-recovery-key] [--passphrase-file <path>] [--json]")
	}
	visited := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { visited[fl.Name] = true })
	if visited["signer-data-dir"] && strings.TrimSpace(*signerDataDir) == "" {
		return errors.New("--signer-data-dir requires a directory")
	}
	if *excludeVaultKeys && !*fullMode {
		return errors.New("--exclude-vault-keys requires --full")
	}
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
	if _, err := os.Lstat(absOut); err == nil {
		return errors.New("backup destination already exists; choose a new archive path")
	} else if !os.IsNotExist(err) {
		return err
	}
	coreDBPath := filepath.Join(absData, "core.sqlite")
	if _, err := os.Stat(coreDBPath); err != nil {
		return fmt.Errorf("core.sqlite not found in %s", absData)
	}
	signerDir, err := selectedSignerDir(absData, *signerDataDir)
	if err != nil {
		return err
	}
	custodyPath, selectionErr := locateCustodySQLite(absData, signerDir)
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
		if wantCustody && selectionErr != nil {
			return selectionErr
		}
		if *excludeVaultKeys && (!wantCustody || custodyPath == "") {
			return errors.New("--exclude-vault-keys requires an included custody.sqlite")
		}
		if wantCustody && custodyPath == "" && (signerDir != "" || *includeCustody) {
			return errors.New("custody.sqlite not found for the requested signer (check --signer-data-dir)")
		}
		return cli.runFullEncryptedCLIBackup(fullCLIBackupOpts{
			absData:           absData,
			absOut:            absOut,
			custodyPath:       custodyPath,
			fallbackServerCfg: fallbackServerCfg,
			wantCustody:       wantCustody,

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
	if *includeCustody && !*zeroSecrets {
		if selectionErr != nil {
			return selectionErr
		}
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
	fmt.Fprintf(out, "Backup written: %s (%d bytes, sha256=%s)\n", absOut, archiveBytes, archiveSum)
	if !manifest.CustodyVaultIncluded && custodyPath != "" && !*zeroSecrets {
		fmt.Fprintf(errOut, "Note: %s\n", custodyBackupExclusionNote)
	}
	return nil
}

type fullCLIBackupOpts struct {
	absData           string
	absOut            string
	custodyPath       string
	fallbackServerCfg string
	wantCustody       bool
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
	if !backup.ValidNewPassphrase(passphrase) {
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
	custodyPath := opts.custodyPath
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
		if err := core.CheckBackupReferences(ctx, dstCustody); err != nil {
			return err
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
		if err := custody.CheckSnapshotInventory(ctx, dstCustody, cMeta); err != nil {
			return err
		}
		manifest.CustodyMeta = (*backup.CustodyMeta)(&cMeta)
		keybag.SignerBundle = bundle.SealedKey
	}

	var written int64
	if err := publishBackup(ctx, opts.absOut, func(w io.Writer) error {
		if err := files.CheckClusterGeneration(opts.absData); err != nil {
			return err
		}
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
		opts.absOut, written, backup.FormatV2, len(manifest.Files), len(keybag.AppDEKs), manifest.CustodyVaultIncluded, archiveSum)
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
	expected := f.String("expect-sha256", "", "full archive SHA-256 saved independently at export or verification")
	force := f.Bool("force", false, "overwrite existing stopped state files in data-dir")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || strings.TrimSpace(*fromPath) == "" {
		return errors.New("usage: fased-app restore --from <archive> [--expect-sha256 <digest>] [--data-dir <dir>] [--signer-data-dir <dir>] [--passphrase-file <path>] [--force] [--json]")
	}
	visited := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { visited[fl.Name] = true })
	if visited["expect-sha256"] {
		if _, err := hex.DecodeString(*expected); len(*expected) != 64 || err != nil {
			return errors.New("expected full archive SHA-256")
		}
	}
	if visited["signer-data-dir"] && strings.TrimSpace(*signerDataDir) == "" {
		return errors.New("--signer-data-dir requires a directory")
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
	if err := core.CheckSourceActive(absData); err != nil {
		return err
	}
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

	if err := core.CheckSourceActive(absData); err != nil {
		return err
	}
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

	signerDir, err := selectedSignerDir(absData, *signerDataDir)
	if err != nil {
		return err
	}
	signerRoot := absData
	if signerDir != "" {
		signerRoot = normalizeSignerRootDir(signerDir)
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

	recovery := custody.OfflineRecovery{Config: cli.signer, Root: signerRoot}
	defer recovery.Clear()
	addFiles := func(ctx context.Context, plan *backup.Restore, names []string, signerRoot string) error {
		var databases []string
		var signerTarget string
		for _, name := range names {
			dst, uid, gid, err := resolveRestoreTarget(name, signerRoot)
			if err != nil {
				return err
			}
			if name == custodyBackupArchiveEntry {
				signerTarget = dst
				// Do not create a second signer layout that the next backup
				// cannot disambiguate. Recheck sidecars at replacement too.
				// The explicit vault subdirectory shares the parent lock and
				// key seal. Do not strand a direct-layout signer under that lock.
				if signerDir != "" && signerDir != signerRoot {
					plan.RequireAbsent(filepath.Join(signerRoot, "custody.sqlite"))
				}
				for _, other := range signerCandidates(absData, signerDir) {
					if other != dst {
						plan.RequireAbsent(other)
					}
				}
				if err := recovery.PrepareRestore(ctx, filepath.Join(stageDir, filepath.FromSlash(name))); err != nil {
					return fmt.Errorf("prepare replacement signer: %w", err)
				}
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
		if signerTarget != "" {
			if err := custody.CheckOfflineDestination(ctx, signerTarget); err != nil {
				return fmt.Errorf("cannot replace destination signer: %w", err)
			}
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

		verified, summary, vErr := extractOffline(ctx, fIn, stageDir, passphrase, &recovery)
		if vErr != nil {
			return vErr
		}
		defer verified.Keybag.Clear()
		if *expected != "" && !strings.EqualFold(*expected, summary.ArchiveSHA256) {
			return errors.New("archive SHA-256 mismatch")
		}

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
		restored := slices.DeleteFunc(slices.Clone(summary.Files), func(name string) bool { return name == backup.HostConfigEntry })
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
		if len(summary.Warnings) > 0 {
			res["warnings"] = summary.Warnings
			if !*jsonOut {
				for _, warning := range summary.Warnings {
					fmt.Fprintln(errOut, "Note:", warning)
				}
			}
		}
		if len(restored) != len(summary.Files) {
			res["skippedFiles"] = []string{backup.HostConfigEntry}
			if !*jsonOut {
				fmt.Fprintln(out, "Retained destination server settings. Source settings remain in the archive.")
			}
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
	digest := sha256.New()
	manifest, err := backup.ExtractAndVerifyPlain(context.Background(), io.TeeReader(archiveFile, digest), stageDir, func(rel string) bool {
		return rel == retiredDecisionStore || core.IsAllowedBackupStatePath(rel)
	})
	if err != nil {
		return err
	}
	if *expected != "" && !strings.EqualFold(*expected, hex.EncodeToString(digest.Sum(nil))) {
		return errors.New("archive SHA-256 mismatch")
	}
	var skipped []string
	_, hasCustody := manifest.Files[custodyBackupArchiveEntry]
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for dbName := range manifest.Files {
		if dbName != retiredDecisionStore && !core.IsSQLiteStateRelPath(dbName) {
			continue
		}
		dbPath := filepath.Join(stageDir, filepath.FromSlash(dbName))
		if err := core.CheckBackupReferences(ctx, dbPath); err != nil {
			return err
		}
		rep := core.InspectSQLiteHealth(ctx, dbPath)
		if !rep.Healthy {
			return fmt.Errorf("staged %s failed integrity check: %s", dbName, rep.QuickCheck)
		}
	}

	if hasCustody {
		releaseSignerLock, lErr := custody.AcquireSignerLock(signerRoot)
		if lErr != nil {
			return errors.New("stop fased-signer before restoring custody.sqlite")
		}
		defer releaseSignerLock()
	}

	restored := make([]string, 0, len(manifest.Files))
	for name := range manifest.Files {
		if name == retiredDecisionStore || name == backup.HostConfigEntry {
			skipped = append(skipped, name)
		} else {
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
	if len(skipped) > 0 {
		sort.Strings(skipped)
		res["skippedFiles"] = skipped
	}
	if *jsonOut {
		return json.NewEncoder(out).Encode(res)
	}
	fmt.Fprintf(out, "Restored %d file(s) into %s\n", len(restored), absData)
	for _, name := range skipped {
		fmt.Fprintf(out, "Skipped %s (verified and retained in the original archive)\n", name)
	}
	return nil
}
