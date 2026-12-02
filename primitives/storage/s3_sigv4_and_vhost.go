package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// ErrChecksumMismatch indicates an S3 object's SHA-256 digest did not match the expected digest.
var ErrChecksumMismatch = errors.New("storage: S3 object SHA-256 checksum mismatch")

func (s3 *S3Disk) buildTargetURL(keyPath string, query url.Values) (*url.URL, string, error) {
	base, err := url.Parse(s3.endpoint)
	if err != nil {
		return nil, "", err
	}
	if s3.useVirtualHostedStyle {
		hostOnly := base.Hostname()
		portOnly := base.Port()
		var signedHost string
		if net.ParseIP(hostOnly) != nil {
			// Loopback/IP-literal endpoint: keep dial host on the IP literal so offline fixtures work
			// without external DNS, while sending the virtual-hosted bucket authority in Host + SigV4.
			signedHost = s3.bucket + ".s3.local"
			if portOnly != "" {
				signedHost += ":" + portOnly
			}
		} else {
			signedHost = s3.bucket + "." + hostOnly
			if portOnly != "" {
				signedHost += ":" + portOnly
			}
			base.Host = signedHost
		}
		if keyPath != "" {
			base.Path = strings.TrimRight(base.Path, "/") + "/" + keyPath
		} else if base.Path == "" {
			base.Path = "/"
		}
		if len(query) > 0 {
			base.RawQuery = canonicalizeQuery(query)
		}
		return base, signedHost, nil
	}

	rawPath := strings.TrimRight(base.Path, "/") + "/" + s3.bucket
	if keyPath != "" {
		rawPath += "/" + keyPath
	}
	base.Path = rawPath
	if len(query) > 0 {
		base.RawQuery = canonicalizeQuery(query)
	}
	return base, base.Host, nil
}

func (ts *TestS3Server) resolveBucketAndKey(r *http.Request) (string, string) {
	hostOnly := r.Host
	if h, _, err := net.SplitHostPort(r.Host); err == nil {
		hostOnly = h
	}
	// Detect virtual-hosted-style "<bucket>.s3.local" or "<bucket>.<domain>"
	if net.ParseIP(hostOnly) == nil && hostOnly != "localhost" && strings.Contains(hostOnly, ".") {
		dot := strings.IndexByte(hostOnly, '.')
		if dot > 0 {
			bucket := hostOnly[:dot]
			key := strings.TrimPrefix(r.URL.Path, "/")
			return bucket, key
		}
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/")
	slash := strings.IndexByte(trimmed, '/')
	if slash >= 0 {
		return trimmed[:slash], trimmed[slash+1:]
	}
	return trimmed, ""
}

// PutVerified uploads data to vpath using AWS SigV4 after verifying expectedSHA256 (if non-empty).
func (s3 *S3Disk) PutVerified(ctx context.Context, vpath string, data []byte, expectedSHA256 string) (ObjectInfo, error) {
	sum := sha256.Sum256(data)
	actualHex := hex.EncodeToString(sum[:])
	want := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if want != "" && subtle.ConstantTimeCompare([]byte(actualHex), []byte(want)) != 1 {
		return ObjectInfo{}, fmt.Errorf("%w: input sha256=%s want=%s", ErrChecksumMismatch, actualHex, want)
	}
	info, err := s3.Put(ctx, vpath, data)
	if err != nil {
		return ObjectInfo{}, err
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(info.SHA256)), []byte(actualHex)) != 1 {
		return ObjectInfo{}, fmt.Errorf("%w: uploaded sha256=%s want=%s", ErrChecksumMismatch, info.SHA256, actualHex)
	}
	return info, nil
}

func isSHA256HexDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// GetVerified downloads vpath via a single streaming AWS SigV4 GET and verifies its SHA-256 digest
// against response headers (when SHA-256 ETag / X-Amz-Content-Sha256 is present) and expectedSHA256 in constant time.
func (s3 *S3Disk) GetVerified(ctx context.Context, vpath string, expectedSHA256 string) ([]byte, ObjectInfo, error) {
	rc, info, err := s3.GetStream(ctx, vpath)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	defer rc.Close()

	hasher := sha256.New()
	data, err := io.ReadAll(io.TeeReader(rc, hasher))
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	actualHex := hex.EncodeToString(hasher.Sum(nil))

	headerHex := strings.ToLower(strings.TrimSpace(info.SHA256))
	if isSHA256HexDigest(headerHex) && subtle.ConstantTimeCompare([]byte(actualHex), []byte(headerHex)) != 1 {
		return nil, ObjectInfo{}, fmt.Errorf("%w: body sha256=%s header=%s", ErrChecksumMismatch, actualHex, headerHex)
	}
	want := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if want != "" && subtle.ConstantTimeCompare([]byte(actualHex), []byte(want)) != 1 {
		return nil, ObjectInfo{}, fmt.Errorf("%w: remote sha256=%s want=%s", ErrChecksumMismatch, actualHex, want)
	}
	info.SHA256 = actualHex
	info.Size = int64(len(data))
	return data, info, nil
}

// VerifyBucketAccess performs an authenticated SigV4 PutVerified + GetVerified + Delete round-trip
// on a disposable probe object under probePrefix to confirm credentials and bucket write/read permissions.
func (s3 *S3Disk) VerifyBucketAccess(ctx context.Context, probePrefix string) error {
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	cleanPref := strings.Trim(strings.TrimSpace(probePrefix), "/")
	probeKey := "rawgo-s3-probe-" + hex.EncodeToString(nonce[:]) + ".bin"
	if cleanPref != "" {
		probeKey = cleanPref + "/" + probeKey
	}
	payload := []byte("rawgo-s3-sigv4-probe:" + hex.EncodeToString(nonce[:]))
	sum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(sum[:])

	if _, err := s3.PutVerified(ctx, probeKey, payload, wantHex); err != nil {
		return err
	}
	got, _, err := s3.GetVerified(ctx, probeKey, wantHex)
	_ = s3.Delete(ctx, probeKey)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(got, payload) != 1 {
		return ErrChecksumMismatch
	}
	return nil
}
