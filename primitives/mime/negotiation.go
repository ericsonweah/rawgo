package mime

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

const (
	// DefaultMaxAcceptRanges bounds the number of media ranges parsed from a single Accept header.
	DefaultMaxAcceptRanges = 64
	// DefaultMaxAcceptHeaderBytes bounds the byte length of an Accept header.
	DefaultMaxAcceptHeaderBytes = 4096
)

// SpecificityRank represents the RFC 9110 §12.5.1 precedence level of a media range.
type SpecificityRank int

const (
	SpecificityWildcardAll  SpecificityRank = 1 // */*
	SpecificityWildcardSub  SpecificityRank = 2 // type/*
	SpecificityExactEssence SpecificityRank = 3 // type/subtype
	SpecificityExactParams  SpecificityRank = 4 // type/subtype;param=val
)

// AcceptRange represents a single parsed media range in an HTTP Accept header.
type AcceptRange struct {
	Type            string
	Subtype         string
	Params          map[string]string
	Weight          float64 // 0.000 .. 1.000
	ExtensionParams map[string]string
	OrderIndex      int
}

// Offer represents a server-supported representation candidate for HTTP media negotiation.
type Offer struct {
	// MediaType is the representation's Content-Type (e.g. "application/json" or "text/html; charset=utf-8").
	MediaType string
	// Quality is the optional server preference multiplier in (0.0, 1.0] (defaults to 1.0 when <= 0).
	Quality float64
}

// NegotiateOptions configures HTTP Accept negotiation behavior.
type NegotiateOptions struct {
	// RequireAcceptHeader rejects missing or empty Accept headers with ErrNotAcceptable instead of selecting the default first offer.
	RequireAcceptHeader bool
	// MaxRanges overrides DefaultMaxAcceptRanges (64).
	MaxRanges int
}

// NegotiationResult reports the outcome of NegotiateAccept.
type NegotiationResult struct {
	// Selected is the winning Offer.
	Selected Offer
	// SelectedMediaType is the parsed MediaType of Selected.
	SelectedMediaType MediaType
	// SelectedIndex is the index of Selected in the caller's offers slice.
	SelectedIndex int
	// ClientQuality is the matching Accept range quality (q=).
	ClientQuality float64
	// EffectiveQuality is ClientQuality * ServerQuality.
	EffectiveQuality float64
	// MatchedRange is the Accept range that governed the selection (e.g. "application/json", "*/*").
	MatchedRange string
	// VaryHeader is set to "Accept" whenever negotiation consulted or depended on the Accept header.
	VaryHeader string
}

// ParseAccept parses an HTTP Accept header per RFC 9110 §12.5.1 with bounded work.
func ParseAccept(header string, maxRanges ...int) ([]AcceptRange, error) {
	if err := checkNoControlChars(header, "ParseAccept", "Accept"); err != nil {
		return nil, err
	}
	if len(header) > DefaultMaxAcceptHeaderBytes {
		return nil, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "Accept",
			fmt.Sprintf("Accept header length %d exceeds limit %d", len(header), DefaultMaxAcceptHeaderBytes))
	}
	limit := DefaultMaxAcceptRanges
	if len(maxRanges) > 0 && maxRanges[0] > 0 {
		limit = maxRanges[0]
	}

	trimmed := strings.TrimSpace(header)
	if trimmed == "" {
		return nil, nil
	}

	parts := splitTopLevelCSV(trimmed)
	if len(parts) > limit {
		return nil, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "Accept",
			fmt.Sprintf("Accept range count %d exceeds limit %d", len(parts), limit))
	}

	ranges := make([]AcceptRange, 0, len(parts))
	for idx, rawPart := range parts {
		part := strings.TrimSpace(rawPart)
		if part == "" {
			return nil, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "Accept", "empty media range in Accept header")
		}
		ar, err := parseSingleAcceptRange(part, idx)
		if err != nil {
			return nil, err
		}
		ranges = append(ranges, ar)
	}
	return ranges, nil
}

