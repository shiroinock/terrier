package telemetry

import (
	"encoding/json"
	"strconv"

	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
)

// The OTLP/JSON encoding of ExportLogsServiceRequest
// (https://opentelemetry.io/docs/specs/otlp/#json-protobuf-encoding):
// lowerCamelCase field names, 64-bit integers as strings, IDs as hex.

type jsonRequest struct {
	ResourceLogs []jsonResourceLogs `json:"resourceLogs"`
}

type jsonResourceLogs struct {
	Resource  jsonResource    `json:"resource"`
	ScopeLogs []jsonScopeLogs `json:"scopeLogs"`
}

type jsonResource struct {
	Attributes []jsonKeyValue `json:"attributes"`
}

type jsonScopeLogs struct {
	Scope      jsonScope       `json:"scope"`
	LogRecords []jsonLogRecord `json:"logRecords"`
}

type jsonScope struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

type jsonLogRecord struct {
	TimeUnixNano         string         `json:"timeUnixNano"`
	ObservedTimeUnixNano string         `json:"observedTimeUnixNano"`
	SeverityNumber       int            `json:"severityNumber"`
	SeverityText         string         `json:"severityText,omitempty"`
	Body                 *jsonAnyValue  `json:"body,omitempty"`
	Attributes           []jsonKeyValue `json:"attributes,omitempty"`
	Flags                uint32         `json:"flags,omitempty"`
	TraceID              string         `json:"traceId,omitempty"`
	SpanID               string         `json:"spanId,omitempty"`
}

type jsonKeyValue struct {
	Key   string       `json:"key"`
	Value jsonAnyValue `json:"value"`
}

type jsonAnyValue struct {
	StringValue *string     `json:"stringValue,omitempty"`
	BoolValue   *bool       `json:"boolValue,omitempty"`
	IntValue    *string     `json:"intValue,omitempty"`
	DoubleValue *float64    `json:"doubleValue,omitempty"`
	ArrayValue  *jsonArray  `json:"arrayValue,omitempty"`
	KvlistValue *jsonKvlist `json:"kvlistValue,omitempty"`
	BytesValue  *[]byte     `json:"bytesValue,omitempty"` // encoded as base64 by encoding/json
}

type jsonArray struct {
	Values []jsonAnyValue `json:"values"`
}

type jsonKvlist struct {
	Values []jsonKeyValue `json:"values"`
}

func str(s string) jsonAnyValue { return jsonAnyValue{StringValue: &s} }

func convertValue(v attribute.Value) jsonAnyValue {
	switch v.Type() {
	case attribute.BOOL:
		b := v.AsBool()
		return jsonAnyValue{BoolValue: &b}
	case attribute.INT64:
		s := strconv.FormatInt(v.AsInt64(), 10)
		return jsonAnyValue{IntValue: &s}
	case attribute.FLOAT64:
		f := v.AsFloat64()
		return jsonAnyValue{DoubleValue: &f}
	case attribute.STRING:
		return str(v.AsString())
	case attribute.BYTESLICE:
		b := v.AsByteSlice()
		return jsonAnyValue{BytesValue: &b}
	case attribute.SLICE:
		out := &jsonArray{Values: []jsonAnyValue{}}
		for _, e := range v.AsSlice() {
			out.Values = append(out.Values, convertValue(e))
		}
		return jsonAnyValue{ArrayValue: out}
	case attribute.MAP:
		return jsonAnyValue{KvlistValue: &jsonKvlist{Values: convertKVs(v.AsMap())}}
	case attribute.BOOLSLICE, attribute.INT64SLICE, attribute.FLOAT64SLICE, attribute.STRINGSLICE:
		out := &jsonArray{Values: []jsonAnyValue{}}
		switch v.Type() {
		case attribute.BOOLSLICE:
			for _, e := range v.AsBoolSlice() {
				out.Values = append(out.Values, convertValue(attribute.BoolValue(e)))
			}
		case attribute.INT64SLICE:
			for _, e := range v.AsInt64Slice() {
				out.Values = append(out.Values, convertValue(attribute.Int64Value(e)))
			}
		case attribute.FLOAT64SLICE:
			for _, e := range v.AsFloat64Slice() {
				out.Values = append(out.Values, convertValue(attribute.Float64Value(e)))
			}
		default:
			for _, e := range v.AsStringSlice() {
				out.Values = append(out.Values, str(e))
			}
		}
		return jsonAnyValue{ArrayValue: out}
	}
	return jsonAnyValue{} // EMPTY: an AnyValue with no value set
}

func convertKVs(kvs []attribute.KeyValue) []jsonKeyValue {
	out := make([]jsonKeyValue, 0, len(kvs))
	for _, kv := range kvs {
		out = append(out, jsonKeyValue{Key: string(kv.Key), Value: convertValue(kv.Value)})
	}
	return out
}

func resourceAttrs(r *resource.Resource) []jsonKeyValue {
	if r == nil {
		return []jsonKeyValue{}
	}
	return convertKVs(r.Attributes())
}

// encodeRecord renders one record as a complete ExportLogsServiceRequest
// followed by a newline (one JSON object per line).
func encodeRecord(r sdklog.Record) ([]byte, error) {
	rec := jsonLogRecord{
		TimeUnixNano:         strconv.FormatInt(r.Timestamp().UnixNano(), 10),
		ObservedTimeUnixNano: strconv.FormatInt(r.ObservedTimestamp().UnixNano(), 10),
		SeverityNumber:       int(r.Severity()),
		SeverityText:         r.SeverityText(),
		Flags:                uint32(r.TraceFlags()),
	}
	if r.Timestamp().IsZero() {
		rec.TimeUnixNano = "0"
	}
	if b := r.Body(); b.Type() != attribute.EMPTY {
		bv := convertValue(b)
		rec.Body = &bv
	}
	var attrs []attribute.KeyValue
	r.WalkAttributes(func(kv attribute.KeyValue) bool { attrs = append(attrs, kv); return true })
	rec.Attributes = convertKVs(attrs)
	if r.TraceID().IsValid() {
		rec.TraceID = r.TraceID().String()
	}
	if r.SpanID().IsValid() {
		rec.SpanID = r.SpanID().String()
	}
	scope := r.InstrumentationScope()
	req := jsonRequest{ResourceLogs: []jsonResourceLogs{{
		Resource: jsonResource{Attributes: resourceAttrs(r.Resource())},
		ScopeLogs: []jsonScopeLogs{{
			Scope:      jsonScope{Name: scope.Name, Version: scope.Version},
			LogRecords: []jsonLogRecord{rec},
		}},
	}}}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
