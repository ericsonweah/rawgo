package telemetry

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrInvalidOTLPWire indicates a malformed OTLP binary Protobuf or JSON payload.
	ErrInvalidOTLPWire = errors.New("telemetry: invalid OTLP wire payload")
	// ErrProfileNotFound indicates a requested ProfileSnapshot ID does not exist.
	ErrProfileNotFound = errors.New("telemetry: profile snapshot not found")
)

// =============================================================================
// 1. Pure-Go Protobuf Wire Primitives (Varint, Fixed64, Length-Delimited)
// =============================================================================

const (
	protoWireVarint  = 0
	protoWireFixed64 = 1
	protoWireBytes   = 2
	protoWireFixed32 = 5
)

func appendProtoTag(buf []byte, fieldNum int, wireType int) []byte {
	tag := uint64((fieldNum << 3) | (wireType & 0x7))
	return binary.AppendUvarint(buf, tag)
}

func appendProtoVarintField(buf []byte, fieldNum int, val uint64) []byte {
	if val == 0 {
		return buf
	}
	buf = appendProtoTag(buf, fieldNum, protoWireVarint)
	return binary.AppendUvarint(buf, val)
}

func appendProtoFixed64Field(buf []byte, fieldNum int, val uint64) []byte {
	if val == 0 {
		return buf
	}
	buf = appendProtoTag(buf, fieldNum, protoWireFixed64)
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], val)
	return append(buf, b[:]...)
}

func appendProtoDoubleField(buf []byte, fieldNum int, val float64) []byte {
	buf = appendProtoTag(buf, fieldNum, protoWireFixed64)
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], math.Float64bits(val))
	return append(buf, b[:]...)
}

func appendProtoBytesField(buf []byte, fieldNum int, data []byte) []byte {
	if len(data) == 0 {
		return buf
	}
	buf = appendProtoTag(buf, fieldNum, protoWireBytes)
	buf = binary.AppendUvarint(buf, uint64(len(data)))
	return append(buf, data...)
}

func appendProtoStringField(buf []byte, fieldNum int, s string) []byte {
	if s == "" {
		return buf
	}
	return appendProtoBytesField(buf, fieldNum, []byte(s))
}

type protoField struct {
	fieldNum int
	wireType int
	varint   uint64
	fixed64  uint64
	bytesVal []byte
}

func parseProtoFields(data []byte) ([]protoField, error) {
	var out []protoField
	offset := 0
	for offset < len(data) {
		tag, n := binary.Uvarint(data[offset:])
		if n <= 0 {
			return nil, ErrInvalidOTLPWire
		}
		offset += n
		fieldNum := int(tag >> 3)
		wireType := int(tag & 0x7)
		if fieldNum <= 0 {
			return nil, ErrInvalidOTLPWire
		}
		pf := protoField{fieldNum: fieldNum, wireType: wireType}
		switch wireType {
		case protoWireVarint:
			v, vn := binary.Uvarint(data[offset:])
			if vn <= 0 {
				return nil, ErrInvalidOTLPWire
			}
			offset += vn
			pf.varint = v
		case protoWireFixed64:
			if offset+8 > len(data) {
				return nil, ErrInvalidOTLPWire
			}
			pf.fixed64 = binary.LittleEndian.Uint64(data[offset : offset+8])
			offset += 8
		case protoWireBytes:
			l, ln := binary.Uvarint(data[offset:])
			if ln <= 0 || int(l) < 0 || offset+ln+int(l) > len(data) {
				return nil, ErrInvalidOTLPWire
			}
			offset += ln
			pf.bytesVal = data[offset : offset+int(l)]
			offset += int(l)
		case protoWireFixed32:
			if offset+4 > len(data) {
				return nil, ErrInvalidOTLPWire
			}
			offset += 4
		default:
			return nil, ErrInvalidOTLPWire
		}
		out = append(out, pf)
	}
	return out, nil
}

// encodeOTLPKeyValueProto encodes an OpenTelemetry common.v1.KeyValue message:
// field 1: string key, field 2: AnyValue (1=string_value, 2=bool_value, 3=int_value, 4=double_value).
func encodeOTLPKeyValueProto(k string, v any) []byte {
	var anyBuf []byte
	switch tv := v.(type) {
	case string:
		anyBuf = appendProtoStringField(anyBuf, 1, tv)
	case bool:
		var b uint64
		if tv {
			b = 1
		}
		anyBuf = appendProtoTag(anyBuf, 2, protoWireVarint)
		anyBuf = binary.AppendUvarint(anyBuf, b)
	case int:
		anyBuf = appendProtoTag(anyBuf, 3, protoWireVarint)
		anyBuf = binary.AppendUvarint(anyBuf, uint64(int64(tv)))
	case int64:
		anyBuf = appendProtoTag(anyBuf, 3, protoWireVarint)
		anyBuf = binary.AppendUvarint(anyBuf, uint64(tv))
	case uint64:
		anyBuf = appendProtoTag(anyBuf, 3, protoWireVarint)
		anyBuf = binary.AppendUvarint(anyBuf, tv)
	case float64:
		anyBuf = appendProtoDoubleField(anyBuf, 4, tv)
	default:
		anyBuf = appendProtoStringField(anyBuf, 1, fmt.Sprint(tv))
	}
	var kvBuf []byte
	kvBuf = appendProtoStringField(kvBuf, 1, k)
	kvBuf = appendProtoBytesField(kvBuf, 2, anyBuf)
	return kvBuf
}

func decodeOTLPKeyValueProto(raw []byte) (string, any, error) {
	fields, err := parseProtoFields(raw)
	if err != nil {
		return "", nil, err
	}
	var key string
	var val any = ""
	for _, f := range fields {
		switch f.fieldNum {
		case 1:
			key = string(f.bytesVal)
		case 2:
			anyFields, err := parseProtoFields(f.bytesVal)
			if err != nil {
				return "", nil, err
			}
			for _, af := range anyFields {
				switch af.fieldNum {
				case 1:
					val = string(af.bytesVal)
				case 2:
					val = af.varint != 0
				case 3:
					val = int64(af.varint)
				case 4:
					val = math.Float64frombits(af.fixed64)
				}
			}
		}
	}
	return key, val, nil
}

// =============================================================================
// 2. OTLP Traces Binary Protobuf & JSON Codec (ExportTraceServiceRequest)
// =============================================================================