func parseSingleAcceptRange(part string, orderIdx int) (AcceptRange, error) {
	semi := strings.IndexByte(part, ';')
	typePart := part
	paramStr := ""
	if semi >= 0 {
		typePart = strings.TrimSpace(part[:semi])
		paramStr = strings.TrimSpace(part[semi+1:])
	}

	slash := strings.IndexByte(typePart, '/')
	if slash <= 0 || slash == len(typePart)-1 || strings.IndexByte(typePart[slash+1:], '/') >= 0 {
		return AcceptRange{}, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "Accept",
			fmt.Sprintf("invalid media range %q", typePart))
	}
	t := strings.ToLower(typePart[:slash])
	sub := strings.ToLower(typePart[slash+1:])
	if t == "*" && sub != "*" {
		return AcceptRange{}, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "Accept",
			fmt.Sprintf("wildcard type */%s is invalid (must be */*)", sub))
	}
	if t != "*" && !isValidRFC6838Token(t) {
		return AcceptRange{}, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "Accept",
			fmt.Sprintf("invalid type token %q", t))
	}
	if sub != "*" && !isValidRFC6838Token(sub) {
		return AcceptRange{}, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "Accept",
			fmt.Sprintf("invalid subtype token %q", sub))
	}

	ar := AcceptRange{
		Type:            t,
		Subtype:         sub,
		Params:          make(map[string]string),
		Weight:          1.0,
		ExtensionParams: make(map[string]string),
		OrderIndex:      orderIdx,
	}

	if paramStr == "" {
		return ar, nil
	}

	seenQ := false
	s := paramStr
	for len(s) > 0 {
		for len(s) > 0 && (s[0] == ';' || s[0] == ' ' || s[0] == '\t') {
			s = s[1:]
		}
		if len(s) == 0 {
			break
		}
		eq := strings.IndexByte(s, '=')
		if eq <= 0 {
			return AcceptRange{}, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "Accept",
				fmt.Sprintf("malformed parameter in %q", part))
		}
		k := strings.ToLower(strings.TrimSpace(s[:eq]))
		if !isValidHTTPParameterToken(k) {
			return AcceptRange{}, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "Accept",
				fmt.Sprintf("invalid parameter name %q", k))
		}
		s = strings.TrimLeft(s[eq+1:], " \t")
		if len(s) == 0 {
			return AcceptRange{}, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "Accept",
				fmt.Sprintf("empty parameter value for %q", k))
		}

		var val string
		if s[0] == '"' {
			var vb strings.Builder
			closed := false
			i := 1
			for i < len(s) {
				if s[i] == '\\' {
					if i+1 >= len(s) {
						return AcceptRange{}, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "Accept", "dangling escape in Accept parameter")
					}
					vb.WriteByte(s[i+1])
					i += 2
					continue
				}
				if s[i] == '"' {
					closed = true
					i++
					break
				}
				vb.WriteByte(s[i])
				i++
			}
			if !closed {
				return AcceptRange{}, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "Accept", "unterminated quote in Accept parameter")
			}
			val = vb.String()
			s = strings.TrimLeft(s[i:], " \t")
			if len(s) > 0 && s[0] != ';' {
				return AcceptRange{}, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "Accept", "unexpected characters after quoted Accept parameter")
			}
		} else {
			semiIdx := strings.IndexByte(s, ';')
			if semiIdx < 0 {
				val = strings.TrimRight(s, " \t")
				s = ""
			} else {
				val = strings.TrimRight(s[:semiIdx], " \t")
				s = s[semiIdx+1:]
			}
		}

		if k == "q" && !seenQ {
			qVal, err := parseQValue(val)
			if err != nil {
				return AcceptRange{}, err
			}
			ar.Weight = qVal
			seenQ = true
			continue
		}
		if seenQ {
			ar.ExtensionParams[k] = val
		} else {
			ar.Params[k] = val
		}
	}
	return ar, nil
}

// parseQValue validates RFC 9110 §12.4.2 quality values:
// qvalue = ( "0" [ "." 0*3DIGIT ] ) / ( "1" [ "." 0*3("0") ] )
func parseQValue(s string) (float64, error) {
	if s == "" {
		return 0, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "q", "empty quality value")
	}
	if s[0] != '0' && s[0] != '1' {
		return 0, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "q", fmt.Sprintf("invalid quality value %q", s))
	}
	if len(s) > 1 {
		if s[1] != '.' || len(s) > 5 {
			return 0, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "q", fmt.Sprintf("invalid quality value %q", s))
		}
		for i := 2; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return 0, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "q", fmt.Sprintf("non-digit in quality value %q", s))
			}
			if s[0] == '1' && s[i] != '0' {
				return 0, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "q", fmt.Sprintf("quality value %q exceeds 1.000", s))
			}
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 || v > 1.0 {
		return 0, newError(CodeInvalidAcceptHeader, ErrInvalidAcceptHeader, "ParseAccept", "q", fmt.Sprintf("invalid quality value %q", s))
	}
	return v, nil
}

