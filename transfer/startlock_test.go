package transfer

import (
	"bytes"
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/kuleuven/iron/api"
	"github.com/kuleuven/iron/msg"
)

// poolTestConn answers the requests of an upload, and hands itself back to a fixed-size pool on Close.
type poolTestConn struct {
	pool      chan *poolTestConn
	openDelay time.Duration
}

func (c *poolTestConn) ClientSignature() string { return "sig" }
func (c *poolTestConn) NativePassword() string  { return "pass" }

func (c *poolTestConn) Request(ctx context.Context, number msg.APINumber, request, response any) error {
	return c.RequestWithBuffers(ctx, number, request, response, nil, nil)
}

func (c *poolTestConn) RequestWithBuffers(_ context.Context, number msg.APINumber, request, response any, _, _ []byte) error {
	switch number { //nolint:exhaustive // This mock only implements the operations used by start-lock tests.
	case msg.DATA_OBJ_OPEN_AN:
		time.Sleep(c.openDelay)

		if fd, ok := response.(*msg.FileDescriptor); ok {
			*fd = 1
		}
	case msg.GET_FILE_DESCRIPTOR_INFO_APN:
		if info, ok := response.(*msg.GetDescriptorInfoResponse); ok {
			info.DataObjectInfo = map[string]any{testReplicaNumber: 1, testResourceHier: testBlub}
			info.ReplicaToken = testToken
		}
	case msg.DATA_OBJ_LSEEK_AN:
		if seek, ok := response.(*msg.SeekResponse); ok {
			if req, ok := request.(msg.OpenedDataObjectRequest); ok {
				seek.Offset = req.Offset
			}
		}
	default:
	}

	return nil
}

func (c *poolTestConn) RegisterCloseHandler(func() error) context.CancelFunc { return func() {} }
func (c *poolTestConn) Close() error                                         { c.pool <- c; return nil }

type bytesReader struct {
	*bytes.Reader
}

func (bytesReader) Name() string       { return "data" }
func (bytesReader) ModTime() time.Time { return time.Unix(10000, 0) }
func (bytesReader) Close() error       { return nil }

var _ io.ReaderAt = bytesReader{}

// Concurrent transfers that each need several connections must not
// block each other when the pool has just enough connections for one.
func TestConcurrentTransfersDoNotDeadlock(t *testing.T) {
	oldBuffer, oldRange := BufferSize, MinimumRangeSize
	BufferSize, MinimumRangeSize = 100, 200

	t.Cleanup(func() { BufferSize, MinimumRangeSize = oldBuffer, oldRange })

	const threads = 2

	pool := make(chan *poolTestConn, threads)

	for range threads {
		pool <- &poolTestConn{pool: pool, openDelay: 50 * time.Millisecond}
	}

	transferAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(ctx context.Context) (api.Conn, error) {
			select {
			case c := <-pool:
				return c, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}

	worker := New(transferAPI, transferAPI, Options{MaxThreads: threads})

	var wg sync.WaitGroup

	for range 3 {
		wg.Go(func() {
			worker.FromReader(t.Context(), bytesReader{bytes.NewReader(make([]byte, 400))}, "/zone/data", Flags{})
		})
	}

	done := make(chan error, 1)

	go func() {
		wg.Wait()

		done <- worker.Wait()
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent transfers deadlocked")
	}
}
