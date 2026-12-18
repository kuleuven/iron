package transfer

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/kuleuven/iron/api"
	"github.com/kuleuven/iron/msg"
)

// fakeIrodsFile is an in-memory data object shared by the connections of a
// streamFakeConn. It answers requests independently of their order, so tests
// using it do not depend on how parallel transfers interleave.
type fakeIrodsFile struct {
	sync.Mutex
	data      []byte
	offsets   map[msg.FileDescriptor]int64
	opened    int
	closed    int
	nextFD    atomic.Int32
	openFlags []int
}

func newFakeIrodsFile(data []byte) *fakeIrodsFile {
	return &fakeIrodsFile{data: data, offsets: map[msg.FileDescriptor]int64{}}
}

func (f *fakeIrodsFile) API() *api.API {
	return &api.API{
		Username:        testUser,
		Zone:            testZone,
		DefaultResource: testDemoResc,
		Connect: func(context.Context) (api.Conn, error) {
			return &streamFakeConn{file: f}, nil
		},
	}
}

type streamFakeConn struct {
	file *fakeIrodsFile
}

func (c *streamFakeConn) ClientSignature() string { return "sig" }
func (c *streamFakeConn) NativePassword() string  { return "pass" }
func (c *streamFakeConn) Close() error            { return nil }

func (c *streamFakeConn) RegisterCloseHandler(func() error) context.CancelFunc {
	return func() {}
}

func (c *streamFakeConn) Request(ctx context.Context, number msg.APINumber, request, response any) error {
	return c.RequestWithBuffers(ctx, number, request, response, nil, nil)
}

func (c *streamFakeConn) RequestWithBuffers(_ context.Context, number msg.APINumber, request, response any, requestBuf, responseBuf []byte) error { //nolint:cyclop,funlen
	f := c.file
	f.Lock()
	defer f.Unlock()

	switch number { //nolint:exhaustive // Only the operations used by stream transfers are implemented.
	case msg.DATA_OBJ_OPEN_AN:
		fd := msg.FileDescriptor(f.nextFD.Add(1))
		f.opened++
		f.offsets[fd] = 0

		if req, ok := request.(msg.DataObjectRequest); ok {
			f.openFlags = append(f.openFlags, req.OpenFlags)
		}

		*response.(*msg.FileDescriptor) = fd //nolint:forcetypeassert
	case msg.GET_FILE_DESCRIPTOR_INFO_APN:
		info := response.(*msg.GetDescriptorInfoResponse) //nolint:forcetypeassert
		info.DataObjectInfo = map[string]any{testReplicaNumber: 1, testResourceHier: testBlub}
		info.ReplicaToken = testToken
	case msg.DATA_OBJ_LSEEK_AN:
		req := request.(msg.OpenedDataObjectRequest) //nolint:forcetypeassert

		switch req.Whence {
		case 1:
			f.offsets[req.FileDescriptor] += req.Offset
		case 2:
			f.offsets[req.FileDescriptor] = int64(len(f.data)) + req.Offset
		default:
			f.offsets[req.FileDescriptor] = req.Offset
		}

		response.(*msg.SeekResponse).Offset = f.offsets[req.FileDescriptor] //nolint:forcetypeassert
	case msg.DATA_OBJ_WRITE_AN:
		req := request.(msg.OpenedDataObjectRequest) //nolint:forcetypeassert
		offset := f.offsets[req.FileDescriptor]

		if end := offset + int64(len(requestBuf)); end > int64(len(f.data)) {
			f.data = append(f.data, make([]byte, end-int64(len(f.data)))...)
		}

		copy(f.data[offset:], requestBuf)

		f.offsets[req.FileDescriptor] = offset + int64(len(requestBuf))
	case msg.DATA_OBJ_READ_AN:
		req := request.(msg.OpenedDataObjectRequest) //nolint:forcetypeassert
		offset := f.offsets[req.FileDescriptor]
		n := 0

		if offset < int64(len(f.data)) {
			n = copy(responseBuf, f.data[offset:])
		}

		f.offsets[req.FileDescriptor] = offset + int64(n)
		*response.(*msg.ReadResponse) = msg.ReadResponse(n) //nolint:forcetypeassert
	case msg.DATA_OBJ_CLOSE_AN, msg.REPLICA_CLOSE_APN:
		f.closed++
	default:
	}

	return nil
}
