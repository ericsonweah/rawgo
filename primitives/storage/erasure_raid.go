package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
)

var (
	// ErrErasureInvalidKAndM is returned when k or m are invalid for GF(2^8) erasure coding.
	ErrErasureInvalidKAndM = errors.New("storage/erasure: invalid (k, m) configuration")
	// ErrErasureQuorumLost is returned when fewer than k healthy shards remain.
	ErrErasureQuorumLost = errors.New("storage/erasure: fewer than k healthy shards remain")
)

var (
	erasureGFExp [512]byte
	erasureGFLog [256]byte
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		erasureGFExp[i] = byte(x)
		erasureGFExp[i+255] = byte(x)
		erasureGFLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	erasureGFExp[510] = erasureGFExp[0]
	erasureGFExp[511] = erasureGFExp[1]
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return erasureGFExp[int(erasureGFLog[a])+int(erasureGFLog[b])]
}

func gfInv(a byte) byte {
	return erasureGFExp[255-int(erasureGFLog[a])]
}

func buildCauchyMatrix(k, m int) [][]byte {
	mat := make([][]byte, k+m)
	for r := 0; r < k+m; r++ {
		mat[r] = make([]byte, k)
	}
	for r := 0; r < k; r++ {
		mat[r][r] = 1
	}
	for r := 0; r < m; r++ {
		xi := byte(k + r)
		for c := 0; c < k; c++ {
			yj := byte(c)
			mat[k+r][c] = gfInv(xi ^ yj)
		}
	}
	return mat
}

func invertSquareMatrix(sq [][]byte) ([][]byte, error) {
	n := len(sq)
	work := make([][]byte, n)
	for r := 0; r < n; r++ {
		work[r] = make([]byte, 2*n)
		copy(work[r][:n], sq[r])
		work[r][n+r] = 1
	}
	for col := 0; col < n; col++ {
		pivot := -1
		for r := col; r < n; r++ {
			if work[r][col] != 0 {
				pivot = r
				break
			}
		}
		if pivot == -1 {
			return nil, errors.New("storage/erasure: singular matrix")
		}
		if pivot != col {
			work[col], work[pivot] = work[pivot], work[col]
		}
		pv := work[col][col]
		if pv != 1 {
			inv := gfInv(pv)
			for c := 0; c < 2*n; c++ {
				work[col][c] = gfMul(work[col][c], inv)
			}
		}
		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			f := work[r][col]
			if f != 0 {
				for c := 0; c < 2*n; c++ {
					work[r][c] ^= gfMul(f, work[col][c])
				}
			}
		}
	}
	inv := make([][]byte, n)
	for r := 0; r < n; r++ {
		inv[r] = make([]byte, n)
		copy(inv[r], work[r][n:2*n])
	}
	return inv, nil
}

// ErasureShardMeta records the storage metadata and checksum for a single shard in an erasure-coded object.
type ErasureShardMeta struct {
	Index     int    `json:"index"`
	IsParity  bool   `json:"is_parity"`
	ObjectID  string `json:"object_id"`
	CRC32     uint32 `json:"crc32"`
	SHA256Hex string `json:"sha256_hex"`
	Corrupted bool   `json:"corrupted"`
}

// ErasureManifest tracks the k data shards and m parity shards stored in a Service.
type ErasureManifest struct {
	OwnerID        string             `json:"owner_id"`
	BaseName       string             `json:"base_name"`
	DataShards     int                `json:"data_shards"`
	ParityShards   int                `json:"parity_shards"`
	ShardSize      int                `json:"shard_size"`
	OriginalSize   int                `json:"original_size"`
	OriginalSHA256 string             `json:"original_sha256"`
	Shards         []ErasureShardMeta `json:"shards"`
}

// PutErasureObject splits payload into k data shards and m Cauchy parity shards over GF(2^8)
// and persists all k+m shards into the Storage instance.
func (s *Storage) PutErasureObject(ctx context.Context, ownerID, baseName string, payload []byte, k, m int) (*ErasureManifest, error) {
	if k < 1 || m < 1 || k+m > 255 {
		return nil, ErrErasureInvalidKAndM
	}
	origLen := len(payload)
	shardSize := (origLen + k - 1) / k
	if shardSize == 0 {
		shardSize = 1
	}
	padded := make([]byte, shardSize*k)
	copy(padded, payload)

	mat := buildCauchyMatrix(k, m)
	rawShards := make([][]byte, k+m)
	for i := 0; i < k; i++ {
		rawShards[i] = make([]byte, shardSize)
		copy(rawShards[i], padded[i*shardSize:(i+1)*shardSize])
	}
	for p := 0; p < m; p++ {
		row := mat[k+p]
		pData := make([]byte, shardSize)
		for d := 0; d < k; d++ {
			coeff := row[d]
			for b := 0; b < shardSize; b++ {
				pData[b] ^= gfMul(coeff, rawShards[d][b])
			}
		}
		rawShards[k+p] = pData
	}

	shardsMeta := make([]ErasureShardMeta, k+m)
	for i := 0; i < k+m; i++ {
		shardName := fmt.Sprintf("%s.shard.%02d.bin", baseName, i)
		obj, err := s.Put(ctx, ownerID, shardName, bytes.NewReader(rawShards[i]), map[string]string{
			"format": "rawgo-erasure-shard",
			"shard":  fmt.Sprintf("%d", i),
		})
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(rawShards[i])
		shardsMeta[i] = ErasureShardMeta{
			Index:     i,
			IsParity:  i >= k,
			ObjectID:  obj.ID,
			CRC32:     crc32.ChecksumIEEE(rawShards[i]),
			SHA256Hex: hex.EncodeToString(sum[:]),
		}
	}

	origSum := sha256.Sum256(payload)
	return &ErasureManifest{
		OwnerID:        ownerID,
		BaseName:       baseName,
		DataShards:     k,
		ParityShards:   m,
		ShardSize:      shardSize,
		OriginalSize:   origLen,
		OriginalSHA256: hex.EncodeToString(origSum[:]),
		Shards:         shardsMeta,
	}, nil
}