func hexToBytesPadded(hexStr string, size int) []byte {
	clean := strings.TrimSpace(hexStr)
	decoded, err := hex.DecodeString(clean)
	if err != nil || len(decoded) == 0 {
		out := make([]byte, size)
		copy(out, []byte(clean))
		return out
	}
	if len(decoded) == size {
		return decoded
	}
	out := make([]byte, size)
	if len(decoded) > size {
		copy(out, decoded[:size])
	} else {
		copy(out[size-len(decoded):], decoded)
	}
	return out
}

// MarshalOTLPTracesProtobuf encodes a slice of SpanData into standard OpenTelemetry
// ExportTraceServiceRequest binary Protobuf wire format (`resource_spans` field 1).
func MarshalOTLPTracesProtobuf(spans []SpanData) ([]byte, error) {
	type groupKey struct {
		Service string
		Node    string
	}
	grouped := make(map[groupKey][]SpanData)
	var order []groupKey
	for _, sp := range spans {
		gk := groupKey{Service: sp.ServiceName, Node: sp.NodeID}
		if _, ok := grouped[gk]; !ok {
			order = append(order, gk)
		}
		grouped[gk] = append(grouped[gk], sp)
	}

	var rootBuf []byte
	for _, gk := range order {
		// Resource (field 1 of ResourceSpans): attributes field 1
		var resBuf []byte
		resBuf = appendProtoBytesField(resBuf, 1, encodeOTLPKeyValueProto("service.name", gk.Service))
		resBuf = appendProtoBytesField(resBuf, 1, encodeOTLPKeyValueProto("service.instance.id", gk.Node))

		// ScopeSpans (field 2 of ResourceSpans): scope (field 1), spans (field 2)
		var scopeBuf []byte
		scopeBuf = appendProtoStringField(scopeBuf, 1, "github.com/ericsonweah/rawgo/primitives/telemetry")
		scopeBuf = appendProtoStringField(scopeBuf, 2, "v0.1.0")

		var scopeSpansBuf []byte
		scopeSpansBuf = appendProtoBytesField(scopeSpansBuf, 1, scopeBuf)

		for _, sp := range grouped[gk] {
			var spanBuf []byte
			// OTLP Span fields:
			// 1: trace_id (16 bytes), 2: span_id (8 bytes), 3: trace_state, 4: parent_span_id (8 bytes)
			// 5: name, 6: kind (varint), 7: start_time_unix_nano (fixed64), 8: end_time_unix_nano (fixed64)
			// 9: attributes (repeated KeyValue), 11: events (repeated Event), 15: status (Status)
			spanBuf = appendProtoBytesField(spanBuf, 1, hexToBytesPadded(sp.TraceID, 16))
			spanBuf = appendProtoBytesField(spanBuf, 2, hexToBytesPadded(sp.SpanID, 8))
			spanBuf = appendProtoStringField(spanBuf, 3, sp.TraceState)
			if strings.TrimSpace(sp.ParentSpanID) != "" {
				spanBuf = appendProtoBytesField(spanBuf, 4, hexToBytesPadded(sp.ParentSpanID, 8))
			}
			spanBuf = appendProtoStringField(spanBuf, 5, sp.Name)
			spanBuf = appendProtoVarintField(spanBuf, 6, uint64(sp.Kind.otlpEnum()))
			startNano := sp.StartUnixNano
			if startNano <= 0 && !sp.StartTime.IsZero() {
				startNano = sp.StartTime.UnixNano()
			}
			endNano := sp.EndUnixNano
			if endNano <= 0 && !sp.EndTime.IsZero() {
				endNano = sp.EndTime.UnixNano()
			}
			spanBuf = appendProtoFixed64Field(spanBuf, 7, uint64(startNano))
			spanBuf = appendProtoFixed64Field(spanBuf, 8, uint64(endNano))

			attrs := make(map[string]any, len(sp.Attributes)+3)
			for k, v := range sp.Attributes {
				attrs[k] = v
			}
			if sp.Transport != "" {
				attrs["network.transport"] = sp.Transport
			}
			if sp.Operation != "" {
				attrs["rawgo.operation"] = sp.Operation
			}
			if sp.ParentNodeID != "" {
				attrs["rawgo.parent_node_id"] = sp.ParentNodeID
			}
			attrKeys := make([]string, 0, len(attrs))
			for k := range attrs {
				attrKeys = append(attrKeys, k)
			}
			sort.Strings(attrKeys)
			for _, k := range attrKeys {
				spanBuf = appendProtoBytesField(spanBuf, 9, encodeOTLPKeyValueProto(k, attrs[k]))
			}

			for _, ev := range sp.Events {
				var evBuf []byte
				evBuf = appendProtoFixed64Field(evBuf, 1, uint64(ev.TimeUnixNano))
				evBuf = appendProtoStringField(evBuf, 2, ev.Name)
				for k, v := range ev.Attributes {
					evBuf = appendProtoBytesField(evBuf, 3, encodeOTLPKeyValueProto(k, v))
				}
				spanBuf = appendProtoBytesField(spanBuf, 11, evBuf)
			}

			var statusBuf []byte
			statusBuf = appendProtoStringField(statusBuf, 2, sp.StatusMessage)
			statusBuf = appendProtoVarintField(statusBuf, 3, uint64(sp.Status.otlpEnum()))
			spanBuf = appendProtoBytesField(spanBuf, 15, statusBuf)

			scopeSpansBuf = appendProtoBytesField(scopeSpansBuf, 2, spanBuf)
		}

		var rsBuf []byte
		rsBuf = appendProtoBytesField(rsBuf, 1, resBuf)
		rsBuf = appendProtoBytesField(rsBuf, 2, scopeSpansBuf)
		rootBuf = appendProtoBytesField(rootBuf, 1, rsBuf)
	}
	return rootBuf, nil
}

