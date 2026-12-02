package rpc

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MethodSpec defines the contract metadata and operational policy for a single RPC method.
type MethodSpec struct {
	Service              string
	Method               string
	Version              string   // Default: "v1"
	MinCompatibleVersion string   // Optional: e.g. "v1.0" when Version is "v1.2"
	CompatibleAliases    []string // Optional explicit compatible version aliases (e.g. ["v1", "v1.0"])
	Idempotent           bool
	RequireAuth          bool
	RequiredRoles        []string
	Timeout              time.Duration
	MaxRequestBytes      int
	MaxResponseBytes     int
	Deprecated           bool
	DeprecationNotice    string
	Description          string
}

// InboundCall represents the decoded envelope passed through UnaryServerInterceptors.
type InboundCall struct {
	Info    *CallInfo
	Codec   Codec
	Payload []byte
	Request any // Populated for typed handlers once decoded
}

// OutboundResponse represents the result returned by a server handler or UnaryServerInterceptor.
type OutboundResponse struct {
	Payload  []byte
	Value    any
	Metadata Metadata
}

// UnaryServerHandler is the terminal or next step in a server interceptor chain.
type UnaryServerHandler func(ctx context.Context, call *InboundCall) (*OutboundResponse, error)

// UnaryServerInterceptor intercepts an inbound unary RPC execution on the server.
// Interceptors execute in onion order: if [I1, I2, I3] are registered, I1 executes
// outermost (first before the handler, last after the handler), followed by I2, then I3.
type UnaryServerInterceptor func(ctx context.Context, call *InboundCall, next UnaryServerHandler) (*OutboundResponse, error)

// OutboundCall represents an outbound unary RPC invocation passed through UnaryClientInterceptors.
type OutboundCall struct {
	Service        string
	Method         string
	Version        string
	CodecName      string
	Idempotent     bool
	IdempotencyKey string
	Timeout        time.Duration
	CompressGzip   bool
	AckRequested   bool
	Metadata       Metadata
	Request        any
	RawPayload     []byte
}

// InboundResponse represents the decoded response returned through UnaryClientInterceptors.
type InboundResponse struct {
	CallID            uint64
	NegotiatedVersion string
	Metadata          Metadata
	RawPayload        []byte
	Deprecated        bool
	DeprecationNotice string
}

// UnaryClientInvoker is the terminal or next step in a client interceptor chain.
type UnaryClientInvoker func(ctx context.Context, call *OutboundCall) (*InboundResponse, error)

// UnaryClientInterceptor intercepts an outbound unary RPC call on the client.
// Interceptors execute in onion order: if [C1, C2, C3] are registered, C1 executes
// outermost, followed by C2, then C3 right before transport dispatch.
type UnaryClientInterceptor func(ctx context.Context, call *OutboundCall, next UnaryClientInvoker) (*InboundResponse, error)