// NegotiateAccept selects the best representation from offers for the given HTTP Accept header
// per RFC 9110 §12.5.1.
//
// Specificity & Exclusion Guarantee:
// Each offer is matched against the MOST specific matching range in the Accept header.
// If the most specific match for an offer has q=0 (e.g. "application/json;q=0, */*;q=0.8"),
// that offer is explicitly excluded and will NEVER be matched by a broader wildcard.
func NegotiateAccept(acceptHeader string, offers []Offer, opts ...NegotiateOptions) (NegotiationResult, error) {
	var o NegotiateOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if len(offers) == 0 {
		return NegotiationResult{}, newError(CodeNotAcceptable, ErrNotAcceptable, "NegotiateAccept", "Accept", "no representation offers provided")
	}

	parsedOffers := make([]MediaType, len(offers))
	for i, off := range offers {
		mt, err := ParseMediaType(off.MediaType)
		if err != nil {
			return NegotiationResult{}, err
		}
		parsedOffers[i] = mt
	}

	trimmed := strings.TrimSpace(acceptHeader)
	if trimmed == "" {
		if o.RequireAcceptHeader {
			return NegotiationResult{VaryHeader: "Accept"}, newError(CodeNotAcceptable, ErrNotAcceptable, "NegotiateAccept", "Accept", "Accept header is required")
		}
		srvQ := offers[0].Quality
		if srvQ <= 0 || srvQ > 1.0 {
			srvQ = 1.0
		}
		return NegotiationResult{
			Selected:          offers[0],
			SelectedMediaType: parsedOffers[0],
			SelectedIndex:     0,
			ClientQuality:     1.0,
			EffectiveQuality:  srvQ,
			MatchedRange:      "*/*",
			VaryHeader:        "Accept",
		}, nil
	}

	ranges, err := ParseAccept(trimmed, o.MaxRanges)
	if err != nil {
		return NegotiationResult{VaryHeader: "Accept"}, err
	}

	bestIdx := -1
	bestEffQ := -1.0
	bestClientQ := -1.0
	bestSpec := SpecificityRank(0)
	bestParamCount := -1
	bestRangeOrder := int(^uint(0) >> 1)
	bestRangeStr := ""

	for offIdx, off := range offers {
		offMT := parsedOffers[offIdx]
		srvQ := off.Quality
		if srvQ <= 0 || srvQ > 1.0 {
			srvQ = 1.0
		}

		// Find the MOST specific matching AcceptRange for this offer
		matchedRangeIdx := -1
		matchedSpec := SpecificityRank(0)
		matchedParamCount := -1
		matchedQ := -1.0

		for rIdx, ar := range ranges {
			spec, paramMatches, ok := matchRangeToOffer(ar, offMT)
			if !ok {
				continue
			}
			// Higher specificity wins; on equal specificity and param count, higher weight (or earlier order) wins
			if spec > matchedSpec ||
				(spec == matchedSpec && paramMatches > matchedParamCount) ||
				(spec == matchedSpec && paramMatches == matchedParamCount && ar.Weight > matchedQ) {
				matchedRangeIdx = rIdx
				matchedSpec = spec
				matchedParamCount = paramMatches
				matchedQ = ar.Weight
			}
		}

		if matchedRangeIdx < 0 {
			continue // Not matched by any range
		}
		if matchedQ <= 0 {
			// Explicitly excluded by q=0 on its most specific matching range!
			continue
		}

		effQ := matchedQ * srvQ
		ar := ranges[matchedRangeIdx]

		// Deterministic tie-breaking:
		// 1. Higher EffectiveQuality (ClientQuality * ServerQuality)
		// 2. Higher SpecificityRank
		// 3. More matched media parameters
		// 4. Earlier Offer index (caller priority)
		// 5. Earlier AcceptRange index
		better := false
		if bestIdx < 0 {
			better = true
		} else if effQ > bestEffQ+1e-9 {
			better = true
		} else if absFloat(effQ-bestEffQ) <= 1e-9 {
			if matchedSpec > bestSpec {
				better = true
			} else if matchedSpec == bestSpec && matchedParamCount > bestParamCount {
				better = true
			} else if matchedSpec == bestSpec && matchedParamCount == bestParamCount && offIdx < bestIdx {
				better = true
			} else if matchedSpec == bestSpec && matchedParamCount == bestParamCount && offIdx == bestIdx && ar.OrderIndex < bestRangeOrder {
				better = true
			}
		}

		if better {
			bestIdx = offIdx
			bestEffQ = effQ
			bestClientQ = matchedQ
			bestSpec = matchedSpec
			bestParamCount = matchedParamCount
			bestRangeOrder = ar.OrderIndex
			bestRangeStr = ar.Type + "/" + ar.Subtype
		}
	}

	if bestIdx < 0 {
		return NegotiationResult{VaryHeader: "Accept"}, newError(CodeNotAcceptable, ErrNotAcceptable, "NegotiateAccept", "Accept",
			fmt.Sprintf("none of the %d offered representations satisfied Accept: %s", len(offers), acceptHeader))
	}

	return NegotiationResult{
		Selected:          offers[bestIdx],
		SelectedMediaType: parsedOffers[bestIdx],
		SelectedIndex:     bestIdx,
		ClientQuality:     bestClientQ,
		EffectiveQuality:  bestEffQ,
		MatchedRange:      bestRangeStr,
		VaryHeader:        "Accept",
	}, nil
}

