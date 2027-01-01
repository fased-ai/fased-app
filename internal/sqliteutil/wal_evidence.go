package sqliteutil

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"

	sqlite3 "modernc.org/sqlite/lib"
)

// CheckWALCoverage checks the WAL generation, length and last indexed commit against
// committed frames in a surviving SQLite WAL index. The caller must hold
// exclusive cold access to the database path and its sidecars, with no open
// SQLite handles. A missing index leaves coverage unknown and returns nil.
//
// SQLite may rebuild a surviving index on first open. Check its two
// native WalIndexHdr copies before that happens, using the pinned driver's
// walIndexTryHdr layout. Only committed frames contribute to the lower bound.
func CheckWALCoverage(path string) error {
	return CheckWALCoverageContext(context.Background(), path)
}

// CheckWALCoverageContext has the same exclusive-access requirement and
// stops between frames if a snapshot, inspection or shutdown is canceled.
func CheckWALCoverageContext(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	shm, err := os.Lstat(path + "-shm")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !shm.Mode().IsRegular() {
		return errors.New("invalid shared-memory file")
	}
	wal, err := os.Lstat(path + "-wal")
	if err != nil {
		return fmt.Errorf("WAL unavailable: %w", err)
	}
	if !wal.Mode().IsRegular() {
		return errors.New("invalid WAL file")
	}
	f, err := os.Open(path + "-shm")
	if err != nil {
		return err
	}
	defer f.Close()
	var headers [2]sqlite3.WalIndexHdr
	raw := make([]byte, binary.Size(headers))
	if _, err := io.ReadFull(f, raw); err != nil {
		return fmt.Errorf("read WAL index: %w", err)
	}
	if _, err := binary.Decode(raw, binary.NativeEndian, &headers); err != nil {
		return err
	}
	h := headers[0]
	if h != headers[1] || h.FisInit != 1 || h.FiVersion != sqlite3.WALINDEX_MAX_VERSION {
		return errors.New("invalid WAL index header")
	}
	var sum [2]uint32
	for i, end := 0, len(raw)/2-binary.Size(sum); i < end; i += 8 {
		sum[0] += binary.NativeEndian.Uint32(raw[i:]) + sum[1]
		sum[1] += binary.NativeEndian.Uint32(raw[i+4:]) + sum[0]
	}
	if sum != h.FaCksum {
		return errors.New("invalid WAL index checksum")
	}
	if h.FmxFrame == 0 {
		return nil // A clean TRUNCATE checkpoint permits an empty WAL.
	}
	page := int64(h.FszPage)
	if page == 1 {
		page = 65536
	}
	if page < 512 || page&(page-1) != 0 {
		return errors.New("invalid WAL page size")
	}
	need := sqlite3.WAL_HDRSIZE + int64(h.FmxFrame)*(sqlite3.WAL_FRAME_HDRSIZE+page)
	if wal.Size() < need {
		return fmt.Errorf("truncated WAL: index requires %d bytes, found %d", need, wal.Size())
	}
	// SQLite can rebuild the index from a shorter prefix after a torn
	// page, even if the final frame header is intact. Check the entire
	// indexed prefix only. RESTART can leave unused frames after it.
	w, err := os.Open(path + "-wal")
	if err != nil {
		return err
	}
	defer w.Close()
	r := bufio.NewReaderSize(w, 64<<10)
	var header [sqlite3.WAL_HDRSIZE]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	be := binary.BigEndian
	magic := be.Uint32(header[:])
	if magic&^1 != 0x377f0682 || uint8(magic&1) != h.FbigEndCksum || be.Uint32(header[4:]) != sqlite3.WALINDEX_MAX_VERSION || int64(be.Uint32(header[8:])) != page ||
		binary.NativeEndian.Uint32(header[16:]) != h.FaSalt[0] || binary.NativeEndian.Uint32(header[20:]) != h.FaSalt[1] {
		return errors.New("WAL header does not match index")
	}
	// WAL stores checksum results big endian. The magic low bit
	// specifies the byte order of the words being accumulated.
	var rolling [2]uint32
	add := func(b []byte) { addWALWords(&rolling, b, magic&1 != 0) }
	matches := func(b []byte) bool { return rolling[0] == be.Uint32(b) && rolling[1] == be.Uint32(b[4:]) }
	add(header[:24])
	if !matches(header[24:]) {
		return errors.New("invalid WAL header checksum")
	}
	frame := make([]byte, sqlite3.WAL_FRAME_HDRSIZE+page)
	for i := uint32(0); i < h.FmxFrame; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := io.ReadFull(r, frame); err != nil {
			return err
		}
		add(frame[:8])
		add(frame[sqlite3.WAL_FRAME_HDRSIZE:])
		if be.Uint32(frame) == 0 || [8]byte(frame[8:16]) != [8]byte(header[16:24]) || !matches(frame[16:]) {
			return errors.New("invalid indexed WAL frame")
		}
	}
	if h.FnPage == 0 || be.Uint32(frame[4:]) != h.FnPage || rolling != h.FaFrameCksum {
		return errors.New("WAL commit does not match index")
	}
	return ctx.Err()
}

// Select the byte order once per slice, outside the inner loop.
func addWALWords(sum *[2]uint32, b []byte, big bool) {
	x, y := sum[0], sum[1]
	if big {
		for len(b) >= 8 {
			x += binary.BigEndian.Uint32(b) + y
			y += binary.BigEndian.Uint32(b[4:]) + x
			b = b[8:]
		}
	} else {
		for len(b) >= 8 {
			x += binary.LittleEndian.Uint32(b) + y
			y += binary.LittleEndian.Uint32(b[4:]) + x
			b = b[8:]
		}
	}
	sum[0], sum[1] = x, y
}