// ChainUnaryServerInterceptors composes multiple UnaryServerInterceptors into a single
// interceptor in deterministic outermost-to-innermost order.
func ChainUnaryServerInterceptors(interceptors ...UnaryServerInterceptor) UnaryServerInterceptor {
	filtered := make([]UnaryServerInterceptor, 0, len(interceptors))
	for _, ic := range interceptors {
		if ic != nil {
			filtered = append(filtered, ic)
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	return func(ctx context.Context, call *InboundCall, finalHandler UnaryServerHandler) (*OutboundResponse, error) {
		curr := finalHandler
		for i := len(filtered) - 1; i >= 0; i-- {
			ic := filtered[i]
			next := curr
			curr = func(c context.Context, in *InboundCall) (*OutboundResponse, error) {
				return ic(c, in, next)
			}
		}
		return curr(ctx, call)
	}
}

// ChainUnaryClientInterceptors composes multiple UnaryClientInterceptors into a single
// interceptor in deterministic outermost-to-innermost order.
func ChainUnaryClientInterceptors(interceptors ...UnaryClientInterceptor) UnaryClientInterceptor {
	filtered := make([]UnaryClientInterceptor, 0, len(interceptors))
	for _, ic := range interceptors {
		if ic != nil {
			filtered = append(filtered, ic)
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	return func(ctx context.Context, call *OutboundCall, finalInvoker UnaryClientInvoker) (*InboundResponse, error) {
		curr := finalInvoker
		for i := len(filtered) - 1; i >= 0; i-- {
			ic := filtered[i]
			next := curr
			curr = func(c context.Context, out *OutboundCall) (*InboundResponse, error) {
				return ic(c, out, next)
			}
		}
		return curr(ctx, call)
	}
}

// TypedHandler is a strongly-typed context-aware unary RPC handler function.
type TypedHandler[Req any, Resp any] func(ctx context.Context, req Req) (Resp, error)

// RawRequest is passed to a RawHandlerFunc for untyped or gateway RPC methods.
type RawRequest struct {
	Info    *CallInfo
	Codec   Codec
	Payload []byte
}

// RawResponse is returned by a RawHandlerFunc.
type RawResponse struct {
	Payload  []byte
	Metadata Metadata
}

// RawHandlerFunc handles an untyped unary RPC invocation.
type RawHandlerFunc func(ctx context.Context, req *RawRequest) (*RawResponse, error)

type registeredMethod struct {
	spec        MethodSpec
	reqTypeName string
	resTypeName string
	invoke      UnaryServerHandler
}

// MethodDescriptor provides read-only introspection metadata for a registered RPC method.
type MethodDescriptor struct {
	Service              string   `json:"service"`
	Method               string   `json:"method"`
	Version              string   `json:"version"`
	MinCompatibleVersion string   `json:"min_compatible_version,omitempty"`
	CompatibleAliases    []string `json:"compatible_aliases,omitempty"`
	RequestType          string   `json:"request_type"`
	ResponseType         string   `json:"response_type"`
	Idempotent           bool     `json:"idempotent"`
	RequireAuth          bool     `json:"require_auth"`
	Deprecated           bool     `json:"deprecated,omitempty"`
	DeprecationNotice    string   `json:"deprecation_notice,omitempty"`
	Description          string   `json:"description,omitempty"`
}

// Registry stores explicitly registered RPC services, methods, and versioned contracts.
type Registry struct {
	mu      sync.RWMutex
	frozen  bool
	// service -> method -> version -> *registeredMethod
	methods map[string]map[string]map[string]*registeredMethod
	// canonical list of primary registrations (excluding alias pointers)
	primary []*registeredMethod
}

// NewRegistry creates an empty method Registry.
func NewRegistry() *Registry {
	return &Registry{
		methods: make(map[string]map[string]map[string]*registeredMethod),
	}
}

// Freeze locks the Registry against further method registrations.
func (r *Registry) Freeze() {
	r.mu.Lock()
	r.frozen = true
	r.mu.Unlock()
}

// IsFrozen reports whether the Registry has been frozen.
func (r *Registry) IsFrozen() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.frozen
}

// IsValidIdentifier validates a Service or Method name ([A-Za-z0-9_.-]+, 1..128 bytes).
func IsValidIdentifier(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		isAlpha := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		isDigit := ch >= '0' && ch <= '9'
		if !isAlpha && !isDigit && ch != '_' && ch != '.' && ch != '-' {
			return false
		}
	}
	return true
}

// IsValidContractVersion validates a contract version string (e.g. "v1", "v1.2", "v2.0.1-beta").
func IsValidContractVersion(v string) bool {
	if len(v) < 2 || len(v) > 64 || v[0] != 'v' {
		return false
	}
	if v[1] < '0' || v[1] > '9' {
		return false
	}
	for i := 1; i < len(v); i++ {
		ch := v[i]
		isAlpha := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		isDigit := ch >= '0' && ch <= '9'
		if !isAlpha && !isDigit && ch != '.' && ch != '-' && ch != '_' {
			return false
		}
	}
	return true
}

func parseMajorMinor(v string) (major int, minor int, hasMinor bool, ok bool) {
	if !strings.HasPrefix(v, "v") {
		return 0, 0, false, false
	}
	core := strings.SplitN(v[1:], "-", 2)[0]
	parts := strings.Split(core, ".")
	maj, err := strconv.Atoi(parts[0])
	if err != nil || maj < 0 {
		return 0, 0, false, false
	}
	if len(parts) == 1 {
		return maj, 0, false, true
	}
	min, err := strconv.Atoi(parts[1])
	if err != nil || min < 0 {
		return 0, 0, false, false
	}
	return maj, min, true, true
}

func normalizeAndValidateMethodSpec(spec MethodSpec) (MethodSpec, error) {
	spec.Service = strings.TrimSpace(spec.Service)
	spec.Method = strings.TrimSpace(spec.Method)
	spec.Version = strings.TrimSpace(spec.Version)
	if spec.Version == "" {
		spec.Version = "v1"
	}
	if !IsValidIdentifier(spec.Service) {
		return spec, fmt.Errorf("%w: invalid service name %q", ErrInvalidRegistration, spec.Service)
	}
	if !IsValidIdentifier(spec.Method) {
		return spec, fmt.Errorf("%w: invalid method name %q", ErrInvalidRegistration, spec.Method)
	}
	if !IsValidContractVersion(spec.Version) {
		return spec, fmt.Errorf("%w: invalid contract version %q (must start with 'v' followed by digits)", ErrInvalidRegistration, spec.Version)
	}
	if spec.MinCompatibleVersion != "" {
		spec.MinCompatibleVersion = strings.TrimSpace(spec.MinCompatibleVersion)
		if !IsValidContractVersion(spec.MinCompatibleVersion) {
			return spec, fmt.Errorf("%w: invalid MinCompatibleVersion %q", ErrInvalidRegistration, spec.MinCompatibleVersion)
		}
		maj1, min1, _, ok1 := parseMajorMinor(spec.Version)
		maj2, min2, _, ok2 := parseMajorMinor(spec.MinCompatibleVersion)
		if !ok1 || !ok2 || maj1 != maj2 || min2 > min1 {
			return spec, fmt.Errorf("%w: MinCompatibleVersion %q is incompatible with Version %q", ErrInvalidRegistration, spec.MinCompatibleVersion, spec.Version)
		}
	}
	cleanAliases := make([]string, 0, len(spec.CompatibleAliases))
	for _, a := range spec.CompatibleAliases {
		a = strings.TrimSpace(a)
		if a == "" || a == spec.Version {
			continue
		}
		if !IsValidContractVersion(a) {
			return spec, fmt.Errorf("%w: invalid compatible version alias %q", ErrInvalidRegistration, a)
		}
		cleanAliases = append(cleanAliases, a)
	}
	spec.CompatibleAliases = cleanAliases
	return spec, nil
}

// RegisterMethod registers a strongly-typed unary RPC method on reg.
// It validates the service/method/version names and verifies that Req and Resp types
// are valid serializable contract types BEFORE serving.
func RegisterMethod[Req any, Resp any](reg *Registry, spec MethodSpec, handler TypedHandler[Req, Resp]) error {
	if reg == nil {
		return fmt.Errorf("%w: nil Registry", ErrInvalidRegistration)
	}
	if handler == nil {
		return fmt.Errorf("%w: nil TypedHandler for %s/%s", ErrInvalidRegistration, spec.Service, spec.Method)
	}
	normSpec, err := normalizeAndValidateMethodSpec(spec)
	if err != nil {
		return err
	}

	var zeroReq Req
	var zeroResp Resp
	reqType := reflect.TypeOf(&zeroReq).Elem()
	resType := reflect.TypeOf(&zeroResp).Elem()
	if err := ValidateContractType(reqType); err != nil {
		return fmt.Errorf("request type of %s/%s: %w", normSpec.Service, normSpec.Method, err)
	}
	if err := ValidateContractType(resType); err != nil {
		return fmt.Errorf("response type of %s/%s: %w", normSpec.Service, normSpec.Method, err)
	}

	reqValImpl, reqPtrImpl := typeImplementsValidator(reqType)
	resValImpl, resPtrImpl := typeImplementsValidator(resType)

	rm := &registeredMethod{
		spec:        normSpec,
		reqTypeName: reqType.String(),
		resTypeName: resType.String(),
		invoke: func(ctx context.Context, call *InboundCall) (*OutboundResponse, error) {
			var reqVal Req
			if len(call.Payload) > 0 {
				if err := call.Codec.Unmarshal(call.Payload, &reqVal); err != nil {
					return nil, &RPCError{
						Code:    CodeInvalidArgument,
						Message: fmt.Sprintf("invalid %s request payload: %v", call.Codec.Name(), err),
						Cause:   ErrInvalidArgument,
					}
				}
			}
			if reqValImpl {
				if err := runValidator(reqVal); err != nil {
					return nil, &RPCError{
						Code:    CodeInvalidArgument,
						Message: "request contract validation failed: " + err.Error(),
						Cause:   ErrInvalidArgument,
					}
				}
			}
			if reqPtrImpl {
				if err := runValidator(&reqVal); err != nil {
					return nil, &RPCError{
						Code:    CodeInvalidArgument,
						Message: "request contract validation failed: " + err.Error(),
						Cause:   ErrInvalidArgument,
					}
				}
			}
			call.Request = reqVal

			respVal, herr := handler(ctx, reqVal)
			if herr != nil {
				return nil, herr
			}
			if resValImpl {
				if err := runValidator(respVal); err != nil {
					return nil, &RPCError{
						Code:    CodeInternal,
						Message: "response contract validation failed: " + err.Error(),
						Cause:   ErrInternal,
					}
				}
			}
			if resPtrImpl {
				if err := runValidator(&respVal); err != nil {
					return nil, &RPCError{
						Code:    CodeInternal,
						Message: "response contract validation failed: " + err.Error(),
						Cause:   ErrInternal,
					}
				}
			}
			encoded, merr := call.Codec.Marshal(respVal)
			if merr != nil {
				return nil, &RPCError{
					Code:    CodeInternal,
					Message: "failed to encode response payload: " + merr.Error(),
					Cause:   ErrInternal,
				}
			}
			return &OutboundResponse{
				Payload: encoded,
				Value:   respVal,
			}, nil
		},
	}

	return reg.insertMethod(rm)
}

// RegisterRawMethod registers an untyped RawHandlerFunc on reg.
func (r *Registry) RegisterRawMethod(spec MethodSpec, handler RawHandlerFunc) error {
	if r == nil {
		return fmt.Errorf("%w: nil Registry", ErrInvalidRegistration)
	}
	if handler == nil {
		return fmt.Errorf("%w: nil RawHandlerFunc for %s/%s", ErrInvalidRegistration, spec.Service, spec.Method)
	}
	normSpec, err := normalizeAndValidateMethodSpec(spec)
	if err != nil {
		return err
	}
	rm := &registeredMethod{
		spec:        normSpec,
		reqTypeName: "[]byte",
		resTypeName: "[]byte",
		invoke: func(ctx context.Context, call *InboundCall) (*OutboundResponse, error) {
			rawResp, err := handler(ctx, &RawRequest{
				Info:    call.Info,
				Codec:   call.Codec,
				Payload: call.Payload,
			})
			if err != nil {
				return nil, err
			}
			if rawResp == nil {
				return &OutboundResponse{}, nil
			}
			for k, v := range rawResp.Metadata {
				_ = call.Info.SetResponseMetadata(k, v)
			}
			return &OutboundResponse{
				Payload:  rawResp.Payload,
				Metadata: rawResp.Metadata,
			}, nil
		},
	}
	return r.insertMethod(rm)
}

func (r *Registry) insertMethod(rm *registeredMethod) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return ErrRegistrationFrozen
	}
	svcMap := r.methods[rm.spec.Service]
	if svcMap == nil {
		svcMap = make(map[string]map[string]*registeredMethod)
		r.methods[rm.spec.Service] = svcMap
	}
	verMap := svcMap[rm.spec.Method]
	if verMap == nil {
		verMap = make(map[string]*registeredMethod)
		svcMap[rm.spec.Method] = verMap
	}
	key := rm.spec.Service + "/" + rm.spec.Method

	// Collect all version keys this registration claims (primary + compatible range + aliases)
	claimedVersions := []string{rm.spec.Version}
	if rm.spec.MinCompatibleVersion != "" {
		maj, maxMin, hasMin, ok1 := parseMajorMinor(rm.spec.Version)
		_, minMin, _, ok2 := parseMajorMinor(rm.spec.MinCompatibleVersion)
		if ok1 && ok2 && hasMin {
			for m := minMin; m < maxMin; m++ {
				claimedVersions = append(claimedVersions, fmt.Sprintf("v%d.%d", maj, m))
			}
			if minMin == 0 {
				claimedVersions = append(claimedVersions, fmt.Sprintf("v%d", maj))
			}
		}
	}
	claimedVersions = append(claimedVersions, rm.spec.CompatibleAliases...)

	// Deduplicate within claimedVersions and check for conflicts against already-registered versions
	uniqueClaims := make([]string, 0, len(claimedVersions))
	seen := make(map[string]bool, len(claimedVersions))
	for _, v := range claimedVersions {
		if seen[v] {
			continue
		}
		seen[v] = true
		if _, exists := verMap[v]; exists {
			return fmt.Errorf("%w: %s@%s is already registered", ErrDuplicateMethod, key, v)
		}
		uniqueClaims = append(uniqueClaims, v)
	}

	for _, v := range uniqueClaims {
		verMap[v] = rm
	}
	r.primary = append(r.primary, rm)
	return nil
}

