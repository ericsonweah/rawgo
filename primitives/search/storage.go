package search

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
)

var walMagic = [4]byte{'R', 'W', 'A', 'L'}

const (
	maxWALRecordBytes = 16 << 20 // 16 MiB per WAL entry cap
	snapshotFileName  = "snapshot.json"
	walFileName       = "index.wal"
)

type walOpType string

const (
	walOpUpsert walOpType = "upsert"
	walOpDelete walOpType = "delete"
)

type walEntry struct {
	Op  walOpType `json:"op"`
	ID  string    `json:"id,omitempty"`
	Doc *Document `json:"doc,omitempty"`
}

type snapshotEnvelope struct {
	Version int    `json:"version"`
	CRC32   uint32 `json:"crc32"`
	Payload []byte `json:"payload"`
}

type durableStore struct {
	dir              string
	lock             *dirLock
	walFile          *os.File
	walRecords       int
	tornTailRepaired int64
}

func openDurableStore(dir string) (*durableStore, []Document, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, err
	}
	lk, err := acquireDirLock(dir)
	if err != nil {
		return nil, nil, err
	}

	docsByID := make(map[string]Document)
	var orderedIDs []string

	// 1. Load atomic snapshot if present
	snapPath := filepath.Join(dir, snapshotFileName)
	if snapBytes, err := os.ReadFile(snapPath); err == nil {
		var env snapshotEnvelope
		if err := json.Unmarshal(snapBytes, &env); err != nil {
			_ = lk.release()
			return nil, nil, fmt.Errorf("%w: invalid snapshot JSON: %v", ErrCorruptIndex, err)
		}
		if crc32.ChecksumIEEE(env.Payload) != env.CRC32 {
			_ = lk.release()
			return nil, nil, fmt.Errorf("%w: snapshot CRC32 mismatch", ErrCorruptIndex)
		}
		var snapDocs []Document
		if err := json.Unmarshal(env.Payload, &snapDocs); err != nil {
			_ = lk.release()
			return nil, nil, fmt.Errorf("%w: invalid snapshot payload: %v", ErrCorruptIndex, err)
		}
		for _, d := range snapDocs {
			if _, exists := docsByID[d.ID]; !exists {
				orderedIDs = append(orderedIDs, d.ID)
			}
			docsByID[d.ID] = d
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		_ = lk.release()
		return nil, nil, err
	}

	// 2. Replay WAL, repairing only a truncated final tail record while failing closed on interior corruption
	walPath := filepath.Join(dir, walFileName)
	wf, err := os.OpenFile(walPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		_ = lk.release()
		return nil, nil, err
	}

	rawWAL, err := io.ReadAll(wf)
	if err != nil {
		_ = wf.Close()
		_ = lk.release()
		return nil, nil, err
	}

	offset := 0
	totalLen := len(rawWAL)
	validRecords := 0
	var tornRepaired int64

	for offset < totalLen {
		// Need 12-byte header: [4B magic][4B uint32 length][4B uint32 crc32]
		if totalLen-offset < 12 {
			// Truncated header at EOF -> repair torn tail
			if err := truncateAndSync(wf, int64(offset)); err != nil {
				_ = wf.Close()
				_ = lk.release()
				return nil, nil, err
			}
			tornRepaired++
			break
		}

		hdr := rawWAL[offset : offset+12]
		if !bytes.Equal(hdr[0:4], walMagic[:]) {
			_ = wf.Close()
			_ = lk.release()
			return nil, nil, fmt.Errorf("%w: invalid WAL record magic at byte %d", ErrCorruptIndex, offset)
		}

		recLen := int(binary.BigEndian.Uint32(hdr[4:8]))
		expectedCRC := binary.BigEndian.Uint32(hdr[8:12])
		if recLen <= 0 || recLen > maxWALRecordBytes {
			_ = wf.Close()
			_ = lk.release()
			return nil, nil, fmt.Errorf("%w: invalid WAL record length %d at byte %d", ErrCorruptIndex, recLen, offset)
		}

		if totalLen-(offset+12) < recLen {
			// Incomplete final record payload at EOF -> torn write recovery!
			if err := truncateAndSync(wf, int64(offset)); err != nil {
				_ = wf.Close()
				_ = lk.release()
				return nil, nil, err
			}
			tornRepaired++
			break
		}

		payload := rawWAL[offset+12 : offset+12+recLen]
		if crc32.ChecksumIEEE(payload) != expectedCRC {
			_ = wf.Close()
			_ = lk.release()
			return nil, nil, fmt.Errorf("%w: WAL record CRC32 mismatch at byte %d", ErrCorruptIndex, offset)
		}

		var entry walEntry
		if err := json.Unmarshal(payload, &entry); err != nil {
			_ = wf.Close()
			_ = lk.release()
			return nil, nil, fmt.Errorf("%w: malformed WAL entry JSON at byte %d: %v", ErrCorruptIndex, offset, err)
		}

		switch entry.Op {
		case walOpUpsert:
			if entry.Doc != nil && entry.Doc.ID != "" {
				if _, exists := docsByID[entry.Doc.ID]; !exists {
					orderedIDs = append(orderedIDs, entry.Doc.ID)
				}
				docsByID[entry.Doc.ID] = *entry.Doc
			}
		case walOpDelete:
			delete(docsByID, entry.ID)
		}

		offset += 12 + recLen
		validRecords++
	}

	if _, err := wf.Seek(0, io.SeekEnd); err != nil {
		_ = wf.Close()
		_ = lk.release()
		return nil, nil, err
	}

	docs := make([]Document, 0, len(docsByID))
	for _, id := range orderedIDs {
		if d, ok := docsByID[id]; ok {
			docs = append(docs, d)
		}
	}

	return &durableStore{
		dir:              dir,
		lock:             lk,
		walFile:          wf,
		walRecords:       validRecords,
		tornTailRepaired: tornRepaired,
	}, docs, nil
}

