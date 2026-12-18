package msg

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

func marshalCStruct(obj any, msgType string) (*Message, error) {
	body, err := EncodeC(obj)
	if err != nil {
		return nil, err
	}

	n, err := wireLen(len(body), "message")
	if err != nil {
		return nil, err
	}

	return &Message{
		Header: Header{
			Type:       msgType,
			MessageLen: n,
		},
		Body: Body{
			Message: body,
		},
	}, nil
}

func unmarshalCStruct(msg Message, obj any) error {
	if msg.Header.MessageLen == 0 {
		// A CollectionOperationStat is a special case and allowed to be empty if the server doesn't send it
		if _, ok := obj.(*CollectionOperationStat); ok {
			return nil
		}

		return fmt.Errorf("message length is zero")
	}

	if msg.Header.ErrorLen > 0 {
		slog.Warn("error is not empty", "err", logSafe(msg.Body.Error))
	}

	return DecodeC(msg.Body.Message, obj)
}

// ErrUnknownType is returned if an unknown type must be translated
var ErrUnknownType = errors.New("unknown type")

// ErrIntRange is returned if an integer does not fit in its native wire representation.
var ErrIntRange = errors.New("integer out of range")

// ErrTrailingData is returned if a payload contains data after the decoded C struct.
var ErrTrailingData = errors.New("trailing data after C struct")

// ErrInvalidTarget is returned if a nil, non-pointer or otherwise unusable value is passed.
var ErrInvalidTarget = errors.New("invalid C struct value")

const anullstr = "%@#ANULLSTR$%"

const (
	base64tag = "base64,"
	// bintag marks a string field holding raw bytes, whose length is given by
	// the integer field named in its sizeField tag.
	bintag = "bin"
)

type encoder struct {
	buf []byte
}

// EncodeC encodes obj, which may be a pointer, in the native iRODS wire format.
func EncodeC(obj any) ([]byte, error) {
	val := reflect.ValueOf(obj)

	// Marshal argument is allowed to be a pointer
	if val.Kind() == reflect.Pointer && !val.IsNil() {
		val = val.Elem()
	}

	if !val.IsValid() || val.Kind() == reflect.Pointer || (val.Kind() == reflect.Struct && val.NumField() == 0) {
		return nil, fmt.Errorf("%w: %T", ErrInvalidTarget, obj)
	}

	e := &encoder{}

	if err := e.encode(val); err != nil {
		return nil, err
	}

	return e.buf, nil
}

func (enc *encoder) writeNull() {
	enc.buf = append(enc.buf, anullstr...)
	enc.buf = append(enc.buf, 0)
}

func (enc *encoder) writeInt32(v int64) error {
	if v < math.MinInt32 || v > math.MaxInt32 {
		return fmt.Errorf("%w: %d does not fit in 32 bits", ErrIntRange, v)
	}

	enc.buf = binary.BigEndian.AppendUint32(enc.buf, uint32(v))

	return nil
}

func (enc *encoder) encode(e reflect.Value) error {
	switch e.Type().Kind() { //nolint:exhaustive
	case reflect.Pointer:
		if !e.IsNil() {
			return enc.encode(e.Elem())
		}

		enc.writeNull()

		return nil

	case reflect.Struct:
		return enc.encodeStruct(e)

	case reflect.Slice:
		return enc.encodeSlice(e)

	case reflect.Int, reflect.Int32:
		return enc.writeInt32(e.Int())

	case reflect.Int64:
		enc.buf = binary.BigEndian.AppendUint64(enc.buf, uint64(e.Int()))

		return nil

	case reflect.String:
		enc.buf = append(enc.buf, e.String()...)
		enc.buf = append(enc.buf, 0)

		return nil

	default:
		return fmt.Errorf("%w: %s", ErrUnknownType, e.Type().Kind())
	}
}

func (enc *encoder) encodeStruct(e reflect.Value) error {
	if m, ok := e.Interface().(interface{ MarshalC(*encoder) error }); ok {
		return m.MarshalC(enc)
	}

	for i := 1; i < e.NumField(); i++ {
		if err := enc.encodeStructField(e, i); err != nil {
			return err
		}
	}

	return nil
}

func (enc *encoder) encodeStructField(e reflect.Value, i int) error {
	if e.Field(i).Type().Kind() == reflect.String {
		tag := e.Type().Field(i).Tag.Get("native")

		switch {
		case strings.HasPrefix(tag, base64tag):
			return enc.encodeBase64String(e.Field(i))
		case tag == bintag:
			return enc.encodeBin(e, i)
		}
	}

	return enc.encode(e.Field(i))
}

