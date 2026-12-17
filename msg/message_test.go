package msg

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTracePackages(t *testing.T) {
	oldTrace := TracePackages
	oldLogger := slog.Default()

	defer func() {
		TracePackages = oldTrace

		slog.SetDefault(oldLogger)
	}()

	var logBuf, wireBuf bytes.Buffer

	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))

	TracePackages = false

	if err := (&Header{Type: testStr}).Write(&wireBuf); err != nil {
		t.Fatal(err)
	}

	if logBuf.Len() != 0 {
		t.Fatalf("trace disabled, unexpected log output: %s", logBuf.String())
	}

	logBuf.Reset()

	wireBuf.Reset()

	TracePackages = true

	if err := (&Header{Type: testStr}).Write(&wireBuf); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(logBuf.String(), "-> header") {
		t.Fatalf("trace enabled, missing header log: %s", logBuf.String())
	}
}

func TestPreCanceledContextWrite(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := (&Message{}).WriteContext(ctx, bytes.NewBuffer(nil)); !errors.Is(err, context.Canceled) {
		t.Errorf("WriteContext() error = %v, want context.Canceled", err)
	}
}

func TestWaitContextCanceledWaitsForGracePeriod(t *testing.T) {
	oldWaitTime := MinimumRequestWaitTime
	MinimumRequestWaitTime = 20 * time.Millisecond

	defer func() {
		MinimumRequestWaitTime = oldWaitTime
	}()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	start := time.Now()
	err := waitContext(ctx, make(chan error))

	if !errors.Is(err, context.Canceled) {
		t.Errorf("waitContext() error = %v, want context.Canceled", err)
	}

	if elapsed := time.Since(start); elapsed < MinimumRequestWaitTime {
		t.Errorf("waitContext() returned after %v, want at least %v", elapsed, MinimumRequestWaitTime)
	}
}

func TestMessage(t *testing.T) {
	buf := bytes.NewBuffer(nil)

	body := []byte(testStr)

	msg := Message{
		Header: Header{
			Type:       testStr,
			MessageLen: uint32(len(body)),
		},
		Body: Body{
			Message: body,
			Error:   []byte{},
		},
		Bin: nil,
	}

	if err := msg.Write(buf); err != nil {
		t.Fatal(err)
	}

	var msg2 Message

	if err := msg2.Read(buf); err != nil {
		t.Fatal(err)
	}

	// When marshaling, XMLName is populated
	msg2.Header.XMLName = xml.Name{}

	if !reflect.DeepEqual(msg, msg2) {
		t.Fatalf("expected %v, got %v", msg, msg2)
	}
}

func TestMessageReadLimits(t *testing.T) {
	t.Run("header exceeds MaxHeaderLen", func(t *testing.T) {
		buf := make([]byte, 4)
		binary.BigEndian.PutUint32(buf, MaxHeaderLen+1)

		var h Header

		err := h.Read(bytes.NewReader(buf))
		if !errors.Is(err, ErrMessageTooLarge) {
			t.Fatalf("expected ErrMessageTooLarge, got %v", err)
		}
	})

	t.Run("body exceeds MaxBodyLen", func(t *testing.T) {
		var b Body

		err := b.Read(bytes.NewReader(nil), Header{MessageLen: MaxBodyLen + 1})
		if !errors.Is(err, ErrMessageTooLarge) {
			t.Fatalf("expected ErrMessageTooLarge, got %v", err)
		}

		err = b.Read(bytes.NewReader(nil), Header{ErrorLen: MaxBodyLen + 1})
		if !errors.Is(err, ErrMessageTooLarge) {
			t.Fatalf("expected ErrMessageTooLarge, got %v", err)
		}
	})

	t.Run("bin exceeds MaxBinLen", func(t *testing.T) {
		var buf bytes.Buffer

		h := Header{Type: testStr, BsLen: MaxBinLen + 1}
		if err := h.Write(&buf); err != nil {
			t.Fatal(err)
		}

		var m Message

		err := m.Read(&buf)
		if !errors.Is(err, ErrMessageTooLarge) {
			t.Fatalf("expected ErrMessageTooLarge, got %v", err)
		}
	})
}

func TestDecodeCSliceLimits(t *testing.T) {
	// SSKeyVal has Length (int32) followed by Keys ([]string, sizeField:"ssLen").
	for _, length := range []int32{-1, int32(MaxSliceLen + 1)} {
		buf := make([]byte, 4)
		binary.BigEndian.PutUint32(buf, uint32(length))

		var kv SSKeyVal

		err := DecodeC(buf, &kv)
		if !errors.Is(err, ErrInvalidSliceLength) {
			t.Fatalf("length %d: expected ErrInvalidSliceLength, got %v", length, err)
		}
	}
}

func TestRedactSecrets(t *testing.T) {
	xmlInput := "<PamAuthRequest_PI><username>alice</username><password>s3cr3t</password></PamAuthRequest_PI>"
	if got := redactXMLSecrets(xmlInput); strings.Contains(got, "s3cr3t") {
		t.Fatalf("XML secret not redacted: %s", got)
	}

	jsonInput := `{"user":"alice","password":"s3cr3t","response":"my-secret"}`
	if got := redactJSONSecrets(jsonInput); strings.Contains(got, "s3cr3t") || strings.Contains(got, "my-secret") {
		t.Fatalf("JSON secret not redacted: %s", got)
	}
}
