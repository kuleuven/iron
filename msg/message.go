package msg

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
)

type Header struct {
	XMLName    xml.Name `xml:"MsgHeader_PI"`
	Type       string   `xml:"type"`
	MessageLen uint32   `xml:"msgLen"`
	ErrorLen   uint32   `xml:"errorLen"`
	BsLen      uint32   `xml:"bsLen"`
	IntInfo    int32    `xml:"intInfo"`
}

type Body struct {
	Message []byte
	Error   []byte
}

type Message struct {
	Header Header
	Body   Body
	Bin    []byte
}

// Wait at least a second before canceling a request
// if the context gets canceled.
var MinimumRequestWaitTime = 10 * time.Second

// TracePackages enables debug logging for iRODS wire package contents.
var TracePackages bool

var (
	// MaxHeaderLen limits the maximum wire size of a message header.
	MaxHeaderLen uint32 = 1 << 20 // 1 MiB
	// MaxBodyLen limits the maximum wire size of a message or error body.
	MaxBodyLen uint32 = 64 << 20 // 64 MiB
	// MaxBinLen limits the maximum wire size of a binary payload.
	MaxBinLen uint32 = 256 << 20 // 256 MiB

	// ErrMessageTooLarge is returned when a wire length exceeds the configured limit.
	ErrMessageTooLarge = errors.New("message exceeds maximum allowed size")
)

var xmlPasswordPattern = regexp.MustCompile(`(?s)<password>.*?</password>`)

func redactXMLSecrets(s string) string {
	return xmlPasswordPattern.ReplaceAllString(s, "<password>[REDACTED]</password>")
}

// WriteContext calls Write with the provided context.
// Note that Message cannot be reused if this function returns a context error.
func (msg *Message) WriteContext(ctx context.Context, w io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	ch := make(chan error, 1)

	go func() {
		ch <- msg.Write(w)
	}()

	return waitContext(ctx, ch)
}

// maxInlineBin is the largest binary payload that is copied into the same
// buffer as the header and body, so the message goes out in a single Write.
const maxInlineBin = 32 << 10

// wireLen converts a length to its uint32 wire representation.
func wireLen(n int, what string) (uint32, error) {
	if uint64(n) > math.MaxUint32 {
		return 0, fmt.Errorf("%w: %s length %d", ErrMessageTooLarge, what, n)
	}

	return uint32(n), nil
}

// Write writes an iRODS message to w, using as few Write calls as possible.
func (msg Message) Write(w io.Writer) error {
	inline := 0
	if len(msg.Bin) <= maxInlineBin {
		inline = len(msg.Bin)
	}

	out, err := msg.Header.appendTo(make([]byte, 0, 256+len(msg.Body.Message)+len(msg.Body.Error)+inline))
	if err != nil {
		return err
	}

	out = msg.Body.appendTo(out)

	if TracePackages {
		slog.Debug("-> bin", "bytes", len(msg.Bin))
	}

	if inline > 0 {
		out = append(out, msg.Bin...)
	}

	if _, err := w.Write(out); err != nil {
		return err
	}

	if len(msg.Bin) > inline {
		_, err := w.Write(msg.Bin)

		return err
	}

	return nil
}

func (header Header) appendTo(dst []byte) ([]byte, error) {
	payload, err := xml.Marshal(header)
	if err != nil {
		return dst, err
	}

	if TracePackages {
		slog.Debug("-> header", "payload", string(payload))
	}

	n, err := wireLen(len(payload), "header")
	if err != nil {
		return dst, err
	}

	dst = binary.BigEndian.AppendUint32(dst, n)

	return append(dst, payload...), nil
}

func (header Header) Write(w io.Writer) error {
	out, err := header.appendTo(nil)
	if err != nil {
		return err
	}

	_, err = w.Write(out)

	return err
}

func (header Header) WriteContext(ctx context.Context, w io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	ch := make(chan error, 1)

	go func() {
		ch <- header.Write(w)
	}()

	return waitContext(ctx, ch)
}

func (body Body) appendTo(dst []byte) []byte {
	if TracePackages {
		body.trace("-> body", true)
	}

	dst = append(dst, body.Message...)

	return append(dst, body.Error...)
}