// UnmarshalOTLPTracesProtobuf decodes an OpenTelemetry ExportTraceServiceRequest binary Protobuf payload into SpanData records.
func UnmarshalOTLPTracesProtobuf(raw []byte) ([]SpanData, error) {
	raw = maybeGunzip(raw)
	rootFields, err := parseProtoFields(raw)
	if err != nil {
		return nil, err
	}
	var out []SpanData
	for _, rf := range rootFields {
		if rf.fieldNum != 1 || rf.wireType != protoWireBytes {
			continue
		}
		rsFields, err := parseProtoFields(rf.bytesVal)
		if err != nil {
			return nil, err
		}
		serviceName := "unknown-service"
		nodeID := "node-local"
		for _, rsf := range rsFields {
			if rsf.fieldNum == 1 && rsf.wireType == protoWireBytes {
				resFields, err := parseProtoFields(rsf.bytesVal)
				if err != nil {
					return nil, err
				}
				for _, attrF := range resFields {
					if attrF.fieldNum == 1 && attrF.wireType == protoWireBytes {
						k, v, err := decodeOTLPKeyValueProto(attrF.bytesVal)
						if err == nil {
							switch k {
							case "service.name":
								serviceName = fmt.Sprint(v)
							case "service.instance.id", "rawgo.node.id":
								nodeID = fmt.Sprint(v)
							}
						}
					}
				}
			}
		}
		for _, rsf := range rsFields {
			if rsf.fieldNum != 2 || rsf.wireType != protoWireBytes {
				continue
			}
			ssFields, err := parseProtoFields(rsf.bytesVal)
			if err != nil {
				return nil, err
			}
			for _, ssf := range ssFields {
				if ssf.fieldNum != 2 || ssf.wireType != protoWireBytes {
					continue
				}
				sp, err := decodeOTLPSpanProto(ssf.bytesVal, serviceName, nodeID)
				if err != nil {
					return nil, err
				}
				out = append(out, sp)
			}
		}
	}
	return out, nil
}

func decodeOTLPSpanProto(raw []byte, serviceName, nodeID string) (SpanData, error) {
	fields, err := parseProtoFields(raw)
	if err != nil {
		return SpanData{}, err
	}
	sp := SpanData{
		ServiceName: serviceName,
		NodeID:      nodeID,
		TraceFlags:  "01",
		Kind:        SpanKindInternal,
		Status:      StatusUnset,
		Attributes:  make(map[string]any),
	}
	for _, f := range fields {
		switch f.fieldNum {
		case 1:
			sp.TraceID = hex.EncodeToString(f.bytesVal)
		case 2:
			sp.SpanID = hex.EncodeToString(f.bytesVal)
		case 3:
			sp.TraceState = string(f.bytesVal)
		case 4:
			sp.ParentSpanID = hex.EncodeToString(f.bytesVal)
		case 5:
			sp.Name = string(f.bytesVal)
		case 6:
			sp.Kind = spanKindFromOTLPEnum(int(f.varint))
		case 7:
			sp.StartUnixNano = int64(f.fixed64)
			sp.StartTime = time.Unix(0, sp.StartUnixNano).UTC()
		case 8:
			sp.EndUnixNano = int64(f.fixed64)
			sp.EndTime = time.Unix(0, sp.EndUnixNano).UTC()
		case 9:
			k, v, err := decodeOTLPKeyValueProto(f.bytesVal)
			if err == nil && k != "" {
				switch k {
				case "network.transport":
					sp.Transport = fmt.Sprint(v)
				case "rawgo.operation":
					sp.Operation = fmt.Sprint(v)
				case "rawgo.parent_node_id":
					sp.ParentNodeID = fmt.Sprint(v)
				}
				sp.Attributes[k] = v
			}
		case 11:
			evFields, err := parseProtoFields(f.bytesVal)
			if err == nil {
				ev := SpanEvent{Attributes: make(map[string]any)}
				for _, ef := range evFields {
					switch ef.fieldNum {
					case 1:
						ev.TimeUnixNano = int64(ef.fixed64)
						ev.Timestamp = time.Unix(0, ev.TimeUnixNano).UTC()
					case 2:
						ev.Name = string(ef.bytesVal)
					case 3:
						k, v, err := decodeOTLPKeyValueProto(ef.bytesVal)
						if err == nil && k != "" {
							ev.Attributes[k] = v
						}
					}
				}
				sp.Events = append(sp.Events, ev)
			}
		case 15:
			stFields, err := parseProtoFields(f.bytesVal)
			if err == nil {
				for _, sf := range stFields {
					switch sf.fieldNum {
					case 2:
						sp.StatusMessage = string(sf.bytesVal)
					case 3:
						sp.Status = statusFromOTLPEnum(int(sf.varint))
					}
				}
			}
		}
	}
	if sp.EndUnixNano >= sp.StartUnixNano && sp.StartUnixNano > 0 {
		sp.DurationNano = sp.EndUnixNano - sp.StartUnixNano
		sp.DurationMs = float64(sp.DurationNano) / 1e6
	}
	return sp, nil
}

