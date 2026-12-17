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

// Write writes an iRODS message to w
func (msg Message) Write(w io.Writer) error {
	if err := msg.Header.Write(w); err != nil {
		return err
	}

	if err := msg.Body.Write(w); err != nil {
		return err
	}

	if TracePackages {
		slog.Debug("-> bin", "bytes", len(msg.Bin))
	}

	_, err := w.Write(msg.Bin)

	return err
}

func (header Header) Write(w io.Writer) error {
	payload, err := xml.Marshal(header)
	if err != nil {
		return err
	}

	if TracePackages {
		slog.Debug("-> header", "payload", string(payload))
	}

	// Write header
	headerLenBuffer := make([]byte, 4)
	binary.BigEndian.PutUint32(headerLenBuffer, uint32(len(payload)))

	if _, err := w.Write(headerLenBuffer); err != nil {
		return err
	}

	if _, err := w.Write(payload); err != nil {
		return err
	}

	return nil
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

func (body Body) Write(w io.Writer) error {
	if TracePackages {
		if toLog := strings.ReplaceAll(fmt.Sprintf("%s %s", body.Message, body.Error), "\n", ""); isPrintable(toLog) {
			slog.Debug("-> body", "msg", redactXMLSecrets(toLog))
		} else {
			slog.Debug("-> body", "bytes", len(body.Message)+len(body.Error))
		}
	}

	if _, err := w.Write(body.Message); err != nil {
		return err
	}

	if _, err := w.Write(body.Error); err != nil {
		return err
	}

	return nil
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
		if toLog := strings.ReplaceAll(fmt.Sprintf("%s %s", body.Message, body.Error), "\n", ""); isPrintable(toLog) {
			slog.Debug("<- body", "msg", toLog)
		} else {
			slog.Debug("<- body", "bytes", len(body.Message)+len(body.Error))
		}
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
