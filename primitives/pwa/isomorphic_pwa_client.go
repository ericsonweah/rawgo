package pwa

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// PwaClientProtocolMagic is the MessageChannel wire protocol identifier spoken by
// frontend/pwa/PwaClient.js (`const MAGIC = 'rawnode-pwa-v1'`).
const PwaClientProtocolMagic = "rawnode-pwa-v1"

// PwaClientConfig is the validated configuration contract consumed by
// frontend/pwa/PwaClient.js (`new PwaClient(config)`).
type PwaClientConfig struct {
	SchemaVersion    int    `json:"schemaVersion"`
	RegistrationID   string `json:"registrationId"` // 64-char lowercase SHA-256 hex
	GenerationID     string `json:"generationId"`   // 64-char lowercase SHA-256 hex
	ApplicationID    string `json:"applicationId"`
	OwnerID          string `json:"ownerId"`
	Origin           string `json:"origin"`
	Scope            string `json:"scope"`
	WorkerURL        string `json:"workerURL"`
	RequestTimeoutMs int    `json:"requestTimeoutMs"`
	MessageBytes     int    `json:"messageBytes"`
}

// PwaWorkerMessage is the MessageChannel request sent by PwaClient.#request to the active Service Worker.
type PwaWorkerMessage struct {
	Protocol       string `json:"protocol"`
	Operation      string `json:"operation"`
	ApplicationID  string `json:"applicationId"`
	RegistrationID string `json:"registrationId"`
	GenerationID   string `json:"generationId"`
	RequestID      string `json:"requestId"`
	Confirm        string `json:"confirm,omitempty"`
}

// PwaWorkerReply is the MessageChannel reply sent by the Service Worker back to PwaClient.#request.
type PwaWorkerReply struct {
	Protocol       string         `json:"protocol"`
	OK             bool           `json:"ok"`
	RequestID      string         `json:"requestId"`
	RegistrationID string         `json:"registrationId"`
	GenerationID   string         `json:"generationId"`
	Code           string         `json:"code,omitempty"`
	Payload        map[string]any `json:"payload,omitempty"`
}

// ExportPwaClientConfig builds a strict PwaClientConfig for frontend/pwa/PwaClient.js from the Engine.
func (e *Engine) ExportPwaClientConfig(origin, ownerID string) (*PwaClientConfig, error) {
	if e == nil {
		return nil, fmt.Errorf("pwa: engine is nil")
	}
	cleanOrigin := strings.TrimRight(strings.TrimSpace(origin), "/")
	if cleanOrigin == "" {
		cleanOrigin = "http://127.0.0.1:8080"
	}
	cleanOwner := strings.TrimSpace(ownerID)
	if cleanOwner == "" {
		cleanOwner = e.cfg.Namespace
	}

	stats := e.Stats()
	scope := stats.Scope
	if scope == "" {
		scope = "/"
	}
	if !strings.HasPrefix(scope, "/") {
		scope = "/" + scope
	}
	if !strings.HasSuffix(scope, "/") {
		scope += "/"
	}

	workerURL := stats.Endpoint + "/sw.js"
	if !strings.HasPrefix(workerURL, scope) {
		workerURL = scope + strings.TrimPrefix(workerURL, "/")
	}

	regSum := sha256.Sum256([]byte("rawgo-pwa-reg:" + e.cfg.Namespace + ":" + scope + ":" + workerURL))
	genSum := sha256.Sum256([]byte("rawgo-pwa-gen:" + e.cfg.Namespace + ":" + e.cfg.AppVersion + ":" + e.BuildHash()))

	return &PwaClientConfig{
		SchemaVersion:    1,
		RegistrationID:   hex.EncodeToString(regSum[:]),
		GenerationID:     hex.EncodeToString(genSum[:]),
		ApplicationID:    e.cfg.Namespace,
		OwnerID:          cleanOwner,
		Origin:           cleanOrigin,
		Scope:            scope,
		WorkerURL:        workerURL,
		RequestTimeoutMs: 5000,
		MessageBytes:     4096,
	}, nil
}

// BuildPwaWorkerReply validates an incoming PwaWorkerMessage against cfg and returns a compliant PwaWorkerReply.
func BuildPwaWorkerReply(cfg *PwaClientConfig, msg PwaWorkerMessage, payload map[string]any) (*PwaWorkerReply, error) {
	if cfg == nil {
		return nil, fmt.Errorf("pwa: nil PwaClientConfig")
	}
	if msg.Protocol != PwaClientProtocolMagic {
		return nil, fmt.Errorf("pwa: unexpected protocol %q", msg.Protocol)
	}
	if msg.RegistrationID != cfg.RegistrationID {
		return nil, fmt.Errorf("pwa: registrationId mismatch")
	}
	if msg.Operation != "status" && msg.GenerationID != cfg.GenerationID {
		return &PwaWorkerReply{
			Protocol:       PwaClientProtocolMagic,
			OK:             false,
			RequestID:      msg.RequestID,
			RegistrationID: cfg.RegistrationID,
			GenerationID:   cfg.GenerationID,
			Code:           "PWA_MESSAGE_GENERATION",
		}, nil
	}
	if msg.Operation == "offline.clear" && msg.Confirm != cfg.ApplicationID {
		return &PwaWorkerReply{
			Protocol:       PwaClientProtocolMagic,
			OK:             false,
			RequestID:      msg.RequestID,
			RegistrationID: cfg.RegistrationID,
			GenerationID:   cfg.GenerationID,
			Code:           "PWA_CONFIRMATION_REQUIRED",
		}, nil
	}
	return &PwaWorkerReply{
		Protocol:       PwaClientProtocolMagic,
		OK:             true,
		RequestID:      msg.RequestID,
		RegistrationID: cfg.RegistrationID,
		GenerationID:   cfg.GenerationID,
		Payload:        payload,
	}, nil
}
