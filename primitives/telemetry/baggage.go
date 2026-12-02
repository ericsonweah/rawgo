package telemetry

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

const (
	// HeaderBaggage is the canonical W3C Baggage propagation header key.
	HeaderBaggage = "baggage"

	// MaxBaggageMembers is the W3C Baggage Recommendation ceiling on list-members (64).
	MaxBaggageMembers = 64
	// MaxBaggageMemberBytes is the W3C ceiling per serialized list-member (4096 bytes).
	MaxBaggageMemberBytes = 4096
	// MaxBaggageBytes is the W3C ceiling on the entire serialized baggage header (8192 bytes).
	MaxBaggageBytes = 8192
)

var (
	// ErrInvalidBaggage indicates malformed W3C baggage header syntax.
	ErrInvalidBaggage = errors.New("telemetry: invalid W3C baggage header")
	// ErrBaggageLimitExceeded indicates baggage exceeded W3C member count or byte-size limits.
	ErrBaggageLimitExceeded = errors.New("telemetry: W3C baggage member or byte limit exceeded")
)

// BaggageProperty represents an optional ";key=value" or ";flag" metadata property on a BaggageMember.
type BaggageProperty struct {
	Key   string `json:"key"`
	Value string `json:"value,omitempty"`
}

// BaggageMember represents one key=value entry in a W3C Baggage header.
type BaggageMember struct {
	Key        string            `json:"key"`
	Value      string            `json:"value"`
	Properties []BaggageProperty `json:"properties,omitempty"`
}

// Baggage is an immutable-value W3C Baggage collection propagated across HTTP, WS, RPC, and Queue boundaries.
type Baggage struct {
	members []BaggageMember
}

type baggageCtxKey struct{}

// ContextWithBaggage returns a derived context carrying bag.
func ContextWithBaggage(ctx context.Context, bag Baggage) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, baggageCtxKey{}, bag.Clone())
}

// BaggageFromContext retrieves the active W3C Baggage from ctx.
func BaggageFromContext(ctx context.Context) (Baggage, bool) {
	if ctx == nil {
		return Baggage{}, false
	}
	bag, ok := ctx.Value(baggageCtxKey{}).(Baggage)
	if !ok || len(bag.members) == 0 {
		return Baggage{}, false
	}
	return bag.Clone(), true
}

// NewBaggage constructs a validated W3C Baggage from members.
func NewBaggage(members ...BaggageMember) (Baggage, error) {
	var b Baggage
	for _, m := range members {
		var err error
		b, err = b.Set(m.Key, m.Value, m.Properties...)
		if err != nil {
			return Baggage{}, err
		}
	}
	return b, nil
}

// Clone returns a deep value copy of b.
func (b Baggage) Clone() Baggage {
	if len(b.members) == 0 {
		return Baggage{}
	}
	cp := make([]BaggageMember, len(b.members))
	for i, m := range b.members {
		cp[i] = BaggageMember{
			Key:        m.Key,
			Value:      m.Value,
			Properties: slices.Clone(m.Properties),
		}
	}
	return Baggage{members: cp}
}

// Len returns the number of baggage members.
func (b Baggage) Len() int { return len(b.members) }

// Members returns a copy of all members in insertion order.
func (b Baggage) Members() []BaggageMember {
	return b.Clone().members
}

// Get looks up key and returns its decoded value and true if present.
func (b Baggage) Get(key string) (string, bool) {
	key = strings.TrimSpace(key)
	for _, m := range b.members {
		if m.Key == key {
			return m.Value, true
		}
	}
	return "", false
}

// Set returns a new Baggage with key updated or appended, enforcing W3C syntax and size bounds.
func (b Baggage) Set(key, value string, props ...BaggageProperty) (Baggage, error) {
	key = strings.TrimSpace(key)
	if !isValidBaggageToken(key) {
		return b, fmt.Errorf("%w: invalid member key %q", ErrInvalidBaggage, key)
	}
	for _, p := range props {
		if !isValidBaggageToken(strings.TrimSpace(p.Key)) {
			return b, fmt.Errorf("%w: invalid property key %q", ErrInvalidBaggage, p.Key)
		}
	}

	next := b.Clone()
	member := BaggageMember{
		Key:        key,
		Value:      value,
		Properties: slices.Clone(props),
	}
	if len(encodeBaggageMember(member)) > MaxBaggageMemberBytes {
		return b, ErrBaggageLimitExceeded
	}

	replaced := false
	for i := range next.members {
		if next.members[i].Key == key {
			next.members[i] = member
			replaced = true
			break
		}
	}
	if !replaced {
		if len(next.members) >= MaxBaggageMembers {
			return b, ErrBaggageLimitExceeded
		}
		next.members = append(next.members, member)
	}
	if len(next.String()) > MaxBaggageBytes {
		return b, ErrBaggageLimitExceeded
	}
	return next, nil
}