// UnmarshalOTLPTracesJSON decodes an OpenTelemetry OTLP/JSON `resourceSpans` payload into SpanData records.
func UnmarshalOTLPTracesJSON(raw []byte) ([]SpanData, error) {
	raw = maybeGunzip(raw)
	var payload struct {
		ResourceSpans []struct {
			Resource struct {
				Attributes []otlpKeyValue `json:"attributes"`
			} `json:"resource"`
			ScopeSpans []struct {
				Spans []struct {
					TraceID           string         `json:"traceId"`
					SpanID            string         `json:"spanId"`
					ParentSpanID      string         `json:"parentSpanId"`
					TraceState        string         `json:"traceState"`
					Name              string         `json:"name"`
					Kind              int            `json:"kind"`
					StartTimeUnixNano string         `json:"startTimeUnixNano"`
					EndTimeUnixNano   string         `json:"endTimeUnixNano"`
					Attributes        []otlpKeyValue `json:"attributes"`
					Status            struct {
						Code    int    `json:"code"`
						Message string `json:"message"`
					} `json:"status"`
				} `json:"spans"`
			} `json:"scopeSpans"`
		} `json:"resourceSpans"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	var out []SpanData
	for _, rs := range payload.ResourceSpans {
		serviceName := "unknown-service"
		nodeID := "node-local"
		for _, kv := range rs.Resource.Attributes {
			if s, ok := kv.Value["stringValue"].(string); ok {
				switch kv.Key {
				case "service.name":
					serviceName = s
				case "service.instance.id", "rawgo.node.id":
					nodeID = s
				}
			}
		}
		for _, ss := range rs.ScopeSpans {
			for _, item := range ss.Spans {
				startNano, _ := strconv.ParseInt(item.StartTimeUnixNano, 10, 64)
				endNano, _ := strconv.ParseInt(item.EndTimeUnixNano, 10, 64)
				attrs := fromOTLPAttributes(item.Attributes)
				transport, _ := attrs["network.transport"].(string)
				op, _ := attrs["rawgo.operation"].(string)
				sp := SpanData{
					TraceID:       item.TraceID,
					SpanID:        item.SpanID,
					ParentSpanID:  item.ParentSpanID,
					TraceState:    item.TraceState,
					TraceFlags:    "01",
					Name:          item.Name,
					Kind:          spanKindFromOTLPEnum(item.Kind),
					ServiceName:   serviceName,
					NodeID:        nodeID,
					Transport:     transport,
					Operation:     op,
					StartUnixNano: startNano,
					EndUnixNano:   endNano,
					StartTime:     time.Unix(0, startNano).UTC(),
					EndTime:       time.Unix(0, endNano).UTC(),
					DurationNano:  max(0, endNano-startNano),
					DurationMs:    float64(max(0, endNano-startNano)) / 1e6,
					Status:        statusFromOTLPEnum(item.Status.Code),
					StatusMessage: item.Status.Message,
					Attributes:    attrs,
				}
				out = append(out, sp)
			}
		}
	}
	return out, nil
}

// ExportOTLPProtobuf exports either a single trace or all stored spans in OTLP binary Protobuf format.
func (t *Tracer) ExportOTLPProtobuf(traceIDFilter string) ([]byte, error) {
	var spans []SpanData
	if strings.TrimSpace(traceIDFilter) != "" {
		spans = t.TraceSpans(traceIDFilter)
	} else {
		spans = t.AllSpans()
	}
	return MarshalOTLPTracesProtobuf(spans)
}

// IngestOTLPTraces decodes OTLP binary Protobuf or OTLP JSON trace payloads and ingests all spans into the Tracer.
func (t *Tracer) IngestOTLPTraces(raw []byte, contentType string) (int, error) {
	raw = maybeGunzip(raw)
	trimmed := bytes.TrimSpace(raw)
	var spans []SpanData
	var err error
	if strings.Contains(strings.ToLower(contentType), "json") || (len(trimmed) > 0 && trimmed[0] == '{') {
		spans, err = UnmarshalOTLPTracesJSON(raw)
	} else {
		spans, err = UnmarshalOTLPTracesProtobuf(raw)
	}
	if err != nil {
		return 0, err
	}
	for _, sp := range spans {
		t.IngestRemoteSpan(sp)
	}
	return len(spans), nil
}

// =============================================================================
// 3. OTLP Metrics & Logs Binary Protobuf + JSON Codec
// =============================================================================

// OTLPMetricPoint represents an OpenTelemetry gauge, sum, or histogram data point.
type OTLPMetricPoint struct {
	Name         string         `json:"name"`
	Description  string         `json:"description,omitempty"`
	Unit         string         `json:"unit,omitempty"`
	Kind         string         `json:"kind"` // "gauge", "sum", "histogram"
	Value        float64        `json:"value"`
	Count        uint64         `json:"count,omitempty"`
	TimeUnixNano int64          `json:"time_unix_nano"`
	ServiceName  string         `json:"service_name,omitempty"`
	NodeID       string         `json:"node_id,omitempty"`
	TraceID      string         `json:"trace_id,omitempty"`
	SpanID       string         `json:"span_id,omitempty"`
	Attributes   map[string]any `json:"attributes,omitempty"`
}

// OTLPLogRecord represents an OpenTelemetry structured log record correlated with W3C TraceID/SpanID.
type OTLPLogRecord struct {
	TimeUnixNano   int64          `json:"time_unix_nano"`
	SeverityNumber int            `json:"severity_number"`
	SeverityText   string         `json:"severity_text"`
	Body           string         `json:"body"`
	TraceID        string         `json:"trace_id,omitempty"`
	SpanID         string         `json:"span_id,omitempty"`
	ServiceName    string         `json:"service_name,omitempty"`
	NodeID         string         `json:"node_id,omitempty"`
	Attributes     map[string]any `json:"attributes,omitempty"`
}

// MarshalOTLPMetricsProtobuf encodes OTLPMetricPoints into binary Protobuf wire format.
func MarshalOTLPMetricsProtobuf(points []OTLPMetricPoint) ([]byte, error) {
	var root []byte
	for _, pt := range points {
		var mBuf []byte
		mBuf = appendProtoStringField(mBuf, 1, pt.Name)
		mBuf = appendProtoStringField(mBuf, 2, pt.Description)
		mBuf = appendProtoStringField(mBuf, 3, pt.Unit)
		mBuf = appendProtoStringField(mBuf, 4, pt.Kind)
		mBuf = appendProtoDoubleField(mBuf, 5, pt.Value)
		mBuf = appendProtoVarintField(mBuf, 6, pt.Count)
		tNano := pt.TimeUnixNano
		if tNano <= 0 {
			tNano = time.Now().UnixNano()
		}
		mBuf = appendProtoFixed64Field(mBuf, 7, uint64(tNano))
		mBuf = appendProtoStringField(mBuf, 8, pt.ServiceName)
		mBuf = appendProtoStringField(mBuf, 9, pt.NodeID)
		mBuf = appendProtoStringField(mBuf, 10, pt.TraceID)
		mBuf = appendProtoStringField(mBuf, 11, pt.SpanID)
		for k, v := range pt.Attributes {
			mBuf = appendProtoBytesField(mBuf, 12, encodeOTLPKeyValueProto(k, v))
		}
		root = appendProtoBytesField(root, 1, mBuf)
	}
	return root, nil
}

// UnmarshalOTLPMetricsProtobuf decodes binary Protobuf OTLPMetricPoints.
func UnmarshalOTLPMetricsProtobuf(raw []byte) ([]OTLPMetricPoint, error) {
	raw = maybeGunzip(raw)
	fields, err := parseProtoFields(raw)
	if err != nil {
		return nil, err
	}
	var out []OTLPMetricPoint
	for _, rf := range fields {
		if rf.fieldNum != 1 || rf.wireType != protoWireBytes {
			continue
		}
		mFields, err := parseProtoFields(rf.bytesVal)
		if err != nil {
			return nil, err
		}
		pt := OTLPMetricPoint{Kind: "gauge", Attributes: make(map[string]any)}
		for _, mf := range mFields {
			switch mf.fieldNum {
			case 1:
				pt.Name = string(mf.bytesVal)
			case 2:
				pt.Description = string(mf.bytesVal)
			case 3:
				pt.Unit = string(mf.bytesVal)
			case 4:
				pt.Kind = string(mf.bytesVal)
			case 5:
				pt.Value = math.Float64frombits(mf.fixed64)
			case 6:
				pt.Count = mf.varint
			case 7:
				pt.TimeUnixNano = int64(mf.fixed64)
			case 8:
				pt.ServiceName = string(mf.bytesVal)
			case 9:
				pt.NodeID = string(mf.bytesVal)
			case 10:
				pt.TraceID = string(mf.bytesVal)
			case 11:
				pt.SpanID = string(mf.bytesVal)
			case 12:
				k, v, err := decodeOTLPKeyValueProto(mf.bytesVal)
				if err == nil && k != "" {
					pt.Attributes[k] = v
				}
			}
		}
		out = append(out, pt)
	}
	return out, nil
}

// MarshalOTLPLogsProtobuf encodes OTLPLogRecords into binary Protobuf wire format.
func MarshalOTLPLogsProtobuf(logs []OTLPLogRecord) ([]byte, error) {
	var root []byte
	for _, lg := range logs {
		var lBuf []byte
		tNano := lg.TimeUnixNano
		if tNano <= 0 {
			tNano = time.Now().UnixNano()
		}
		lBuf = appendProtoFixed64Field(lBuf, 1, uint64(tNano))
		lBuf = appendProtoVarintField(lBuf, 2, uint64(lg.SeverityNumber))
		lBuf = appendProtoStringField(lBuf, 3, lg.SeverityText)
		lBuf = appendProtoStringField(lBuf, 4, lg.Body)
		lBuf = appendProtoStringField(lBuf, 5, lg.TraceID)
		lBuf = appendProtoStringField(lBuf, 6, lg.SpanID)
		lBuf = appendProtoStringField(lBuf, 7, lg.ServiceName)
		lBuf = appendProtoStringField(lBuf, 8, lg.NodeID)
		for k, v := range lg.Attributes {
			lBuf = appendProtoBytesField(lBuf, 9, encodeOTLPKeyValueProto(k, v))
		}
		root = appendProtoBytesField(root, 1, lBuf)
	}
	return root, nil
}

// UnmarshalOTLPLogsProtobuf decodes binary Protobuf OTLPLogRecords.
func UnmarshalOTLPLogsProtobuf(raw []byte) ([]OTLPLogRecord, error) {
	raw = maybeGunzip(raw)
	fields, err := parseProtoFields(raw)
	if err != nil {
		return nil, err
	}
	var out []OTLPLogRecord
	for _, rf := range fields {
		if rf.fieldNum != 1 || rf.wireType != protoWireBytes {
			continue
		}
		lFields, err := parseProtoFields(rf.bytesVal)
		if err != nil {
			return nil, err
		}
		lg := OTLPLogRecord{Attributes: make(map[string]any)}
		for _, lf := range lFields {
			switch lf.fieldNum {
			case 1:
				lg.TimeUnixNano = int64(lf.fixed64)
			case 2:
				lg.SeverityNumber = int(lf.varint)
			case 3:
				lg.SeverityText = string(lf.bytesVal)
			case 4:
				lg.Body = string(lf.bytesVal)
			case 5:
				lg.TraceID = string(lf.bytesVal)
			case 6:
				lg.SpanID = string(lf.bytesVal)
			case 7:
				lg.ServiceName = string(lf.bytesVal)
			case 8:
				lg.NodeID = string(lf.bytesVal)
			case 9:
				k, v, err := decodeOTLPKeyValueProto(lf.bytesVal)
				if err == nil && k != "" {
					lg.Attributes[k] = v
				}
			}
		}
		out = append(out, lg)
	}
	return out, nil
}

// =============================================================================
// 4. Continuous Profiler & Goroutine/Heap/CPU Pprof Diffing Flamegraphs
// =============================================================================

// ProfileType identifies the runtime resource dimension of a profile snapshot.
type ProfileType string

const (
	ProfileGoroutine ProfileType = "goroutine"
	ProfileHeap      ProfileType = "heap"
	ProfileCPU       ProfileType = "cpu"
)

// ProfileSnapshot captures folded call stacks and runtime memory/goroutine telemetry at a point in time.
type ProfileSnapshot struct {
	ID             string           `json:"id"`
	Type           ProfileType      `json:"type"`
	CapturedAt     time.Time        `json:"captured_at"`
	Goroutines     int              `json:"goroutines"`
	HeapAllocBytes uint64           `json:"heap_alloc_bytes"`
	HeapObjects    uint64           `json:"heap_objects"`
	StackSamples   map[string]int64 `json:"stack_samples"` // "frameA;frameB;frameC" -> value
	TotalValue     int64            `json:"total_value"`
}

// StackDeltaEntry reports a single folded stack's change between baseline and current profiles.
type StackDeltaEntry struct {
	Stack         string  `json:"stack"`
	BaselineValue int64   `json:"baseline_value"`
	CurrentValue  int64   `json:"current_value"`
	Delta         int64   `json:"delta"`
	DeltaPct      float64 `json:"delta_pct"`
}

// DiffFrameNode is a node in a differential flamegraph tree.
type DiffFrameNode struct {
	Name          string           `json:"name"`
	FullStack     string           `json:"full_stack"`
	Depth         int              `json:"depth"`
	BaselineValue int64            `json:"baseline_value"`
	CurrentValue  int64            `json:"current_value"`
	Delta         int64            `json:"delta"`
	DeltaPct      float64          `json:"delta_pct"`
	Children      []*DiffFrameNode `json:"children,omitempty"`
}

// ProfileDiff summarizes the regressions (`Delta > 0`) and reductions (`Delta < 0`) between two ProfileSnapshots.
type ProfileDiff struct {
	BaselineID      string            `json:"baseline_id"`
	CurrentID       string            `json:"current_id"`
	Type            ProfileType       `json:"type"`
	BaselineTotal   int64             `json:"baseline_total"`
	CurrentTotal    int64             `json:"current_total"`
	TotalDelta      int64             `json:"total_delta"`
	RegressedStacks []StackDeltaEntry `json:"regressed_stacks"`
	ImprovedStacks  []StackDeltaEntry `json:"improved_stacks"`
	Root            *DiffFrameNode    `json:"root"`
}

// ContinuousProfiler captures runtime goroutine/heap/CPU snapshots and computes differential flamegraphs.
type ContinuousProfiler struct {
	mu           sync.RWMutex
	seq          atomic.Uint64
	maxSnapshots int
	snapshots    map[string]ProfileSnapshot
	order        []string
}

// NewContinuousProfiler creates a ContinuousProfiler retaining up to maxSnapshots profiles.
func NewContinuousProfiler(maxSnapshots int) *ContinuousProfiler {
	if maxSnapshots <= 0 {
		maxSnapshots = 128
	}
	return &ContinuousProfiler{
		maxSnapshots: maxSnapshots,
		snapshots:    make(map[string]ProfileSnapshot),
	}
}

// CaptureSnapshot samples the live Go runtime (goroutine callstacks + runtime.MemStats) and merges any extraSamples.
func (cp *ContinuousProfiler) CaptureSnapshot(ptype ProfileType, extraSamples map[string]int64) ProfileSnapshot {
	if ptype == "" {
		ptype = ProfileCPU
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	numG := runtime.NumGoroutine()

	samples := make(map[string]int64)
	// Parse live runtime.Stack into folded stacks
	buf := make([]byte, 64<<10)
	n := runtime.Stack(buf, true)
	for _, folded := range parseRuntimeStacksToFolded(string(buf[:n])) {
		switch ptype {
		case ProfileHeap:
			samples[folded] += int64(max(1, ms.HeapAlloc/uint64(max(1, numG))))
		default:
			samples[folded] += 1
		}
	}
	for k, v := range extraSamples {
		if strings.TrimSpace(k) != "" && v > 0 {
			samples[strings.TrimSpace(k)] += v
		}
	}

	var total int64
	for _, v := range samples {
		total += v
	}

	id := fmt.Sprintf("prof-%s-%d", ptype, cp.seq.Add(1))
	snap := ProfileSnapshot{
		ID:             id,
		Type:           ptype,
		CapturedAt:     time.Now().UTC(),
		Goroutines:     numG,
		HeapAllocBytes: ms.HeapAlloc,
		HeapObjects:    ms.HeapObjects,
		StackSamples:   samples,
		TotalValue:     total,
	}

	cp.mu.Lock()
	cp.snapshots[id] = snap
	cp.order = append(cp.order, id)
	for len(cp.order) > cp.maxSnapshots {
		evict := cp.order[0]
		cp.order = cp.order[1:]
		delete(cp.snapshots, evict)
	}
	cp.mu.Unlock()
	return snap
}

// Snapshots returns all retained ProfileSnapshots in chronological order.
func (cp *ContinuousProfiler) Snapshots() []ProfileSnapshot {
	cp.mu.RLock()
	defer cp.mu.RUnlock()
	out := make([]ProfileSnapshot, 0, len(cp.order))
	for _, id := range cp.order {
		if s, ok := cp.snapshots[id]; ok {
			out = append(out, s)
		}
	}
	return out
}

// DiffSnapshots computes a ProfileDiff between baselineID and currentID.
func (cp *ContinuousProfiler) DiffSnapshots(baselineID, currentID string) (ProfileDiff, error) {
	cp.mu.RLock()
	base, ok1 := cp.snapshots[strings.TrimSpace(baselineID)]
	curr, ok2 := cp.snapshots[strings.TrimSpace(currentID)]
	cp.mu.RUnlock()
	if !ok1 || !ok2 {
		return ProfileDiff{}, ErrProfileNotFound
	}
	return ComputeProfileDiff(base, curr), nil
}

// ComputeProfileDiff computes a differential flamegraph tree and top regressed/improved stacks between two ProfileSnapshots.
func ComputeProfileDiff(base, curr ProfileSnapshot) ProfileDiff {
	allStacks := make(map[string]struct{}, len(base.StackSamples)+len(curr.StackSamples))
	for k := range base.StackSamples {
		allStacks[k] = struct{}{}
	}
	for k := range curr.StackSamples {
		allStacks[k] = struct{}{}
	}

	root := &DiffFrameNode{
		Name:      "root",
		FullStack: "root",
		Depth:     0,
	}
	var regressed, improved []StackDeltaEntry

	for stack := range allStacks {
		bv := base.StackSamples[stack]
		cv := curr.StackSamples[stack]
		delta := cv - bv
		pct := 0.0
		if bv > 0 {
			pct = math.Round((float64(delta)/float64(bv))*10000) / 100
		} else if cv > 0 {
			pct = 100.0
		}
		entry := StackDeltaEntry{
			Stack:         stack,
			BaselineValue: bv,
			CurrentValue:  cv,
			Delta:         delta,
			DeltaPct:      pct,
		}
		if delta > 0 {
			regressed = append(regressed, entry)
		} else if delta < 0 {
			improved = append(improved, entry)
		}

		root.BaselineValue += bv
		root.CurrentValue += cv
		root.Delta += delta

		parts := strings.Split(stack, ";")
		node := root
		var pathBuilder strings.Builder
		for depth, frame := range parts {
			frame = strings.TrimSpace(frame)
			if frame == "" {
				continue
			}
			if pathBuilder.Len() > 0 {
				pathBuilder.WriteByte(';')
			}
			pathBuilder.WriteString(frame)
			var child *DiffFrameNode
			for _, ch := range node.Children {
				if ch.Name == frame {
					child = ch
					break
				}
			}
			if child == nil {
				child = &DiffFrameNode{
					Name:      frame,
					FullStack: pathBuilder.String(),
					Depth:     depth + 1,
				}
				node.Children = append(node.Children, child)
			}
			child.BaselineValue += bv
			child.CurrentValue += cv
			child.Delta += delta
			if child.BaselineValue > 0 {
				child.DeltaPct = math.Round((float64(child.Delta)/float64(child.BaselineValue))*10000) / 100
			} else if child.CurrentValue > 0 {
				child.DeltaPct = 100.0
			}
			node = child
		}
	}

	sort.Slice(regressed, func(i, j int) bool {
		if regressed[i].Delta != regressed[j].Delta {
			return regressed[i].Delta > regressed[j].Delta
		}
		return regressed[i].Stack < regressed[j].Stack
	})
	sort.Slice(improved, func(i, j int) bool {
		if improved[i].Delta != improved[j].Delta {
			return improved[i].Delta < improved[j].Delta
		}
		return improved[i].Stack < improved[j].Stack
	})
	sortDiffChildren(root)

	return ProfileDiff{
		BaselineID:      base.ID,
		CurrentID:       curr.ID,
		Type:            curr.Type,
		BaselineTotal:   root.BaselineValue,
		CurrentTotal:    root.CurrentValue,
		TotalDelta:      root.Delta,
		RegressedStacks: regressed,
		ImprovedStacks:  improved,
		Root:            root,
	}
}

func sortDiffChildren(n *DiffFrameNode) {
	if n == nil {
		return
	}
	sort.Slice(n.Children, func(i, j int) bool {
		wi := max(n.Children[i].CurrentValue, n.Children[i].BaselineValue)
		wj := max(n.Children[j].CurrentValue, n.Children[j].BaselineValue)
		if wi != wj {
			return wi > wj
		}
		return n.Children[i].Name < n.Children[j].Name
	})
	for _, ch := range n.Children {
		sortDiffChildren(ch)
	}
}

// RenderDiffFlamegraphSVG renders a self-contained differential flamegraph SVG where regressions (`+delta`)
// are shaded crimson/red and reductions (`-delta`) are shaded emerald/blue.
func RenderDiffFlamegraphSVG(diff ProfileDiff, width int) string {
	if width <= 0 {
		width = 1000
	}
	maxDepth := maxDiffDepth(diff.Root)
	rowHeight := 24
	height := 64 + (maxDepth+1)*rowHeight

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" style="background:#0b0f19;font-family:ui-monospace,monospace;font-size:11px;">`, width, height, width, height))
	sb.WriteString(fmt.Sprintf(`<text x="14" y="24" fill="#f8fafc" font-size="13" font-weight="bold">Differential Flamegraph (%s: %s vs %s | delta=%+d)</text>`,
		html.EscapeString(string(diff.Type)), html.EscapeString(diff.BaselineID), html.EscapeString(diff.CurrentID), diff.TotalDelta))

	if diff.Root != nil {
		totalSpan := max(int64(1), max(diff.Root.CurrentValue, diff.Root.BaselineValue))
		renderDiffNodeSVG(&sb, diff.Root, 10, float64(width-20), 40, rowHeight, totalSpan)
	}
	sb.WriteString(`</svg>`)
	return sb.String()
}