func (body Body) trace(dir string, redact bool) {
	toLog := strings.ReplaceAll(fmt.Sprintf("%s %s", body.Message, body.Error), "\n", "")
	if !isPrintable(toLog) {
		slog.Debug(dir, "bytes", len(body.Message)+len(body.Error))

		return
	}

	if redact {
		toLog = redactXMLSecrets(toLog)
	}

	slog.Debug(dir, "msg", toLog)
}

func (body Body) Write(w io.Writer) error {
	out := body.appendTo(make([]byte, 0, len(body.Message)+len(body.Error)))

	_, err := w.Write(out)

	return err
}

// logSafe renders raw bytes (such as a native error body) for logging.
func logSafe(b []byte) string {
	if s := string(b); isPrintable(s) {
		return s
	}

	const maxHex = 64

	if len(b) > maxHex {
		return fmt.Sprintf("%d bytes: %x...", len(b), b[:maxHex])
	}

	return fmt.Sprintf("%d bytes: %x", len(b), b)
}

func isPrintable(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) {
			return false
		}
	}

	return true
}

// ReadContext calls Read with the provided context.
// Note that Message cannot be reused if this function returns a context error.
func (msg *Message) ReadContext(ctx context.Context, r io.Reader) error {
	ch := make(chan error, 1)

	go func() {
		ch <- msg.Read(r)
	}()

	return waitContext(ctx, ch)
}

// Read decodes an iRODS message from r.
// The caller should provide an empty Message with a large enough Bin buffer.
// If the provided buffer is too small, a larger one will be allocated.
func (msg *Message) Read(r io.Reader) error {
	if err := msg.Header.Read(r); err != nil {
		return err
	}

	if err := msg.Body.Read(r, msg.Header); err != nil {
		return err
	}

	if msg.Header.BsLen > MaxBinLen {
		return fmt.Errorf("%w: binary length %d", ErrMessageTooLarge, msg.Header.BsLen)
	}

	if len(msg.Bin) < int(msg.Header.BsLen) {
		slog.Warn("size mismatch", "expected", msg.Header.BsLen, "got", len(msg.Bin))

		msg.Bin = make([]byte, msg.Header.BsLen)
	}

	if TracePackages {
		slog.Debug("<- bin", "bytes", msg.Header.BsLen)
	}

	_, err := io.ReadFull(r, msg.Bin[:msg.Header.BsLen])
	if err != nil {
		return err
	}

	return nil
}

func (header *Header) Read(r io.Reader) error {
	headerLenBuffer := make([]byte, 4)

	if _, err := io.ReadFull(r, headerLenBuffer); err != nil {
		return err
	}

	headerLen := binary.BigEndian.Uint32(headerLenBuffer)
	if headerLen > MaxHeaderLen {
		return fmt.Errorf("%w: header length %d", ErrMessageTooLarge, headerLen)
	}

	headerBuffer := make([]byte, headerLen)

	if _, err := io.ReadFull(r, headerBuffer); err != nil {
		return err
	}

	if TracePackages {
		slog.Debug("<- header", "payload", string(bytes.ReplaceAll(headerBuffer, []byte("\n"), nil)))
	}

	return xml.Unmarshal(headerBuffer, &header)
}

func (body *Body) Read(r io.Reader, header Header) error {
	if header.MessageLen > MaxBodyLen {
		return fmt.Errorf("%w: message length %d", ErrMessageTooLarge, header.MessageLen)
	}

	if header.ErrorLen > MaxBodyLen {
		return fmt.Errorf("%w: error length %d", ErrMessageTooLarge, header.ErrorLen)
	}

	body.Message = make([]byte, header.MessageLen)
	body.Error = make([]byte, header.ErrorLen)

	if _, err := io.ReadFull(r, body.Message); err != nil {
		return err
	}

	if _, err := io.ReadFull(r, body.Error); err != nil {
		return err
	}

	if TracePackages {
		body.trace("<- body", false)
	}

	return nil
}

func waitContext(ctx context.Context, ch chan error) error {
	timer := time.NewTimer(MinimumRequestWaitTime)

	defer timer.Stop()

	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		select {
		case err := <-ch:
			return err
		case <-timer.C:
			return ctx.Err()
		}
	case <-timer.C:
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-ch:
			return err
		}
	}
}