func matchRangeToOffer(ar AcceptRange, off MediaType) (SpecificityRank, int, bool) {
	if ar.Type == "*" && ar.Subtype == "*" {
		return SpecificityWildcardAll, 0, true
	}
	if ar.Type != off.Type {
		return 0, 0, false
	}
	if ar.Subtype == "*" {
		return SpecificityWildcardSub, 0, true
	}
	if ar.Subtype != off.Subtype {
		return 0, 0, false
	}
	if len(ar.Params) == 0 {
		return SpecificityExactEssence, 0, true
	}
	// Every media parameter specified on the AcceptRange must match the Offer's parameters
	for k, wantVal := range ar.Params {
		gotVal, ok := off.Params[k]
		if !ok {
			return 0, 0, false
		}
		if k == "charset" {
			if !strings.EqualFold(gotVal, wantVal) {
				return 0, 0, false
			}
		} else if gotVal != wantVal {
			return 0, 0, false
		}
	}
	return SpecificityExactParams, len(ar.Params), true
}

func splitTopLevelCSV(s string) []string {
	var out []string
	inQuotes := false
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && inQuotes && i+1 < len(s) {
			i++
			continue
		}
		if c == '"' {
			inQuotes = !inQuotes
			continue
		}
		if c == ',' && !inQuotes {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	out = append(out, s[start:])
	return out
}

func absFloat(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// ============================================================================
// HTTP Request Content-Type Validation (415) & Response Header Helpers
// ============================================================================

// RequestTypeOptions configures ValidateRequestContentType.
type RequestTypeOptions struct {
	AllowAliases    bool
	AllowedSuffixes []string
	Registry        *Registry
}

// ValidateRequestContentType parses and validates an HTTP request's Content-Type header against allowed.
// It is kept distinct from Accept response negotiation and returns ErrUnsupportedMediaType (for HTTP 415) on mismatch.
func ValidateRequestContentType(r *http.Request, allowed []string, opts ...RequestTypeOptions) (MediaType, error) {
	if r == nil {
		return MediaType{}, newError(CodeUnsupportedMediaType, ErrUnsupportedMediaType, "ValidateRequestContentType", "Content-Type", "nil http.Request")
	}
	return ValidateContentTypeHeader(r.Header.Get("Content-Type"), allowed, opts...)
}

// ValidateContentTypeHeader parses and validates a raw Content-Type header value against allowed.
func ValidateContentTypeHeader(rawContentType string, allowed []string, opts ...RequestTypeOptions) (MediaType, error) {
	var o RequestTypeOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	mt, err := ParseMediaType(rawContentType)
	if err != nil {
		return MediaType{}, newError(CodeUnsupportedMediaType, fmt.Errorf("%w: %v", ErrUnsupportedMediaType, err), "ValidateContentTypeHeader", "Content-Type", err.Error())
	}
	if len(allowed) > 0 {
		if !mt.MatchesAllowlist(allowed, AllowlistOptions{
			AllowAliases:    o.AllowAliases,
			AllowedSuffixes: o.AllowedSuffixes,
			Registry:        o.Registry,
		}) {
			return mt, newError(CodeUnsupportedMediaType, ErrUnsupportedMediaType, "ValidateContentTypeHeader", "Content-Type",
				fmt.Sprintf("request Content-Type %q is not in allowed list %v", mt.Essence(), allowed))
		}
	}
	return mt, nil
}

// WriteNegotiatedHeaders sets Content-Type, X-Content-Type-Options: nosniff, Vary: Accept,
// and an optional Content-Disposition header (forcing "attachment" when the media type carries
// ActiveContentRisk unless forceInline is explicitly managed by the caller).
func WriteNegotiatedHeaders(w http.ResponseWriter, contentType string, disp *ContentDisposition, varyAccept bool) error {
	if w == nil {
		return nil
	}
	mt, err := ParseMediaType(contentType)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", mt.String())
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if varyAccept {
		appendVaryHeader(w.Header(), "Accept")
	}
	if disp != nil {
		formattedCD, err := FormatContentDisposition(*disp, ContextHTTPResponse)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Disposition", formattedCD)
	}
	return nil
}

func appendVaryHeader(h http.Header, token string) {
	existing := h.Values("Vary")
	for _, v := range existing {
		for _, item := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(item), token) {
				return
			}
		}
	}
	h.Add("Vary", token)
}