func truncateAndSync(f *os.File, size int64) error {
	if err := f.Truncate(size); err != nil {
		return err
	}
	return f.Sync()
}

func (s *durableStore) appendEntries(entries []walEntry) error {
	if s == nil || len(entries) == 0 {
		return nil
	}
	var batch bytes.Buffer
	var hdr [12]byte
	copy(hdr[0:4], walMagic[:])

	for _, e := range entries {
		payload, err := json.Marshal(e)
		if err != nil {
			return err
		}
		binary.BigEndian.PutUint32(hdr[4:8], uint32(len(payload)))
		binary.BigEndian.PutUint32(hdr[8:12], crc32.ChecksumIEEE(payload))
		batch.Write(hdr[:])
		batch.Write(payload)
	}

	if _, err := s.walFile.Write(batch.Bytes()); err != nil {
		return err
	}
	if err := s.walFile.Sync(); err != nil {
		return err
	}
	s.walRecords += len(entries)
	return nil
}

func (s *durableStore) compactSnapshot(docs []Document) error {
	if s == nil {
		return nil
	}
	payload, err := json.Marshal(docs)
	if err != nil {
		return err
	}
	env := snapshotEnvelope{
		Version: 1,
		CRC32:   crc32.ChecksumIEEE(payload),
		Payload: payload,
	}
	rawEnv, err := json.Marshal(env)
	if err != nil {
		return err
	}

	tmpPath := filepath.Join(s.dir, snapshotFileName+".tmp")
	finalPath := filepath.Join(s.dir, snapshotFileName)

	tmpFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := tmpFile.Write(rawEnv); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		return err
	}
	if dirHandle, err := os.Open(s.dir); err == nil {
		_ = dirHandle.Sync()
		_ = dirHandle.Close()
	}

	// Reset WAL after atomic snapshot swap
	if err := s.walFile.Truncate(0); err != nil {
		return err
	}
	if _, err := s.walFile.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := s.walFile.Sync(); err != nil {
		return err
	}
	s.walRecords = 0
	return nil
}

func (s *durableStore) close() error {
	if s == nil {
		return nil
	}
	var firstErr error
	if s.walFile != nil {
		if err := s.walFile.Sync(); err != nil && firstErr == nil {
			firstErr = err
		}
		if err := s.walFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.walFile = nil
	}
	if s.lock != nil {
		if err := s.lock.release(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.lock = nil
	}
	return firstErr
}
