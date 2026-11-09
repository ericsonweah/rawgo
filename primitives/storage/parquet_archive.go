package storage

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
)

// Origin: RawGo Columnar RGPQ Archive Integrity & Store Hook (synchronized with primitives/parquet).
// Maintains standalone independence of primitives/storage while allowing Storage to validate
// and persist CRC32-verified RGPQ columnar archives.

var ErrInvalidColumnarArchive = errors.New("storage: invalid or corrupted RGPQ columnar archive")

// VerifyColumnarArchive validates the leading/trailing "RGPQ" magic and footer CRC32 checksum.
func VerifyColumnarArchive(raw []byte) error {
	if len(raw) < 16 || string(raw[:4]) != "RGPQ" || string(raw[len(raw)-4:]) != "RGPQ" {
		return ErrInvalidColumnarArchive
	}
	footerLen := int(binary.LittleEndian.Uint32(raw[len(raw)-12 : len(raw)-8]))
	expectedCRC := binary.LittleEndian.Uint32(raw[len(raw)-8 : len(raw)-4])
	footerStart := len(raw) - 12 - footerLen
	if footerStart < 4 {
		return ErrInvalidColumnarArchive
	}
	if crc32.ChecksumIEEE(raw[footerStart:len(raw)-12]) != expectedCRC {
		return ErrInvalidColumnarArchive
	}
	return nil
}

// StoreColumnarArchive validates raw as an RGPQ columnar archive and saves it into Storage.
func (s *Storage) StoreColumnarArchive(ctx context.Context, ownerID, name string, raw []byte) (FileMeta, error) {
	if err := VerifyColumnarArchive(raw); err != nil {
		return FileMeta{}, err
	}
	return s.Put(ctx, ownerID, name, bytes.NewReader(raw), map[string]string{"format": "rgpq-columnar"})
}