func renderDiffNodeSVG(sb *strings.Builder, n *DiffFrameNode, x, w float64, yBase, rowH int, totalSpan int64) {
	if n == nil || w < 2 {
		return
	}
	y := yBase + n.Depth*rowH
	color := "#334155" // neutral
	if n.Delta > 0 {
		color = "#dc2626" // regression red
	} else if n.Delta < 0 {
		color = "#0284c7" // improvement blue
	}
	label := fmt.Sprintf("%s (%+d / %+.1f%%)", n.Name, n.Delta, n.DeltaPct)
	sb.WriteString(fmt.Sprintf(`<g><title>%s [base=%d curr=%d delta=%+d]</title>`,
		html.EscapeString(label), n.BaselineValue, n.CurrentValue, n.Delta))
	sb.WriteString(fmt.Sprintf(`<rect x="%.1f" y="%d" width="%.1f" height="%d" rx="3" fill="%s" stroke="#0b0f19" stroke-width="1"/>`,
		x, y, max(2.0, w-1), rowH-2, color))
	if w > 55 {
		sb.WriteString(fmt.Sprintf(`<text x="%.1f" y="%d" fill="#f8fafc">%s</text>`,
			x+5, y+15, html.EscapeString(truncateSVGLabel(label, int(w/7)))))
	}
	sb.WriteString(`</g>`)

	var childSum int64
	for _, ch := range n.Children {
		childSum += max(ch.CurrentValue, ch.BaselineValue)
	}
	if childSum <= 0 {
		return
	}
	curX := x
	for _, ch := range n.Children {
		weight := max(ch.CurrentValue, ch.BaselineValue)
		cw := w * (float64(weight) / float64(childSum))
		renderDiffNodeSVG(sb, ch, curX, cw, yBase, rowH, totalSpan)
		curX += cw
	}
}

