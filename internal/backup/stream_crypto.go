package backup

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/vault"
)

const (
	// MagicV2 is the 8-byte file magic prefix for streaming encrypted .fasedbackup archives.
	MagicV2 = "FASEDBK2"
	// FormatV2 is the canonical backup archive format identifier.
	FormatV2 = "fased-backup/2"
	// DefaultChunkSize is the plaintext chunk size for streaming AES-256-GCM framing (64 KiB).
	DefaultChunkSize = 64 * 1024
	// MinChunkSize / MaxChunkSize bound accepted header chunk sizes on decrypt.
	MinChunkSize = 4 * 1024
	MaxChunkSize = 1024 * 1024
	// MaxHeaderBytes caps plaintext authenticated header size (16 KiB).
	MaxHeaderBytes = 16 * 1024
	// MinPassphraseLength enforces strong passphrases for encrypted backups.
	MinPassphraseLength = 12
	// KeybagEntryName is the tar entry path for the nested portable keybag.
	KeybagEntryName = "keybag.enc"
	// ManifestEntryName is the tar entry path for the SHA-256 manifest.
	ManifestEntryName = "backup-manifest.json"

	keybagPurpose = "fased-backup-keybag:v2"
	keybagAAD     = "fased-backup-keybag:v2"
)

var (
	ErrInvalidFormat     = errors.New("invalid encrypted backup format")
	ErrInvalidPassphrase = errors.New("incorrect backup passphrase or corrupted header")
	ErrArchiveCorrupt    = errors.New("encrypted backup archive failed integrity verification")
	ErrWeakPassphrase    = errors.New("backup passphrase must be at least 12 characters")
)

// ArchiveHeader is the plaintext authenticated metadata prefixed to every .fasedbackup file.
// Its exact serialized bytes are hashed into the GCM AAD of every chunk so any tampering
// fails decryption immediately.
type ArchiveHeader struct {
	Format            string `json:"format"`
	KDF               string `json:"kdf"`
	KDFTime           uint32 `json:"kdfTime"`
	KDFMemory         uint32 `json:"kdfMemory"`
	KDFThreads        uint8  `json:"kdfThreads"`
	Salt              []byte `json:"salt"`
	NoncePrefix       []byte `json:"noncePrefix"`
	ChunkSize         uint32 `json:"chunkSize"`
	CreatedAt         int64  `json:"createdAt"`
	AppVersion        string `json:"appVersion"`
	Mode              string `json:"mode"`
	CustodyIncluded   bool   `json:"custodyIncluded"`
	VaultKeysExcluded bool   `json:"vaultKeysExcluded,omitempty"`
	MarketDataHistory bool   `json:"marketDataHistory,omitempty"`
}

// CustodyMeta summarizes the custody vault contents included in a backup.
type CustodyMeta struct {
	SolanaWallets     int  `json:"solanaWallets"`
	HDRoots           int  `json:"hdRoots"`
	EVMWallets        int  `json:"evmWallets"`
	HyperliquidKeys   int  `json:"hyperliquidKeys"`
	LighterKeys       int  `json:"lighterKeys,omitempty"`
	VaultWallets      int  `json:"vaultWallets"`
	VaultKeysExcluded bool `json:"vaultKeysExcluded,omitempty"`
}

// PortableKeybag holds unwrapped raw 32-byte DEKs + optional opaque signer bundle inside keybag.enc.
type PortableKeybag struct {
	Version      int               `json:"version"`
	AppDEKs      map[string][]byte `json:"appDeks,omitempty"`
	SignerBundle []byte            `json:"signerBundle,omitempty"`
	CustodyMeta  *CustodyMeta      `json:"custodyMeta,omitempty"`
}

// Clear wipes every raw key byte held in memory.
func (k *PortableKeybag) Clear() {
	if k == nil {
		return
	}
	for name, raw := range k.AppDEKs {
		clear(raw)
		delete(k.AppDEKs, name)
	}
	clear(k.SignerBundle)
	k.SignerBundle = nil
}

// IsEncryptedBackupPrefix reports whether prefix starts with the fased-backup/2 magic bytes.
func IsEncryptedBackupPrefix(prefix []byte) bool {
	return len(prefix) >= len(MagicV2) && bytes.Equal(prefix[:len(MagicV2)], []byte(MagicV2))
}

