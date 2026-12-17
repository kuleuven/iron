package msg

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"reflect"
)

var ErrUnrecognizedType = fmt.Errorf("unrecognized type")

type Protocol int

const (
	Native Protocol = iota
	XML
)

func (p Protocol) String() string {
	switch p {
	case Native:
		return "native"
	case XML:
		return "xml"
	default:
		return "unknown"
	}
}

// isXMLStruct reports whether val is a struct whose first field is an xml.Name,
// which marks a type that has an XML / native C representation.
func isXMLStruct(val reflect.Value) bool {
	return val.Kind() == reflect.Struct && val.NumField() > 0 && val.Field(0).Type() == reflect.TypeFor[xml.Name]()
}

// Marshal marshals the argument into a message.
// The Message is initialized with Bin unset.
func Marshal(obj any, protocol Protocol, msgType string) (*Message, error) {
	val := reflect.ValueOf(obj)

	// Marshal argument is allowed to be a pointer
	if val.Kind() == reflect.Pointer {
		if val.IsNil() {
			return nil, fmt.Errorf("%w: nil %T", ErrUnrecognizedType, obj)
		}

		val = val.Elem()
	}

	if val.Kind() == reflect.Slice && val.Type().Elem().Kind() == reflect.Uint8 {
		return marshalBytes(val.Bytes(), msgType)
	}

	if isXMLStruct(val) {
		if protocol == Native {
			return marshalCStruct(obj, msgType)
		}

		return marshalXML(obj, msgType)
	}

	if val.Kind() == reflect.Struct {
		return marshalJSON(obj, protocol, msgType)
	}

	if val.Kind() == reflect.Int32 {
		return marshalInt32(int32(val.Int()), msgType)
	}

	return nil, fmt.Errorf("%w: %T", ErrUnrecognizedType, obj)
}

// Unmarshal unmarshals the Message into the argument.
// This will ignore the Bin field.
func Unmarshal(msg Message, protocol Protocol, obj any) error {
	ptr := reflect.ValueOf(obj)

	// Unmarshal argument is required to be a non-nil pointer
	if ptr.Kind() != reflect.Pointer || ptr.IsNil() {
		return fmt.Errorf("%w: expected non-nil ptr, got %T", ErrUnrecognizedType, obj)
	}

	val := ptr.Elem()

	if val.Kind() == reflect.Slice && val.Type().Elem().Kind() == reflect.Uint8 {
		var result []byte

		if err := unmarshalBytes(msg, &result); err != nil {
			return err
		}

		val.SetBytes(result)

		return nil
	}

	if isXMLStruct(val) {
		if protocol == Native {
			return unmarshalCStruct(msg, obj)
		}

		return unmarshalXML(msg, obj)
	}

	if val.Kind() == reflect.Struct {
		return unmarshalJSON(msg, protocol, obj)
	}

	if val.Kind() == reflect.Int32 {
		var result int32

		if err := unmarshalInt32(msg, &result); err != nil {
			return err
		}

		val.SetInt(int64(result))

		return nil
	}

	return fmt.Errorf("%w: %T", ErrUnrecognizedType, obj)
}

var ErrUnexpectedMessage = fmt.Errorf("unexpected message type")

func Read(r io.Reader, obj any, buf []byte, protocol Protocol, expectedMsgType string) (int32, error) {
	msg := Message{
		Bin: buf,
	}

	if err := msg.Read(r); err != nil {
		return 0, err
	}

	if msg.Header.Type != expectedMsgType {
		return 0, fmt.Errorf("%w: expected %s, got %s", ErrUnexpectedMessage, expectedMsgType, msg.Header.Type)
	}

	return msg.Header.IntInfo, Unmarshal(msg, protocol, obj)
}

func ReadContext(ctx context.Context, r io.Reader, obj any, buf []byte, protocol Protocol, expectedMsgType string) (int32, error) {
	msg := Message{
		Bin: buf,
	}

	if err := msg.ReadContext(ctx, r); err != nil {
		return 0, err
	}

	if msg.Header.Type != expectedMsgType {
		return 0, fmt.Errorf("%w: expected %s, got %s", ErrUnexpectedMessage, expectedMsgType, msg.Header.Type)
	}

	return msg.Header.IntInfo, Unmarshal(msg, protocol, obj)
}

// prepareWrite marshals obj into a message carrying buf as binary payload.
// An int32 object is transported in the header's IntInfo; if it is nonzero it
// is preserved, otherwise the explicit intInfo argument is used. For all other
// objects intInfo is used as is.
func prepareWrite(obj any, buf []byte, protocol Protocol, msgType string, intInfo int32) (*Message, error) {
	msg, err := Marshal(obj, protocol, msgType)
	if err != nil {
		return nil, err
	}

	n, err := wireLen(len(buf), "binary")
	if err != nil {
		return nil, err
	}

	msg.Bin = buf
	msg.Header.BsLen = n

	if msg.Header.IntInfo == 0 {
		msg.Header.IntInfo = intInfo
	}

	return msg, nil
}

// Write marshals obj and writes it to w together with the binary payload buf.
// See prepareWrite for how intInfo is combined with an int32 obj.
func Write(w io.Writer, obj any, buf []byte, protocol Protocol, msgType string, intInfo int32) error {
	msg, err := prepareWrite(obj, buf, protocol, msgType, intInfo)
	if err != nil {
		return err
	}

	return msg.Write(w)
}

// WriteContext is like Write, but with a context.
func WriteContext(ctx context.Context, w io.Writer, obj any, buf []byte, protocol Protocol, msgType string, intInfo int32) error {
	msg, err := prepareWrite(obj, buf, protocol, msgType, intInfo)
	if err != nil {
		return err
	}

	return msg.WriteContext(ctx, w)
}