func maxDiffDepth(n *DiffFrameNode) int {
	if n == nil {
		return 0
	}
	m := n.Depth
	for _, ch := range n.Children {
		if d := maxDiffDepth(ch); d > m {
			m = d
		}
	}
	return m
}

func truncateSVGLabel(s string, maxChars int) string {
	if maxChars <= 3 || len(s) <= maxChars {
		return s
	}
	return s[:maxChars-2] + ".."
}

func parseRuntimeStacksToFolded(raw string) []string {
	blocks := strings.Split(raw, "\n\n")
	var out []string
	for _, blk := range blocks {
		lines := strings.Split(strings.TrimSpace(blk), "\n")
		if len(lines) < 2 {
			continue
		}
		var frames []string
		for i := 1; i < len(lines); i += 2 {
			line := strings.TrimSpace(lines[i])
			if line == "" || strings.HasPrefix(line, "created by ") {
				continue
			}
			if idx := strings.LastIndexByte(line, '('); idx > 0 {
				line = line[:idx]
			}
			frames = append(frames, line)
		}
		if len(frames) > 0 {
			// Reverse so root caller is first
			for l, r := 0, len(frames)-1; l < r; l, r = l+1, r-1 {
				frames[l], frames[r] = frames[r], frames[l]
			}
			out = append(out, strings.Join(frames, ";"))
		}
	}
	return out
}