func defaultKDFParams() (uint32, uint32, uint8) {
	if !onchain.IsReleaseBuild() && testing.Testing() && os.Getenv("FASED_FAST_TEST_KDF") == "1" {
		return 1, 16 * 1024, 1
	}
	return vault.ProdKDFTime, vault.ProdKDFMemory, vault.ProdKDFThreads
}

func validateHeaderKDF(h ArchiveHeader) error {
	if h.Format != FormatV2 {
		return fmt.Errorf("%w: unsupported format %q", ErrInvalidFormat, h.Format)
	}
	if h.KDF != "argon2id" {
		return fmt.Errorf("%w: unsupported kdf %q", ErrInvalidFormat, h.KDF)
	}
	minTime := uint32(1)
	minMem := uint32(16 * 1024)
	if onchain.IsReleaseBuild() || !testing.Testing() {
		minTime = vault.ProdKDFTime
		minMem = vault.ProdKDFMemory
	}
	if h.KDFTime < minTime || h.KDFTime > 16 || h.KDFMemory < minMem || h.KDFMemory > 512*1024 || h.KDFThreads < 1 || h.KDFThreads > 16 {
		return fmt.Errorf("%w: kdf parameters out of bounds", ErrInvalidFormat)
	}
	if len(h.Salt) != 16 || len(h.NoncePrefix) != 4 {
		return fmt.Errorf("%w: invalid salt or nonce prefix length", ErrInvalidFormat)
	}
	if h.ChunkSize < MinChunkSize || h.ChunkSize > MaxChunkSize {
		return fmt.Errorf("%w: chunk size out of bounds", ErrInvalidFormat)
	}
	return nil
}

func makeChunkNonce(prefix []byte, seq uint64) [12]byte {
	var nonce [12]byte
	copy(nonce[0:4], prefix[0:4])
	binary.BigEndian.PutUint64(nonce[4:12], seq)
	return nonce
}

func makeChunkAAD(hdrHash [32]byte, seq uint64, finalFlag byte) [41]byte {
	var aad [41]byte
	copy(aad[0:32], hdrHash[:])
	binary.BigEndian.PutUint64(aad[32:40], seq)
	aad[40] = finalFlag
	return aad
}

