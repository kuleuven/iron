package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kuleuven/iron/msg"
)

type keepaliveTestConn struct {
	*MockConn
	queries chan msg.QueryRequest
	replies chan error
}

func (c *keepaliveTestConn) Request(ctx context.Context, number msg.APINumber, request, response any) error {
	if number == msg.GEN_QUERY_AN {
		if err := ctx.Err(); err != nil {
			return err
		}

		query, ok := request.(*msg.QueryRequest)
		if !ok {
			return errors.New("unexpected query request type")
		}

		c.queries <- *query

		return <-c.replies
	}

	return c.MockConn.Request(ctx, number, request, response)
}

func newKeepaliveTestHandle(t *testing.T) (*handle, *keepaliveTestConn, chan time.Time) {
	t.Helper()

	conn := &keepaliveTestConn{
		MockConn: &MockConn{},
		queries:  make(chan msg.QueryRequest),
		replies:  make(chan error),
	}
	conn.Add(msg.DATA_OBJ_CLOSE_AN, msg.OpenedDataObjectRequest{FileDescriptor: 1}, msg.EmptyResponse{})

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	h := &handle{
		object:                    &object{api: &API{}, ctx: ctx, path: testStr, actualSize: -1, truncateSize: -1},
		conn:                      conn,
		fileDescriptor:            1,
		unregisterEmergencyCloser: func() {},
		stopKeepalive:             make(chan struct{}),
		keepaliveDone:             make(chan struct{}),
	}
	ticks := make(chan time.Time)

	go func() {
		defer close(h.keepaliveDone)

		h.keepalive(ticks)
	}()

	return h, conn, ticks
}

func TestHandleKeepalive(t *testing.T) {
	h, conn, ticks := newKeepaliveTestHandle(t)
	h.object.wg.Add(1)

	closed := make(chan error, 1)

	go func() {
		_, err := h.CloseReturnConnection()
		closed <- err
	}()

	ticks <- time.Now()

	query := <-conn.queries
	if query.MaxRows != 1 || query.Selects.Length != 1 ||
		query.Selects.Keys[0] != msg.ICAT_COLUMN_USER_ID.Int() || query.Selects.Values[0] != Count(msg.ICAT_COLUMN_USER_ID).AggregationLevel() {
		t.Fatalf("unexpected keepalive query: %+v", query)
	}

	conn.replies <- errors.New("test query failure")

	ticks <- time.Now()

	<-conn.queries

	select {
	case <-h.stopKeepalive:
		t.Fatal("keepalive stopped while waiting for reopened handles")
	default:
	}

	h.object.wg.Done()

	select {
	case err := <-closed:
		t.Fatalf("close returned while keepalive was in flight: %v", err)
	case <-h.stopKeepalive:
	}

	conn.replies <- nil

	if err := <-closed; err != nil {
		t.Fatal(err)
	}

	select {
	case <-h.keepaliveDone:
	default:
		t.Fatal("keepalive still running after close")
	}
}

func TestFileHandlesStartAndStopKeepalive(t *testing.T) {
	for _, create := range []bool{false, true} {
		t.Run(map[bool]string{false: "open", true: "create"}[create], func(t *testing.T) {
			testFileHandlesStartAndStopKeepalive(t, create)
		})
	}
}

func testFileHandlesStartAndStopKeepalive(t *testing.T, create bool) {
	t.Helper()

	testAPI := newAPI()
	testAPI.AddResponses([]any{
		msg.FileDescriptor(1),
		msg.GetDescriptorInfoResponse{DataObjectInfo: map[string]any{
			testReplicaNumber: 1,
			testResourceHier:  testStringType,
		}},
		msg.EmptyResponse{},
	})

	var (
		file File
		err  error
	)

	if create {
		file, err = testAPI.CreateDataObject(t.Context(), testStr, O_WRONLY)
	} else {
		file, err = testAPI.OpenDataObject(t.Context(), testStr, O_WRONLY)
	}

	if err != nil {
		t.Fatal(err)
	}

	original, ok := file.(*handle)
	if !ok || original.keepaliveDone == nil {
		t.Fatal("original handle did not start keepalive")
	}

	reopenConn := &MockConn{}
	reopenConn.AddResponses([]any{msg.FileDescriptor(2), msg.EmptyResponse{}})

	reopenedFile, err := file.Reopen(reopenConn, O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}

	reopened, ok := reopenedFile.(*handle)
	if !ok || reopened.keepaliveDone == nil {
		t.Fatal("reopened handle did not start keepalive")
	}

	if err := reopenedFile.Close(); err != nil {
		t.Fatal(err)
	}

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	for _, h := range []*handle{original, reopened} {
		select {
		case <-h.keepaliveDone:
		default:
			t.Fatal("keepalive still running after close")
		}
	}
}

func TestHandleReopenAppendAndDoubleClose(t *testing.T) {
	testAPI := newAPI()
	testAPI.AddResponses([]any{
		msg.FileDescriptor(1),
		msg.GetDescriptorInfoResponse{DataObjectInfo: map[string]any{
			testReplicaNumber: 1,
			testResourceHier:  testStringType,
		}},
		msg.EmptyResponse{},
	})

	file, err := testAPI.OpenDataObject(t.Context(), testStr, O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}

	reopenConn := &MockConn{}
	reopenConn.AddResponses([]any{
		msg.FileDescriptor(2),
		msg.SeekResponse{Offset: 42},
		msg.EmptyResponse{},
	})

	reopenedFile, err := file.Reopen(reopenConn, O_WRONLY|O_APPEND)
	if err != nil {
		t.Fatal(err)
	}

	// Double close on both reopened and original handles must not panic.
	if err := reopenedFile.Close(); err != nil {
		t.Fatal(err)
	}

	if err := reopenedFile.Close(); err != nil {
		t.Fatal(err)
	}

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}