func (enc *encoder) encodeBase64String(e reflect.Value) error {
	payload, err := base64.StdEncoding.DecodeString(e.String())
	if err != nil {
		return err
	}

	enc.buf = append(enc.buf, payload...)

	return nil
}

// encodeBin writes the raw bytes of a bin field, whose length must match the
// preceding length field. Without any data, a null marker is written.
func (enc *encoder) encodeBin(e reflect.Value, i int) error {
	name := e.Type().Field(i).Tag.Get("sizeField")

	for j := 1; j < i; j++ {
		if e.Type().Field(j).Tag.Get("xml") != name || !e.Field(j).CanInt() {
			continue
		}

		data := e.Field(i).String()

		if e.Field(j).Int() != int64(len(data)) {
			return fmt.Errorf("%w: length field %s is %d, but data has %d bytes", ErrInvalidSliceLength, name, e.Field(j).Int(), len(data))
		}

		if data == "" {
			enc.writeNull()
		} else {
			enc.buf = append(enc.buf, data...)
		}

		return nil
	}

	return ErrExpectLen
}

func (enc *encoder) encodeSlice(e reflect.Value) error {
	if e.Len() == 0 {
		enc.writeNull()

		return nil
	}

	for i := range e.Len() {
		if err := enc.encode(e.Index(i)); err != nil {
			return err
		}
	}

	return nil
}

// decoder carries the payload plus the chain of structs currently being
// decoded, so a slice length can be resolved against enclosing structs.
type decoder struct {
	data   []byte
	pos    int
	scopes []scope
}

// scope is one struct on the decode stack. Fields before `field` are already
// decoded and may serve as length fields; `field` itself is in progress.
type scope struct {
	val   reflect.Value
	field int
}

// DecodeC decodes a native iRODS payload into obj, which must be a non-nil pointer.
// Trailing NUL bytes are ignored, any other trailing data is an error.
func DecodeC(payload []byte, obj any) error {
	ptr := reflect.ValueOf(obj)
	if ptr.Kind() != reflect.Pointer || ptr.IsNil() {
		return fmt.Errorf("%w: expected non-nil ptr, got %T", ErrInvalidTarget, obj)
	}

	e := ptr.Elem()
	if e.Kind() == reflect.Struct && e.NumField() == 0 {
		return fmt.Errorf("%w: empty struct %T", ErrInvalidTarget, obj)
	}

	// We add a 0 byte just in case, but in principal all strings should be 0-terminated.
	// The payload is copied so the caller's backing array is never touched.
	data := make([]byte, len(payload)+1)
	copy(data, payload)

	d := &decoder{data: data}

	err := d.decode(e)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		slog.Info("unexpected EOF while decoding C struct", "cstruct", e.Type().Name(), "payload", logSafe(payload))
	}

	if err != nil {
		return err
	}

	if rest := d.data[d.pos:]; len(rest) > 0 && len(bytes.TrimLeft(rest, "\x00")) > 0 {
		return fmt.Errorf("%w: %d bytes while decoding %s", ErrTrailingData, len(bytes.TrimLeft(rest, "\x00")), e.Type().Name())
	}

	return nil
}

func (d *decoder) next(n int) ([]byte, error) {
	if n < 0 || n > len(d.data)-d.pos {
		return nil, io.ErrUnexpectedEOF
	}

	b := d.data[d.pos : d.pos+n]
	d.pos += n

	return b, nil
}

// skipNull consumes an anullstr marker if one is next and reports whether it did.
func (d *decoder) skipNull() bool {
	rest := d.data[d.pos:]

	if len(rest) <= len(anullstr) || rest[len(anullstr)] != 0 || string(rest[:len(anullstr)]) != anullstr {
		return false
	}

	d.pos += len(anullstr) + 1 // marker + terminating 0

	return true
}

func (d *decoder) decode(e reflect.Value) error {
	switch e.Type().Kind() { //nolint:exhaustive
	case reflect.Pointer:
		if d.skipNull() {
			return nil
		}

		e.Set(reflect.New(e.Type().Elem()))

		return d.decode(e.Elem())

	case reflect.Struct:
		return d.decodeStruct(e)

	case reflect.Int, reflect.Int32:
		b, err := d.next(4)
		if err != nil {
			return err
		}

		e.SetInt(int64(int32(binary.BigEndian.Uint32(b))))

		return nil

	case reflect.Int64:
		b, err := d.next(8)
		if err != nil {
			return err
		}

		e.SetInt(int64(binary.BigEndian.Uint64(b)))

		return nil

	case reflect.String:
		rest := d.data[d.pos:]

		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			return fmt.Errorf("could not read next 0-ended string: %w", io.EOF)
		}

		d.pos += end + 1

		if value := string(rest[:end]); value != anullstr {
			e.SetString(value)
		}

		return nil

	default:
		return fmt.Errorf("%w: %s", ErrUnknownType, e.Type().Kind())
	}
}