// Delete returns a new Baggage with key removed.
func (b Baggage) Delete(key string) Baggage {
	key = strings.TrimSpace(key)
	if len(b.members) == 0 {
		return Baggage{}
	}
	out := make([]BaggageMember, 0, len(b.members))
	for _, m := range b.members {
		if m.Key != key {
			out = append(out, BaggageMember{
				Key:        m.Key,
				Value:      m.Value,
				Properties: slices.Clone(m.Properties),
			})
		}
	}
	return Baggage{members: out}
}

// String formats b into a canonical W3C baggage header value.
func (b Baggage) String() string {
	if len(b.members) == 0 {
		return ""
	}
	parts := make([]string, len(b.members))
	for i, m := range b.members {
		parts[i] = encodeBaggageMember(m)
	}
	return strings.Join(parts, ",")
}

// ParseBaggage parses a W3C baggage header string into a validated Baggage value.
func ParseBaggage(header string) (Baggage, error) {
	if len(header) > MaxBaggageBytes {
		return Baggage{}, ErrBaggageLimitExceeded
	}
	trimmed := strings.TrimSpace(header)
	if trimmed == "" {
		return Baggage{}, nil
	}

	var members []BaggageMember
	indexByKey := make(map[string]int)

	for _, rawMember := range strings.Split(trimmed, ",") {
		rawMember = strings.TrimSpace(rawMember)
		if rawMember == "" {
			continue
		}
		if len(rawMember) > MaxBaggageMemberBytes {
			return Baggage{}, ErrBaggageLimitExceeded
		}

		segments := strings.Split(rawMember, ";")
		kv := segments[0]
		rawK, rawV, hasEq := strings.Cut(kv, "=")
		if !hasEq {
			return Baggage{}, fmt.Errorf("%w: missing '=' in %q", ErrInvalidBaggage, rawMember)
		}
		key := strings.TrimSpace(rawK)
		if !isValidBaggageToken(key) {
			return Baggage{}, fmt.Errorf("%w: invalid key %q", ErrInvalidBaggage, key)
		}
		val, err := url.PathUnescape(strings.TrimSpace(rawV))
		if err != nil {
			return Baggage{}, fmt.Errorf("%w: invalid percent-encoding in %q", ErrInvalidBaggage, rawV)
		}

		var props []BaggageProperty
		for _, propSeg := range segments[1:] {
			propSeg = strings.TrimSpace(propSeg)
			if propSeg == "" {
				continue
			}
			pk, pv, pHasEq := strings.Cut(propSeg, "=")
			pk = strings.TrimSpace(pk)
			if !isValidBaggageToken(pk) {
				return Baggage{}, fmt.Errorf("%w: invalid property key %q", ErrInvalidBaggage, pk)
			}
			var decPV string
			if pHasEq {
				decPV, err = url.PathUnescape(strings.TrimSpace(pv))
				if err != nil {
					return Baggage{}, fmt.Errorf("%w: invalid property value encoding", ErrInvalidBaggage)
				}
			}
			props = append(props, BaggageProperty{Key: pk, Value: decPV})
		}

		m := BaggageMember{Key: key, Value: val, Properties: props}
		if existingIdx, dup := indexByKey[key]; dup {
			members[existingIdx] = m
		} else {
			if len(members) >= MaxBaggageMembers {
				return Baggage{}, ErrBaggageLimitExceeded
			}
			indexByKey[key] = len(members)
			members = append(members, m)
		}
	}

	return Baggage{members: members}, nil
}

func encodeBaggageMember(m BaggageMember) string {
	var b strings.Builder
	b.WriteString(m.Key)
	b.WriteByte('=')
	b.WriteString(escapeBaggageOctets(m.Value))
	for _, p := range m.Properties {
		b.WriteByte(';')
		b.WriteString(strings.TrimSpace(p.Key))
		if p.Value != "" {
			b.WriteByte('=')
			b.WriteString(escapeBaggageOctets(p.Value))
		}
	}
	return b.String()
}

func escapeBaggageOctets(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		// W3C baggage-octet: %x21 / %x23-2B / %x2D-3A / %x3C-5B / %x5D-7E (excludes CTL, SP, DQUOTE, comma, semicolon, backslash)
		if c == 0x21 || (c >= 0x23 && c <= 0x2B) || (c >= 0x2D && c <= 0x3A) || (c >= 0x3C && c <= 0x5B) || (c >= 0x5D && c <= 0x7E) {
			if c == '%' {
				b.WriteString("%25")
			} else {
				b.WriteByte(c)
			}
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func isValidBaggageToken(s string) bool {
	if len(s) == 0 || len(s) > 256 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		// RFC 7230 tchar
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		isSym := c == '!' || c == '#' || c == '$' || c == '%' || c == '&' || c == '\'' ||
			c == '*' || c == '+' || c == '-' || c == '.' || c == '^' || c == '_' ||
			c == '`' || c == '|' || c == '~'
		if !isAlphaNum && !isSym {
			return false
		}
	}
	return true
}