// =============================================================================
// 5. eBPF-Style Runtime Probe & Dynamic Tracepoint Engine
// =============================================================================

// ProbePoint classifies an eBPF-style runtime tracepoint hook.
type ProbePoint string

const (
	ProbeHTTPRequest    ProbePoint = "uprobe:http.request"
	ProbeSQLQuery       ProbePoint = "uprobe:db.query"
	ProbeNetSocket      ProbePoint = "tracepoint:net.socket"
	ProbeLockContention ProbePoint = "tracepoint:sync.lock_contention"
	ProbeGoroutineSched ProbePoint = "tracepoint:sched.goroutine"
	ProbeSyscallIO      ProbePoint = "tracepoint:syscall.io"
)

// ProbeSpec defines an attached runtime probe filter and sampling configuration.
type ProbeSpec struct {
	Name               string     `json:"name"`
	Point              ProbePoint `json:"point"`
	SymbolPattern      string     `json:"symbol_pattern,omitempty"`
	MinLatencyMs       float64    `json:"min_latency_ms,omitempty"`
	Enabled            bool       `json:"enabled"`
	AttachedAtUnixNano int64      `json:"attached_at_unix_nano"`
}

// ProbeEvent represents a captured eBPF-style runtime probe event correlated with W3C TraceID/SpanID.
type ProbeEvent struct {
	ID          string            `json:"id"`
	Timestamp   time.Time         `json:"timestamp"`
	Probe       string            `json:"probe"`
	Point       ProbePoint        `json:"point"`
	Symbol      string            `json:"symbol"`
	TraceID     string            `json:"trace_id,omitempty"`
	SpanID      string            `json:"span_id,omitempty"`
	GoroutineID int64             `json:"goroutine_id"`
	LatencyNano int64             `json:"latency_nano"`
	LatencyMs   float64           `json:"latency_ms"`
	Bytes       int64             `json:"bytes,omitempty"`
	Error       string            `json:"error,omitempty"`
	Attributes  map[string]string `json:"attributes,omitempty"`
}