func (d *decoder) decodeStruct(e reflect.Value) error {
	if e.CanAddr() {
		if m, ok := e.Addr().Interface().(interface{ UnmarshalC(*decoder) error }); ok {
			return m.UnmarshalC(d)
		}
	}

	depth := len(d.scopes)
	d.scopes = append(d.scopes, scope{val: e})

	defer func() { d.scopes = d.scopes[:depth] }()

	for i := 1; i < e.NumField(); i++ {
		d.scopes[depth].field = i

		if err := d.decodeStructField(e, i); err != nil {
			return err
		}
	}

	return nil
}

func (d *decoder) decodeStructField(e reflect.Value, i int) error {
	switch e.Field(i).Type().Kind() { //nolint:exhaustive
	case reflect.Slice:
		if d.skipNull() {
			return nil
		}

		size, err := d.sliceSize(e.Type().Field(i))
		if err != nil {
			return err
		}

		return d.decodeSlice(e.Field(i), size)

	case reflect.String:
		tag := e.Type().Field(i).Tag.Get("native")

		switch {
		case strings.HasPrefix(tag, base64tag):
			size, err := strconv.Atoi(strings.TrimPrefix(tag, base64tag))
			if err != nil {
				return err
			}

			return d.decodeBase64String(e.Field(i), size)
		case tag == bintag:
			return d.decodeBin(e.Field(i), e.Type().Field(i))
		}
	default:
	}

	return d.decode(e.Field(i))
}

// MaxSliceLen limits the maximum slice length decoded from a C struct.
var MaxSliceLen = 1 << 20

// ErrInvalidSliceLength is returned when a decoded slice or byte length is negative or exceeds limits.
var ErrInvalidSliceLength = errors.New("invalid slice length")

func (d *decoder) decodeSlice(e reflect.Value, size int) error {
	if size < 0 || size > MaxSliceLen {
		return fmt.Errorf("%w: %d", ErrInvalidSliceLength, size)
	}

	e.Set(reflect.MakeSlice(e.Type(), size, size))

	for j := range size {
		if err := d.decode(e.Index(j)); err != nil {
			return err
		}
	}

	return nil
}

func (d *decoder) decodeBase64String(e reflect.Value, size int) error {
	if size < 0 || uint64(size) > uint64(MaxBodyLen) {
		return fmt.Errorf("%w: %d", ErrInvalidSliceLength, size)
	}

	value, err := d.next(size)
	if err != nil {
		return fmt.Errorf("could not read next %d bytes: %w", size, err)
	}

	e.SetString(base64.StdEncoding.EncodeToString(value))

	return nil
}

// decodeBin reads the raw bytes of a bin field, as many as given by its length field.
func (d *decoder) decodeBin(e reflect.Value, field reflect.StructField) error {
	size, err := d.sliceSize(field)
	if err != nil {
		return err
	}

	if size < 0 || uint64(size) > uint64(MaxBodyLen) {
		return fmt.Errorf("%w: %d", ErrInvalidSliceLength, size)
	}

	if size == 0 {
		d.skipNull()

		return nil
	}

	value, err := d.next(size)
	if err != nil {
		return fmt.Errorf("could not read next %d bytes: %w", size, err)
	}

	e.SetString(string(value))

	return nil
}

// ErrExpectLen is returned if a slice is not preceded by an int field
var ErrExpectLen = errors.New("expected a length integer preceding a slice")

// sliceSize determines a slice's length from its `size` tag, or else from the
// already-decoded integer field named by its `sizeField` tag.
func (d *decoder) sliceSize(field reflect.StructField) (int, error) {
	if sizeStr := field.Tag.Get("size"); sizeStr != "" {
		return strconv.Atoi(sizeStr)
	}

	name := field.Tag.Get("sizeField")
	if name == "" {
		return 0, ErrExpectLen
	}

	// Innermost struct first, then outward through the enclosing structs, so a
	// nested length field shadows an outer one of the same name.
	for _, sc := range slices.Backward(d.scopes) {
		for j := 1; j < sc.field; j++ {
			if sc.val.Type().Field(j).Tag.Get("xml") != name {
				continue
			}

			if f := sc.val.Field(j); f.CanInt() {
				return int(f.Int()), nil
			}

			return 0, ErrExpectLen
		}
	}

	return 0, ErrExpectLen
}