// Resolve looks up a registered method for (service, method, requestedVersion).
// If the service/method does not exist, it returns CodeUnknownMethod.
// If the service/method exists but requestedVersion is not supported, it returns
// CodeUnsupportedVersion with SupportedVersions populated.
func (r *Registry) Resolve(service, method, requestedVersion string) (*registeredMethod, string, *RPCError) {
	svc := trimASCIIWhitespace(service)
	mth := trimASCIIWhitespace(method)
	reqVer := trimASCIIWhitespace(requestedVersion)
	if reqVer == "" {
		reqVer = "v1"
	}

	r.mu.RLock()
	var verMap map[string]*registeredMethod
	if svcMap := r.methods[svc]; svcMap != nil {
		verMap = svcMap[mth]
	}
	if verMap == nil {
		r.mu.RUnlock()
		key := svc + "/" + mth
		return nil, "", &RPCError{
			Code:    CodeUnknownMethod,
			Message: fmt.Sprintf("unknown rpc method %q", key),
			Service: svc,
			Method:  mth,
			Version: reqVer,
			Outcome: OutcomeNotDispatched,
			Cause:   ErrUnknownMethod,
		}
	}
	rm, ok := verMap[reqVer]
	if ok {
		r.mu.RUnlock()
		return rm, rm.spec.Version, nil
	}

	// Collect sorted supported version keys for diagnostic clarity
	sup := make([]string, 0, len(verMap))
	for v := range verMap {
		sup = append(sup, v)
	}
	r.mu.RUnlock()
	sort.Strings(sup)
	key := svc + "/" + mth

	return nil, "", &RPCError{
		Code:              CodeUnsupportedVersion,
		Message:           fmt.Sprintf("method %q does not support contract version %q (supported: %s)", key, reqVer, strings.Join(sup, ", ")),
		Service:           svc,
		Method:            mth,
		Version:           reqVer,
		SupportedVersions: sup,
		Outcome:           OutcomeNotDispatched,
		Details: map[string]string{
			"requested_version":  reqVer,
			"supported_versions": strings.Join(sup, ","),
		},
		Cause: ErrUnsupportedVersion,
	}
}

// Descriptors returns a sorted list of all primary registered MethodDescriptors.
func (r *Registry) Descriptors() []MethodDescriptor {
	r.mu.RLock()
	out := make([]MethodDescriptor, 0, len(r.primary))
	for _, rm := range r.primary {
		out = append(out, MethodDescriptor{
			Service:              rm.spec.Service,
			Method:               rm.spec.Method,
			Version:              rm.spec.Version,
			MinCompatibleVersion: rm.spec.MinCompatibleVersion,
			CompatibleAliases:    append([]string(nil), rm.spec.CompatibleAliases...),
			RequestType:          rm.reqTypeName,
			ResponseType:         rm.resTypeName,
			Idempotent:           rm.spec.Idempotent,
			RequireAuth:          rm.spec.RequireAuth,
			Deprecated:           rm.spec.Deprecated,
			DeprecationNotice:    rm.spec.DeprecationNotice,
			Description:          rm.spec.Description,
		})
	}
	r.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Service != out[j].Service {
			return out[i].Service < out[j].Service
		}
		if out[i].Method != out[j].Method {
			return out[i].Method < out[j].Method
		}
		return out[i].Version < out[j].Version
	})
	return out
}