// RuntimeProbeTracer manages dynamic eBPF-style runtime probes and a ring buffer of ProbeEvents.
type RuntimeProbeTracer struct {
	mu        sync.RWMutex
	seq       atomic.Uint64
	maxEvents int
	probes    map[string]ProbeSpec
	events    []ProbeEvent
	listeners []func(ProbeEvent)
}

// NewRuntimeProbeTracer creates a RuntimeProbeTracer with default HTTP, DB, Socket, and Lock probes enabled.
func NewRuntimeProbeTracer(maxEvents int) *RuntimeProbeTracer {
	if maxEvents <= 0 {
		maxEvents = 512
	}
	rt := &RuntimeProbeTracer{
		maxEvents: maxEvents,
		probes:    make(map[string]ProbeSpec),
	}
	now := time.Now().UnixNano()
	for _, sp := range []ProbeSpec{
		{Name: "http_entry", Point: ProbeHTTPRequest, Enabled: true, AttachedAtUnixNano: now},
		{Name: "db_query", Point: ProbeSQLQuery, Enabled: true, AttachedAtUnixNano: now},
		{Name: "net_socket", Point: ProbeNetSocket, Enabled: true, AttachedAtUnixNano: now},
		{Name: "lock_contention", Point: ProbeLockContention, Enabled: true, AttachedAtUnixNano: now},
	} {
		rt.probes[sp.Name] = sp
	}
	return rt
}

// AttachProbe registers or updates an eBPF-style runtime ProbeSpec.
func (rt *RuntimeProbeTracer) AttachProbe(spec ProbeSpec) ProbeSpec {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if strings.TrimSpace(spec.Name) == "" {
		spec.Name = string(spec.Point)
	}
	if spec.AttachedAtUnixNano <= 0 {
		spec.AttachedAtUnixNano = time.Now().UnixNano()
	}
	spec.Enabled = true
	rt.probes[spec.Name] = spec
	return spec
}

// DetachProbe disables and removes a named probe.
func (rt *RuntimeProbeTracer) DetachProbe(name string) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, ok := rt.probes[name]; !ok {
		return false
	}
	delete(rt.probes, name)
	return true
}

// ListProbes returns all attached ProbeSpecs.
func (rt *RuntimeProbeTracer) ListProbes() []ProbeSpec {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	out := make([]ProbeSpec, 0, len(rt.probes))
	for _, p := range rt.probes {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// OnProbeEvent registers a listener invoked whenever a ProbeEvent is captured.
func (rt *RuntimeProbeTracer) OnProbeEvent(fn func(ProbeEvent)) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if fn != nil {
		rt.listeners = append(rt.listeners, fn)
	}
}

// Emit records a runtime ProbeEvent if a matching probe is enabled and latency exceeds MinLatencyMs.
func (rt *RuntimeProbeTracer) Emit(ev ProbeEvent) (ProbeEvent, bool) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if ev.LatencyMs <= 0 && ev.LatencyNano > 0 {
		ev.LatencyMs = float64(ev.LatencyNano) / 1e6
	}
	if ev.LatencyNano <= 0 && ev.LatencyMs > 0 {
		ev.LatencyNano = int64(ev.LatencyMs * 1e6)
	}
	if ev.ID == "" {
		ev.ID = fmt.Sprintf("probe-%d", rt.seq.Add(1))
	}

	rt.mu.Lock()
	matched := false
	for _, p := range rt.probes {
		if !p.Enabled {
			continue
		}
		if p.Point != "" && ev.Point != "" && p.Point != ev.Point {
			continue
		}
		if p.SymbolPattern != "" && !strings.Contains(ev.Symbol, p.SymbolPattern) {
			continue
		}
		if p.MinLatencyMs > 0 && ev.LatencyMs < p.MinLatencyMs {
			continue
		}
		if ev.Probe == "" {
			ev.Probe = p.Name
		}
		matched = true
		break
	}
	if !matched {
		rt.mu.Unlock()
		return ev, false
	}
	rt.events = append(rt.events, ev)
	if len(rt.events) > rt.maxEvents {
		rt.events = rt.events[len(rt.events)-rt.maxEvents:]
	}
	listeners := append([]func(ProbeEvent){}, rt.listeners...)
	rt.mu.Unlock()

	for _, fn := range listeners {
		fn(ev)
	}
	return ev, true
}

// RecentEvents returns up to limit most recent ProbeEvents.
func (rt *RuntimeProbeTracer) RecentEvents(limit int) []ProbeEvent {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	if limit <= 0 || limit > len(rt.events) {
		limit = len(rt.events)
	}
	out := make([]ProbeEvent, limit)
	for i := 0; i < limit; i++ {
		out[i] = rt.events[len(rt.events)-1-i]
	}
	return out
}

// EventsByTraceID returns all captured ProbeEvents correlated with traceID.
func (rt *RuntimeProbeTracer) EventsByTraceID(traceID string) []ProbeEvent {
	clean := strings.TrimSpace(traceID)
	if clean == "" {
		return nil
	}
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	var out []ProbeEvent
	for _, ev := range rt.events {
		if ev.TraceID == clean {
			out = append(out, ev)
		}
	}
	return out
}

func spanKindFromOTLPEnum(v int) SpanKind {
	switch v {
	case 2:
		return SpanKindServer
	case 3:
		return SpanKindClient
	case 4:
		return SpanKindProducer
	case 5:
		return SpanKindConsumer
	default:
		return SpanKindInternal
	}
}

func statusFromOTLPEnum(v int) StatusCode {
	switch v {
	case 1:
		return StatusOK
	case 2:
		return StatusError
	default:
		return StatusUnset
	}
}

func fromOTLPAttributes(kvs []otlpKeyValue) map[string]any {
	if len(kvs) == 0 {
		return nil
	}
	out := make(map[string]any, len(kvs))
	for _, kv := range kvs {
		if s, ok := kv.Value["stringValue"]; ok {
			out[kv.Key] = s
		} else if b, ok := kv.Value["boolValue"]; ok {
			out[kv.Key] = b
		} else if iv, ok := kv.Value["intValue"]; ok {
			if n, err := strconv.ParseInt(fmt.Sprint(iv), 10, 64); err == nil {
				out[kv.Key] = n
			} else {
				out[kv.Key] = iv
			}
		} else if dv, ok := kv.Value["doubleValue"]; ok {
			out[kv.Key] = dv
		}
	}
	return out
}

func maybeGunzip(raw []byte) []byte {
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		gr, err := gzip.NewReader(bytes.NewReader(raw))
		if err == nil {
			defer gr.Close()
			if unzipped, err := io.ReadAll(gr); err == nil {
				return unzipped
			}
		}
	}
	return raw
}
