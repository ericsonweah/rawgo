package rawws

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// ClientWSManifestSchemaVersion is the schema version expected by
// frontend/ws-client/routing/ClientWsManifest.js (CLIENT_WS_MANIFEST_SCHEMA_VERSION).
const ClientWSManifestSchemaVersion = 1

// RawSocketAckEvent is the acknowledgement event name spoken by
// frontend/ws-client/RawSocketClient.js (ACK_EVENT = '__ack__').
const RawSocketAckEvent = "__ack__"

// ClientWSAckSpec describes the acknowledgement policy for a WebSocket route entry.
type ClientWSAckSpec struct {
	Mode      string `json:"mode"` // "none", "optional", or "required"
	TimeoutMs int    `json:"timeoutMs"`
}

// ClientWSParameter describes a named route parameter in a WebSocket event pattern.
type ClientWSParameter struct {
	Name     string `json:"name"`
	Wildcard bool   `json:"wildcard"`
}

// ClientWSRouteEntry describes a single directional WebSocket route contract in a ClientWSManifest.
type ClientWSRouteEntry struct {
	Name            string              `json:"name"`
	Direction       string              `json:"direction"` // "client-to-server" or "server-to-client"
	Namespace       string              `json:"namespace"`
	Event           string              `json:"event"`
	Ack             ClientWSAckSpec     `json:"ack"`
	MaxPayloadBytes int                 `json:"maxPayloadBytes"`
	TimeoutMs       *int                `json:"timeoutMs,omitempty"`
	Parameters      []ClientWSParameter `json:"parameters,omitempty"`
	Metadata        map[string]any      `json:"metadata,omitempty"`
}

// ClientWSManifest is the portable WebSocket route manifest exported by Go and consumed
// directly by frontend/ws-client/routing/ClientWsManifest.js and ClientWsRouter.js.
type ClientWSManifest struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Protocol      string               `json:"protocol"`
	Fingerprint   string               `json:"fingerprint"`
	Routes        []ClientWSRouteEntry `json:"routes"`
}

// NewClientWSManifest constructs a normalized, SHA-256 fingerprinted ClientWSManifest.
func NewClientWSManifest(routes []ClientWSRouteEntry) *ClientWSManifest {
	normalized := make([]ClientWSRouteEntry, 0, len(routes))
	for _, r := range routes {
		entry := r
		entry.Name = strings.TrimSpace(entry.Name)
		entry.Direction = strings.TrimSpace(entry.Direction)
		if entry.Direction == "" {
			entry.Direction = "client-to-server"
		}
		ns := strings.TrimSpace(entry.Namespace)
		if ns == "" {
			ns = "/"
		} else if !strings.HasPrefix(ns, "/") {
			ns = "/" + ns
		}
		entry.Namespace = ns
		entry.Event = strings.TrimSpace(entry.Event)
		if entry.Ack.Mode == "" {
			entry.Ack.Mode = "optional"
		}
		if entry.Ack.TimeoutMs <= 0 {
			entry.Ack.TimeoutMs = 5000
		}
		if entry.MaxPayloadBytes <= 0 {
			entry.MaxPayloadBytes = 512 * 1024
		}
		if entry.Parameters == nil {
			entry.Parameters = []ClientWSParameter{}
		}
		if entry.Metadata == nil {
			entry.Metadata = map[string]any{}
		}
		normalized = append(normalized, entry)
	}

	m := &ClientWSManifest{
		SchemaVersion: ClientWSManifestSchemaVersion,
		Protocol:      "ws",
		Routes:        normalized,
	}
	m.Fingerprint = m.ComputeFingerprint()
	return m
}

// ComputeFingerprint calculates a deterministic SHA-256 hex digest over the manifest routes.
func (m *ClientWSManifest) ComputeFingerprint() string {
	if m == nil {
		return ""
	}
	cp := make([]ClientWSRouteEntry, len(m.Routes))
	copy(cp, m.Routes)
	sort.Slice(cp, func(i, j int) bool {
		return cp[i].Name < cp[j].Name
	})
	raw, _ := json.Marshal(cp)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// RawSocketTuple represents the 2- or 3-element JSON array wire frame [event, data, ackId?]
// spoken by frontend/ws-client/RawSocketClient.js.
type RawSocketTuple struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data,omitempty"`
	AckID string          `json:"ackId,omitempty"`
}

// EncodeRawSocketTuple encodes a RawSocketClient wire frame `[event, data]` or `[event, data, ackId]`.
func EncodeRawSocketTuple(event string, data any, ackID string) ([]byte, error) {
	ev := strings.TrimSpace(event)
	if ev == "" {
		return nil, fmt.Errorf("ws: tuple event name is required")
	}
	if strings.TrimSpace(ackID) != "" {
		return json.Marshal([]any{ev, data, strings.TrimSpace(ackID)})
	}
	return json.Marshal([]any{ev, data})
}

// DecodeRawSocketTuple parses a JSON tuple `[event, data, ackId?]` sent by RawSocketClient.js.
func DecodeRawSocketTuple(frame []byte) (*RawSocketTuple, error) {
	var arr []json.RawMessage
	if err := json.Unmarshal(frame, &arr); err != nil {
		return nil, fmt.Errorf("ws: invalid RawSocket tuple JSON: %w", err)
	}
	if len(arr) < 1 || len(arr) > 3 {
		return nil, fmt.Errorf("ws: RawSocket tuple must have 1..3 elements, got %d", len(arr))
	}
	var eventName string
	if err := json.Unmarshal(arr[0], &eventName); err != nil || strings.TrimSpace(eventName) == "" {
		return nil, fmt.Errorf("ws: RawSocket tuple element[0] must be a non-empty event string")
	}
	out := &RawSocketTuple{
		Event: eventName,
	}
	if len(arr) >= 2 {
		out.Data = arr[1]
	}
	if len(arr) == 3 && string(arr[2]) != "null" {
		var ackID string
		if err := json.Unmarshal(arr[2], &ackID); err != nil {
			var numID int64
			if nErr := json.Unmarshal(arr[2], &numID); nErr == nil {
				ackID = fmt.Sprintf("%d", numID)
			} else {
				return nil, fmt.Errorf("ws: RawSocket tuple element[2] must be string or integer ackId")
			}
		}
		out.AckID = ackID
	}
	return out, nil
}

// EncodeRawSocketAckLegacy encodes `["__ack__", ackId, response]` (the default ackLayout: 'legacy' in RawSocketClient.js).
func EncodeRawSocketAckLegacy(ackID string, response any) ([]byte, error) {
	if strings.TrimSpace(ackID) == "" {
		return nil, fmt.Errorf("ws: ackID is required")
	}
	return json.Marshal([]any{RawSocketAckEvent, strings.TrimSpace(ackID), response})
}

// EncodeRawSocketAckCanonical encodes `["__ack__", response, ackId]` (ackLayout: 'canonical' in RawSocketClient.js).
func EncodeRawSocketAckCanonical(ackID string, response any) ([]byte, error) {
	if strings.TrimSpace(ackID) == "" {
		return nil, fmt.Errorf("ws: ackID is required")
	}
	return json.Marshal([]any{RawSocketAckEvent, response, strings.TrimSpace(ackID)})
}
