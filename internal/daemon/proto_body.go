// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"fmt"
	"strings"

	"github.com/Work-Fort/Proto/wire"
	"github.com/danielgtaylor/huma/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// protoBody is a request body that Hive reads with a generated Proto type
// and the wire helpers (Proto service-calls.md, "Adopting a type"): an int64
// may be a JSON string or number, fields at their default may be left out,
// keys are snake_case or the field's json_name, and unknown fields are
// ignored, so a writer can add fields before Hive knows them.
//
// Embed it in a named body type so that each route has its own OpenAPI
// schema and can add constraints to it (see protoSchema):
//
//	type claimAgentBody struct {
//		protoBody[hivev1.ClaimAgentRequest, *hivev1.ClaimAgentRequest]
//	}
type protoBody[M any, PM interface {
	*M
	proto.Message
}] struct {
	// Msg is the decoded message; never nil after decoding.
	Msg PM
}

func (b *protoBody[M, PM]) UnmarshalJSON(data []byte) error {
	b.Msg = PM(new(M))
	return wire.Unmarshal(data, b.Msg)
}

// Message is the decoded message, or an empty one when there was no body.
func (b *protoBody[M, PM]) Message() PM {
	if b == nil || b.Msg == nil {
		return PM(new(M))
	}
	return b.Msg
}

// Schema describes the message as snake_case ProtoJSON.
func (protoBody[M, PM]) Schema(huma.Registry) *huma.Schema {
	return protoSchema(PM(new(M)))
}

// protoSchema is the OpenAPI schema of m's ProtoJSON form, by proto field
// name. It is deliberately lenient where the wire helpers are: integer
// fields have no JSON type (a string or a number), and other keys (the
// fields' json_name, fields Hive doesn't know yet) are allowed. Routes that
// need more (required fields, lengths) set them on the result.
func protoSchema(m proto.Message) *huma.Schema {
	return tagProto(messageSchema(m.ProtoReflect().Descriptor(), map[protoreflect.FullName]bool{}), m)
}

// protoMessageExt is the OpenAPI extension that names the Proto message of
// a body schema; TestRESTBodies_AreProtoTypes looks for it.
const protoMessageExt = "x-proto-message"

// tagProto marks s as the schema of m's ProtoJSON form. Hand-written
// schemas of bodies read and written with the wire helpers use it too.
func tagProto(s *huma.Schema, m proto.Message) *huma.Schema {
	if s.Extensions == nil {
		s.Extensions = map[string]any{}
	}
	s.Extensions[protoMessageExt] = string(m.ProtoReflect().Descriptor().FullName())
	return s
}

func messageSchema(md protoreflect.MessageDescriptor, seen map[protoreflect.FullName]bool) *huma.Schema {
	switch md.FullName() {
	case "google.protobuf.Timestamp":
		return &huma.Schema{Type: huma.TypeString, Format: "date-time"}
	case "google.protobuf.Duration":
		return &huma.Schema{Type: huma.TypeString, Description: "Duration, e.g. 1.5s"}
	case "google.protobuf.Struct":
		return &huma.Schema{Type: huma.TypeObject}
	case "google.protobuf.Value", "google.protobuf.ListValue":
		return &huma.Schema{}
	}
	s := &huma.Schema{
		Type:        huma.TypeObject,
		Description: fmt.Sprintf("%s (snake_case ProtoJSON)", md.FullName()),
	}
	if strings.HasPrefix(string(md.FullName()), "google.protobuf.") || seen[md.FullName()] {
		return s // wrappers and recursive messages: any object
	}
	seen[md.FullName()] = true
	defer delete(seen, md.FullName())
	fields := md.Fields()
	s.Properties = make(map[string]*huma.Schema, fields.Len())
	for i := range fields.Len() {
		fd := fields.Get(i)
		s.Properties[fd.TextName()] = fieldSchema(fd, seen)
	}
	return s
}

func fieldSchema(fd protoreflect.FieldDescriptor, seen map[protoreflect.FullName]bool) *huma.Schema {
	if fd.IsMap() {
		return &huma.Schema{Type: huma.TypeObject, AdditionalProperties: singularSchema(fd.MapValue(), seen)}
	}
	item := singularSchema(fd, seen)
	if fd.IsList() {
		return &huma.Schema{Type: huma.TypeArray, Items: item}
	}
	return item
}

func singularSchema(fd protoreflect.FieldDescriptor, seen map[protoreflect.FullName]bool) *huma.Schema {
	switch fd.Kind() {
	case protoreflect.StringKind:
		return &huma.Schema{Type: huma.TypeString}
	case protoreflect.BoolKind:
		return &huma.Schema{Type: huma.TypeBoolean}
	case protoreflect.BytesKind:
		return &huma.Schema{Type: huma.TypeString, Format: "byte"}
	case protoreflect.EnumKind:
		return &huma.Schema{Description: "Enum value name or number"}
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return messageSchema(fd.Message(), seen)
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return &huma.Schema{Description: "Number (a JSON number or string)"}
	default:
		return &huma.Schema{Description: "Integer (a JSON number or string)"}
	}
}

// requireProps marks props of s as required and non-empty strings.
func requireProps(s *huma.Schema, props ...string) *huma.Schema {
	one := 1
	for _, p := range props {
		s.Required = append(s.Required, p)
		if ps := s.Properties[p]; ps != nil && ps.Type == huma.TypeString {
			ps.MinLength = &one
		}
	}
	return s
}

// maxLengths sets the maximum length of string props of s.
func maxLengths(s *huma.Schema, lengths map[string]int) *huma.Schema {
	for p, n := range lengths {
		if ps := s.Properties[p]; ps != nil {
			ps.MaxLength = &n
		}
	}
	return s
}

// bodyMinimum fails with 422 when an integer body field is below lo, as
// huma's minimum would (integers have no JSON type in a protoSchema).
func bodyMinimum(field string, v, lo int64) error {
	if v >= lo {
		return nil
	}
	return bodyInvalid(field, fmt.Sprintf("expected number >= %d", lo), v)
}

// bodyRange fails with 422 when an integer body field is outside [lo, hi].
func bodyRange(field string, v, lo, hi int64) error {
	if v > hi {
		return bodyInvalid(field, fmt.Sprintf("expected number <= %d", hi), v)
	}
	return bodyMinimum(field, v, lo)
}

// bodyRequired fails with 422 for a required body field that is missing
// (or null, which ProtoJSON reads as missing).
func bodyRequired(field string) error {
	return bodyInvalid(field, "expected required property "+field+" to be present", nil)
}

func bodyInvalid(field, msg string, v any) error {
	return huma.Error422UnprocessableEntity("validation failed", &huma.ErrorDetail{
		Message: msg, Location: "body." + field, Value: v,
	})
}
