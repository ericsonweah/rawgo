package stream

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// HTTPConfig configures the standalone net/http handler for a stream Broker.
type HTTPConfig struct {
	// MaxBodyBytes caps request payload size (defaults to 1 MiB).
	MaxBodyBytes int64
	// AuthToken optionally requires Bearer <token> or X-Stream-Token header authentication.
	AuthToken string
	// MaxPollWait caps long-polling wait duration on POST /stream/poll (defaults to 15s).
	MaxPollWait time.Duration
}

func (c HTTPConfig) withDefaults() HTTPConfig {
	if c.MaxBodyBytes <= 0 {
		c.MaxBodyBytes = 1 << 20
	}
	if c.MaxPollWait <= 0 {
		c.MaxPollWait = 15 * time.Second
	}
	return c
}

// HTTPHandler returns a standalone net/http Handler exposing bounded publish, consumer group join,
// long-poll, offset commit, and status endpoints without requiring MVC.
func (b *Broker) HTTPHandler(cfgs ...HTTPConfig) http.Handler {
	var cfg HTTPConfig
	if len(cfgs) > 0 {
		cfg = cfgs[0]
	}
	cfg = cfg.withDefaults()

	mux := http.NewServeMux()
	mux.HandleFunc("/stream/status", func(w http.ResponseWriter, r *http.Request) {
		if !authorizeStreamHTTP(r, cfg.AuthToken) {
			writeStreamJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		if r.Method != http.MethodGet {
			writeStreamJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		writeStreamJSON(w, http.StatusOK, map[string]any{
			"stats":  b.Stats(),
			"topics": b.Topics(),
		})
	})

	mux.HandleFunc("/stream/publish", func(w http.ResponseWriter, r *http.Request) {
		if !authorizeStreamHTTP(r, cfg.AuthToken) {
			writeStreamJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		if r.Method != http.MethodPost {
			writeStreamJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		var req PublishRequest
		if code, err := decodeBoundedStreamJSON(w, r, cfg.MaxBodyBytes, &req); err != nil {
			writeStreamJSON(w, code, map[string]any{"error": err.Error()})
			return
		}
		ack, err := b.PublishContext(r.Context(), req)
		if err != nil {
			writeStreamJSON(w, streamErrorStatusCode(err), map[string]any{"error": err.Error()})
			return
		}
		writeStreamJSON(w, http.StatusOK, ack)
	})

	mux.HandleFunc("/stream/groups/join", func(w http.ResponseWriter, r *http.Request) {
		if !authorizeStreamHTTP(r, cfg.AuthToken) {
			writeStreamJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		if r.Method != http.MethodPost {
			writeStreamJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		var req struct {
			GroupID  string `json:"group_id"`
			Topic    string `json:"topic"`
			MemberID string `json:"member_id"`
		}
		if code, err := decodeBoundedStreamJSON(w, r, cfg.MaxBodyBytes, &req); err != nil {
			writeStreamJSON(w, code, map[string]any{"error": err.Error()})
			return
		}
		st, err := b.JoinGroup(req.GroupID, req.Topic, req.MemberID)
		if err != nil {
			writeStreamJSON(w, streamErrorStatusCode(err), map[string]any{"error": err.Error()})
			return
		}
		writeStreamJSON(w, http.StatusOK, st)
	})

	mux.HandleFunc("/stream/poll", func(w http.ResponseWriter, r *http.Request) {
		if !authorizeStreamHTTP(r, cfg.AuthToken) {
			writeStreamJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		if r.Method != http.MethodPost {
			writeStreamJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		var req struct {
			GroupID    string         `json:"group_id"`
			MemberID   string         `json:"member_id"`
			MaxRecords int            `json:"max_records"`
			MaxWaitMS  int64          `json:"max_wait_ms"`
			Isolation  IsolationLevel `json:"isolation"`
		}
		if code, err := decodeBoundedStreamJSON(w, r, cfg.MaxBodyBytes, &req); err != nil {
			writeStreamJSON(w, code, map[string]any{"error": err.Error()})
			return
		}
		waitDur := time.Duration(req.MaxWaitMS) * time.Millisecond
		if waitDur < 0 {
			waitDur = 0
		}
		if waitDur > cfg.MaxPollWait {
			waitDur = cfg.MaxPollWait
		}
		recs, err := b.PollContext(r.Context(), req.GroupID, req.MemberID, req.MaxRecords, waitDur, req.Isolation)
		if err != nil {
			writeStreamJSON(w, streamErrorStatusCode(err), map[string]any{"error": err.Error()})
			return
		}
		writeStreamJSON(w, http.StatusOK, map[string]any{
			"count":   len(recs),
			"records": recs,
		})
	})

	mux.HandleFunc("/stream/commit", func(w http.ResponseWriter, r *http.Request) {
		if !authorizeStreamHTTP(r, cfg.AuthToken) {
			writeStreamJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		if r.Method != http.MethodPost {
			writeStreamJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		var req struct {
			GroupID      string `json:"group_id"`
			MemberID     string `json:"member_id"`
			GenerationID uint64 `json:"generation_id"`
			Partition    int    `json:"partition"`
			NextOffset   int64  `json:"next_offset"`
		}
		if code, err := decodeBoundedStreamJSON(w, r, cfg.MaxBodyBytes, &req); err != nil {
			writeStreamJSON(w, code, map[string]any{"error": err.Error()})
			return
		}
		if err := b.CommitOffset(req.GroupID, req.MemberID, req.GenerationID, req.Partition, req.NextOffset); err != nil {
			writeStreamJSON(w, streamErrorStatusCode(err), map[string]any{"error": err.Error()})
			return
		}
		writeStreamJSON(w, http.StatusOK, map[string]any{"committed": true})
	})

	return mux
}

func authorizeStreamHTTP(r *http.Request, token string) bool {
	if token == "" {
		return true
	}
	candidate := strings.TrimSpace(r.Header.Get("X-Stream-Token"))
	if candidate == "" {
		authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
			candidate = strings.TrimSpace(authHdr[7:])
		}
	}
	if len(candidate) != len(token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(token)) == 1
}

func decodeBoundedStreamJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) (int, error) {
	reader := http.MaxBytesReader(w, r.Body, maxBytes)
	defer func() { _ = reader.Close() }()
	raw, err := io.ReadAll(reader)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return http.StatusRequestEntityTooLarge, errors.New("stream: request body exceeds max_body_bytes")
		}
		return http.StatusBadRequest, err
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return http.StatusBadRequest, err
	}
	return http.StatusOK, nil
}

func streamErrorStatusCode(err error) int {
	switch {
	case errors.Is(err, ErrRecordTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, ErrPartitionFull), errors.Is(err, ErrTooManyTransactions):
		return http.StatusTooManyRequests
	case errors.Is(err, ErrFencedProducerEpoch), errors.Is(err, ErrIllegalGeneration), errors.Is(err, ErrNotPartitionOwner):
		return http.StatusConflict
	case errors.Is(err, ErrTopicNotFound), errors.Is(err, ErrTransactionNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrBrokerClosed), errors.Is(err, ErrStorageSync):
		return http.StatusServiceUnavailable
	default:
		return http.StatusBadRequest
	}
}

func writeStreamJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