// SealKeybag wraps PortableKeybag under an HKDF-derived subkey from streamKey.
func SealKeybag(streamKey []byte, bag PortableKeybag) ([]byte, error) {
	if len(streamKey) != 32 {
		return nil, errors.New("invalid stream key length")
	}
	bag.Version = 2
	subkey, err := providersecrets.DeriveSubkey(streamKey, keybagPurpose)
	if err != nil {
		return nil, err
	}
	defer clear(subkey)

	plain, err := json.Marshal(bag)
	if err != nil {
		return nil, err
	}
	defer clear(plain)

	nonce, err := vault.RandomBytes(12)
	if err != nil {
		return nil, err
	}
	ct, err := vault.SealAESGCM(subkey, nonce, plain, []byte(keybagAAD))
	if err != nil {
		return nil, err
	}
	env := struct {
		Version    int    `json:"version"`
		Nonce      []byte `json:"nonce"`
		Ciphertext []byte `json:"ciphertext"`
	}{
		Version:    2,
		Nonce:      nonce,
		Ciphertext: ct,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// OpenKeybag decrypts and decodes keybag.enc using an HKDF-derived subkey from streamKey.
func openKeybag(streamKey, raw []byte, legacy func([]byte) error) (PortableKeybag, error) {
	if len(streamKey) != 32 {
		return PortableKeybag{}, errors.New("invalid stream key length")
	}
	var env struct {
		Version    int    `json:"version"`
		Nonce      []byte `json:"nonce"`
		Ciphertext []byte `json:"ciphertext"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Version != 2 || len(env.Nonce) != 12 || len(env.Ciphertext) < 16 {
		return PortableKeybag{}, ErrArchiveCorrupt
	}
	subkey, err := providersecrets.DeriveSubkey(streamKey, keybagPurpose)
	if err != nil {
		return PortableKeybag{}, err
	}
	defer clear(subkey)

	plain, err := vault.OpenAESGCM(subkey, env.Nonce, env.Ciphertext, []byte(keybagAAD))
	if err != nil {
		return PortableKeybag{}, ErrInvalidPassphrase
	}
	defer clear(plain)

	var decoded struct {
		PortableKeybag
		Legacy []byte `json:"signerMasterKey"`
	}
	err = json.Unmarshal(plain, &decoded)
	defer clear(decoded.Legacy)
	bag := decoded.PortableKeybag
	if err != nil || bag.Version != 2 {
		bag.Clear()
		return PortableKeybag{}, ErrArchiveCorrupt
	}
	if decoded.Legacy != nil {
		if legacy == nil || len(decoded.Legacy) != 32 || bag.SignerBundle != nil {
			bag.Clear()
			return PortableKeybag{}, errors.New("legacy signer backup requires offline CLI recovery")
		}
		if err := legacy(decoded.Legacy); err != nil {
			bag.Clear()
			return PortableKeybag{}, err
		}
	}
	return bag, nil
}

// EncryptWriter streams plaintext through chunked AES-256-GCM frames directly to dst.
type EncryptWriter struct {
	dst         io.Writer
	gcm         cipher.AEAD
	streamKey   []byte
	hdrHash     [32]byte
	noncePrefix [4]byte
	chunkSize   int
	buf         []byte
	seq         uint64
	written     int64
	closed      bool
}

// ValidNewPassphrase counts code points, not encoded bytes. Never apply
// creation policy to old archives or trim the bytes used to derive the key.
func ValidNewPassphrase(pass string) bool {
	return utf8.ValidString(pass) && utf8.RuneCountInString(pass) >= MinPassphraseLength && strings.TrimSpace(pass) != ""
}

// NewEncryptWriter initializes an encrypted .fasedbackup stream and writes the authenticated header.
// The returned streamKey copy may be used to seal keybag.enc and must be cleared by the caller.
func NewEncryptWriter(dst io.Writer, passphrase string, hdr ArchiveHeader) (*EncryptWriter, []byte, error) {
	if !ValidNewPassphrase(passphrase) {
		return nil, nil, ErrWeakPassphrase
	}
	salt, err := vault.RandomBytes(16)
	if err != nil {
		return nil, nil, err
	}
	prefix, err := vault.RandomBytes(4)
	if err != nil {
		return nil, nil, err
	}
	t, mem, threads := defaultKDFParams()
	hdr.Format = FormatV2
	hdr.KDF = "argon2id"
	hdr.KDFTime = t
	hdr.KDFMemory = mem
	hdr.KDFThreads = threads
	hdr.Salt = salt
	hdr.NoncePrefix = prefix
	if hdr.ChunkSize == 0 {
		hdr.ChunkSize = DefaultChunkSize
	}
	if err := validateHeaderKDF(hdr); err != nil {
		return nil, nil, err
	}
	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return nil, nil, err
	}
	if len(hdrJSON) > MaxHeaderBytes {
		return nil, nil, errors.New("backup header exceeds maximum size")
	}

	streamKey := vault.DeriveKey(passphrase, hdr.Salt, hdr.KDFTime, hdr.KDFMemory, hdr.KDFThreads)
	block, err := aes.NewCipher(streamKey)
	if err != nil {
		clear(streamKey)
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		clear(streamKey)
		return nil, nil, err
	}

	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(hdrJSON)))
	n1, err := dst.Write([]byte(MagicV2))
	if err != nil {
		clear(streamKey)
		return nil, nil, err
	}
	n2, err := dst.Write(lenBuf[:])
	if err != nil {
		clear(streamKey)
		return nil, nil, err
	}
	n3, err := dst.Write(hdrJSON)
	if err != nil {
		clear(streamKey)
		return nil, nil, err
	}

	ew := &EncryptWriter{
		dst:       dst,
		gcm:       gcm,
		streamKey: append([]byte(nil), streamKey...),
		hdrHash:   sha256.Sum256(hdrJSON),
		chunkSize: int(hdr.ChunkSize),
		buf:       make([]byte, 0, int(hdr.ChunkSize)),
		written:   int64(n1 + n2 + n3),
	}
	copy(ew.noncePrefix[:], prefix)
	return ew, streamKey, nil
}

func (ew *EncryptWriter) flushChunk(finalFlag byte) error {
	plain := make([]byte, 1+len(ew.buf))
	plain[0] = finalFlag
	copy(plain[1:], ew.buf)
	defer clear(plain)

	nonce := makeChunkNonce(ew.noncePrefix[:], ew.seq)
	aad := makeChunkAAD(ew.hdrHash, ew.seq, finalFlag)
	ct := ew.gcm.Seal(nil, nonce[:], plain, aad[:])

	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ct)))
	n1, err := ew.dst.Write(lenBuf[:])
	if err != nil {
		return err
	}
	n2, err := ew.dst.Write(ct)
	if err != nil {
		return err
	}
	ew.written += int64(n1 + n2)
	ew.seq++
	ew.buf = ew.buf[:0]
	return nil
}

func (ew *EncryptWriter) Write(p []byte) (int, error) {
	if ew.closed {
		return 0, errors.New("write to closed backup stream")
	}
	total := 0
	for len(p) > 0 {
		space := ew.chunkSize - len(ew.buf)
		if space == 0 {
			if err := ew.flushChunk(0x00); err != nil {
				return total, err
			}
			space = ew.chunkSize
		}
		n := len(p)
		if n > space {
			n = space
		}
		ew.buf = append(ew.buf, p[:n]...)
		p = p[n:]
		total += n
		if len(ew.buf) == ew.chunkSize {
			if err := ew.flushChunk(0x00); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

// Close emits the final authenticated chunk (preventing truncation) and clears keys.
func (ew *EncryptWriter) Close() error {
	if ew.closed {
		return nil
	}
	ew.closed = true
	err := ew.flushChunk(0x01)
	clear(ew.streamKey)
	ew.streamKey = nil
	clear(ew.buf)
	ew.buf = nil
	return err
}

// BytesWritten returns the total encrypted bytes written to dst (including header).
func (ew *EncryptWriter) BytesWritten() int64 {
	return ew.written
}

// DecryptReader streams and authenticates chunked AES-256-GCM frames from src.
type DecryptReader struct {
	src         io.Reader
	gcm         cipher.AEAD
	hdrHash     [32]byte
	noncePrefix [4]byte
	chunkSize   int
	seq         uint64
	buf         []byte
	eof         bool
}

// NewDecryptReader validates the .fasedbackup header, derives the Argon2id key, and
// verifies chunk 0 immediately so wrong passphrases fail fast.
func NewDecryptReader(src io.Reader, passphrase string) (*DecryptReader, ArchiveHeader, []byte, error) {
	if len(passphrase) == 0 {
		return nil, ArchiveHeader{}, nil, ErrInvalidPassphrase
	}
	var magic [8]byte
	if _, err := io.ReadFull(src, magic[:]); err != nil {
		return nil, ArchiveHeader{}, nil, ErrInvalidFormat
	}
	if string(magic[:]) != MagicV2 {
		return nil, ArchiveHeader{}, nil, ErrInvalidFormat
	}
	var lenBuf [4]byte
	if _, err := io.ReadFull(src, lenBuf[:]); err != nil {
		return nil, ArchiveHeader{}, nil, ErrInvalidFormat
	}
	hdrLen := binary.BigEndian.Uint32(lenBuf[:])
	if hdrLen == 0 || hdrLen > MaxHeaderBytes {
		return nil, ArchiveHeader{}, nil, ErrInvalidFormat
	}
	hdrJSON := make([]byte, hdrLen)
	if _, err := io.ReadFull(src, hdrJSON); err != nil {
		return nil, ArchiveHeader{}, nil, ErrInvalidFormat
	}
	var hdr ArchiveHeader
	if err := json.Unmarshal(hdrJSON, &hdr); err != nil {
		return nil, ArchiveHeader{}, nil, ErrInvalidFormat
	}
	if err := validateHeaderKDF(hdr); err != nil {
		return nil, ArchiveHeader{}, nil, err
	}

	streamKey := vault.DeriveKey(passphrase, hdr.Salt, hdr.KDFTime, hdr.KDFMemory, hdr.KDFThreads)
	block, err := aes.NewCipher(streamKey)
	if err != nil {
		clear(streamKey)
		return nil, ArchiveHeader{}, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		clear(streamKey)
		return nil, ArchiveHeader{}, nil, err
	}
	dr := &DecryptReader{
		src:       src,
		gcm:       gcm,
		hdrHash:   sha256.Sum256(hdrJSON),
		chunkSize: int(hdr.ChunkSize),
	}
	copy(dr.noncePrefix[:], hdr.NoncePrefix)

	// Authenticate chunk 0 immediately so wrong passphrase fails cleanly before tar/gzip starts.
	if err := dr.readNextChunk(); err != nil {
		clear(streamKey)
		if errors.Is(err, ErrArchiveCorrupt) {
			return nil, ArchiveHeader{}, nil, ErrInvalidPassphrase
		}
		return nil, ArchiveHeader{}, nil, err
	}
	return dr, hdr, streamKey, nil
}

func (dr *DecryptReader) readNextChunk() error {
	if dr.eof {
		return io.EOF
	}
	var lenBuf [4]byte
	if _, err := io.ReadFull(dr.src, lenBuf[:]); err != nil {
		return ErrArchiveCorrupt
	}
	ctLen := binary.BigEndian.Uint32(lenBuf[:])
	maxCT := uint32(1 + dr.chunkSize + dr.gcm.Overhead())
	minCT := uint32(1 + dr.gcm.Overhead())
	if ctLen < minCT || ctLen > maxCT {
		return ErrArchiveCorrupt
	}
	ct := make([]byte, ctLen)
	if _, err := io.ReadFull(dr.src, ct); err != nil {
		return ErrArchiveCorrupt
	}
	nonce := makeChunkNonce(dr.noncePrefix[:], dr.seq)

	// Try non-final (0x00) first, then final (0x01); AAD binds the flag byte so forgery is impossible.
	var plain []byte
	var isFinal bool
	aadMid := makeChunkAAD(dr.hdrHash, dr.seq, 0x00)
	if p, err := dr.gcm.Open(nil, nonce[:], ct, aadMid[:]); err == nil && len(p) >= 1 && p[0] == 0x00 {
		plain = p[1:]
		isFinal = false
	} else {
		aadEnd := makeChunkAAD(dr.hdrHash, dr.seq, 0x01)
		pEnd, errEnd := dr.gcm.Open(nil, nonce[:], ct, aadEnd[:])
		if errEnd != nil || len(pEnd) < 1 || pEnd[0] != 0x01 {
			return ErrArchiveCorrupt
		}
		plain = pEnd[1:]
		isFinal = true
	}

	dr.seq++
	dr.buf = plain
	if isFinal {
		dr.eof = true
		// Reject trailing unauthenticated bytes after final chunk.
		var extra [1]byte
		n, err := dr.src.Read(extra[:])
		if n > 0 || (err != nil && !errors.Is(err, io.EOF)) {
			return ErrArchiveCorrupt
		}
	}
	return nil
}

func (dr *DecryptReader) Read(p []byte) (int, error) {
	for len(dr.buf) == 0 {
		if dr.eof {
			return 0, io.EOF
		}
		if err := dr.readNextChunk(); err != nil {
			return 0, err
		}
	}
	n := copy(p, dr.buf)
	dr.buf = dr.buf[n:]
	return n, nil
}

// PeekHeader reads the plaintext ArchiveHeader without requiring the passphrase.
func PeekHeader(r io.Reader) (ArchiveHeader, error) {
	var magic [8]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil {
		return ArchiveHeader{}, ErrInvalidFormat
	}
	if string(magic[:]) != MagicV2 {
		return ArchiveHeader{}, ErrInvalidFormat
	}
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return ArchiveHeader{}, ErrInvalidFormat
	}
	hdrLen := binary.BigEndian.Uint32(lenBuf[:])
	if hdrLen == 0 || hdrLen > MaxHeaderBytes {
		return ArchiveHeader{}, ErrInvalidFormat
	}
	hdrJSON := make([]byte, hdrLen)
	if _, err := io.ReadFull(r, hdrJSON); err != nil {
		return ArchiveHeader{}, ErrInvalidFormat
	}
	var hdr ArchiveHeader
	if err := json.Unmarshal(hdrJSON, &hdr); err != nil {
		return ArchiveHeader{}, ErrInvalidFormat
	}
	if err := validateHeaderKDF(hdr); err != nil {
		return ArchiveHeader{}, err
	}
	return hdr, nil
}