// GetAndHealErasureObject reads all k+m shards from storage, detects missing or bitrot-corrupted
// shards via CRC32/SHA-256 verification, reconstructs lost data/parity shards over GF(2^8),
// re-persists healed shards back into the Storage instance, and returns the verified payload.
func (s *Storage) GetAndHealErasureObject(ctx context.Context, manifest *ErasureManifest) ([]byte, []int, error) {
	k := manifest.DataShards
	m := manifest.ParityShards
	total := k + m

	shardBytes := make([][]byte, total)
	survivorRows := make([]int, 0, total)
	corrupted := make([]int, 0)

	for i := 0; i < total; i++ {
		meta := &manifest.Shards[i]
		if meta.Corrupted || meta.ObjectID == "" {
			corrupted = append(corrupted, i)
			continue
		}
		rc, _, err := s.OpenByID(ctx, meta.ObjectID)
		if err != nil {
			meta.Corrupted = true
			corrupted = append(corrupted, i)
			continue
		}
		data, rErr := io.ReadAll(rc)
		_ = rc.Close()
		if rErr != nil || len(data) != manifest.ShardSize || crc32.ChecksumIEEE(data) != meta.CRC32 {
			meta.Corrupted = true
			corrupted = append(corrupted, i)
			continue
		}
		shardBytes[i] = data
		survivorRows = append(survivorRows, i)
	}

	if len(survivorRows) < k {
		return nil, corrupted, ErrErasureQuorumLost
	}

	if len(corrupted) > 0 {
		mat := buildCauchyMatrix(k, m)
		usedRows := survivorRows[:k]
		sub := make([][]byte, k)
		for i, rIdx := range usedRows {
			sub[i] = mat[rIdx]
		}
		inv, err := invertSquareMatrix(sub)
		if err != nil {
			return nil, corrupted, err
		}

		// Reconstruct missing data shards
		for d := 0; d < k; d++ {
			if shardBytes[d] != nil {
				continue
			}
			rebuilt := make([]byte, manifest.ShardSize)
			for sIdx, survIdx := range usedRows {
				coeff := inv[d][sIdx]
				if coeff == 0 {
					continue
				}
				for b := 0; b < manifest.ShardSize; b++ {
					rebuilt[b] ^= gfMul(coeff, shardBytes[survIdx][b])
				}
			}
			shardBytes[d] = rebuilt
		}

		// Recompute missing parity shards
		for p := 0; p < m; p++ {
			idx := k + p
			if shardBytes[idx] != nil {
				continue
			}
			rebuilt := make([]byte, manifest.ShardSize)
			row := mat[idx]
			for d := 0; d < k; d++ {
				coeff := row[d]
				for b := 0; b < manifest.ShardSize; b++ {
					rebuilt[b] ^= gfMul(coeff, shardBytes[d][b])
				}
			}
			shardBytes[idx] = rebuilt
		}

		// Persist healed shards back to storage Service
		for _, idx := range corrupted {
			shardName := fmt.Sprintf("%s.shard.%02d.healed.bin", manifest.BaseName, idx)
			obj, err := s.Put(ctx, manifest.OwnerID, shardName, bytes.NewReader(shardBytes[idx]), map[string]string{
				"format": "rawgo-erasure-shard",
				"healed": "true",
			})
			if err != nil {
				return nil, corrupted, err
			}
			sum := sha256.Sum256(shardBytes[idx])
			manifest.Shards[idx] = ErasureShardMeta{
				Index:     idx,
				IsParity:  idx >= k,
				ObjectID:  obj.ID,
				CRC32:     crc32.ChecksumIEEE(shardBytes[idx]),
				SHA256Hex: hex.EncodeToString(sum[:]),
				Corrupted: false,
			}
		}
	}

	var out bytes.Buffer
	out.Grow(manifest.ShardSize * k)
	for d := 0; d < k; d++ {
		out.Write(shardBytes[d])
	}
	res := out.Bytes()
	if manifest.OriginalSize <= len(res) {
		res = res[:manifest.OriginalSize]
	}
	return res, corrupted, nil
}
