package transfer

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kuleuven/iron/api"
	"github.com/kuleuven/iron/msg"
)

var responses = []any{
	msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 7,
		TotalRowCount:  1,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 500, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 503, ResultLen: 1, Values: []string{"/test"}},
			{AttributeIndex: 504, ResultLen: 1, Values: []string{"zone"}},
			{AttributeIndex: 508, ResultLen: 1, Values: []string{"10000"}},
			{AttributeIndex: 509, ResultLen: 1, Values: []string{"2024"}},
			{AttributeIndex: 506, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 512, ResultLen: 1, Values: []string{""}},
		},
	},
	msg.QueryResponse{},
	msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 15,
		TotalRowCount:  1,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 401, ResultLen: 2, Values: []string{"4"}},
			{AttributeIndex: 403, ResultLen: 2, Values: []string{"file1"}},
			{AttributeIndex: 402, ResultLen: 2, Values: []string{"1"}},
			{AttributeIndex: 406, ResultLen: 2, Values: []string{"generic"}},
			{AttributeIndex: 404, ResultLen: 2, Values: []string{"0"}},
			{AttributeIndex: 407, ResultLen: 2, Values: []string{"4"}},
			{AttributeIndex: 411, ResultLen: 2, Values: []string{"rods"}},
			{AttributeIndex: 412, ResultLen: 2, Values: []string{"zone"}},
			{AttributeIndex: 415, ResultLen: 2, Values: []string{"checksum"}},
			{AttributeIndex: 413, ResultLen: 2, Values: []string{""}},
			{AttributeIndex: 409, ResultLen: 2, Values: []string{"resc1"}},
			{AttributeIndex: 410, ResultLen: 2, Values: []string{"/path1"}},
			{AttributeIndex: 422, ResultLen: 2, Values: []string{"demoResc;resc1"}},
			{AttributeIndex: 419, ResultLen: 2, Values: []string{"10000"}},
			{AttributeIndex: 420, ResultLen: 2, Values: []string{"10000"}},
		},
	},
}

func TestWorkerDryRunProgress(t *testing.T) {
	var (
		output bytes.Buffer
		events []Progress
	)

	ctx := WithLabel(t.Context(), "workflow:2")
	worker := New(nil, nil, Options{
		DryRun: true,
		Output: &output,
		ProgressHandler: func(got context.Context, progress Progress) {
			if got != ctx {
				t.Error("dry-run progress lost the operation context")
			}

			events = append(events, progress)
		},
	})
	task := Task{Action: TransferFile, Source: testLocalTxt, Target: testRemoteTxt, Size: 100}
	worker.Action(ctx, task, func() error {
		t.Error("dry run executed the action")

		return nil
	})

	if err := worker.Wait(); err != nil {
		t.Fatal(err)
	}

	if output.Len() != 0 {
		t.Errorf("dry run bypassed the progress handler: %q", output.String())
	}

	if len(events) != 1 {
		t.Fatalf("got %d progress events, want 1", len(events))
	}

	progress := events[0]
	if progress.Action != task.Action || progress.Label != ProgressLabel(ctx, task.Source, task.Target) ||
		progress.Size != task.Size || progress.StartedAt.IsZero() || progress.FinishedAt.IsZero() ||
		progress.Failed || !progress.DryRun || progress.Transferred != 0 || progress.Increment != 0 {
		t.Fatalf("unexpected dry-run progress: %+v", progress)
	}
}

func TestClientUpload(t *testing.T) { //nolint:funlen
	testConn0 := &api.MockConn{}

	testIndexAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(context.Context) (api.Conn, error) {
			return testConn0, nil
		},
		DefaultResource: testDemoResc,
	}

	testConn0.AddResponse(msg.EmptyResponse{}) // mkdir
	testConn0.AddResponses(responses)          // walk

	testConn1 := &api.MockConn{}
	testConn2 := &api.MockConn{}

	var n int

	testTransferAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(context.Context) (api.Conn, error) {
			n++

			if n%2 == 1 {
				return testConn1, nil
			}

			return testConn2, nil
		},
		DefaultResource: testDemoResc,
	}

	testConn1.Add(msg.DATA_OBJ_UNLINK_AN, msg.DataObjectRequest{
		Path: testFile1,
	}, msg.EmptyResponse{})

	kv := msg.SSKeyVal{}
	kv.Add(msg.DATA_TYPE_KW, "generic")
	kv.Add(msg.DEST_RESC_NAME_KW, testDemoResc)
	testConn2.Add(msg.DATA_OBJ_OPEN_AN, msg.DataObjectRequest{
		Path:       testFile2,
		CreateMode: 420,
		OpenFlags:  577,
		KeyVals:    kv,
	}, msg.FileDescriptor(1))
	testConn2.Add(msg.GET_FILE_DESCRIPTOR_INFO_APN, msg.GetDescriptorInfoRequest{
		FileDescriptor: 1,
	}, msg.GetDescriptorInfoResponse{
		DataObjectInfo: map[string]any{
			testReplicaNumber: 1,
			testResourceHier:  testBlub,
		},
		ReplicaToken: testToken,
	})
	testConn2.AddBuffer(msg.DATA_OBJ_WRITE_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Size:           100,
	}, msg.EmptyResponse{}, bytes.Repeat([]byte(testStr), 25), nil)
	testConn2.AddBuffer(msg.DATA_OBJ_WRITE_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Size:           100,
	}, msg.EmptyResponse{}, bytes.Repeat([]byte(testStr), 25), nil)

	testConn2.Add(msg.DATA_OBJ_CLOSE_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
	}, msg.EmptyResponse{})

	kv = msg.SSKeyVal{}
	kv.Add(msg.RESC_HIER_STR_KW, testBlub)
	kv.Add(msg.REPLICA_TOKEN_KW, testToken)
	testConn1.Add(msg.DATA_OBJ_OPEN_AN, msg.DataObjectRequest{
		Path:      testFile2,
		OpenFlags: 1,
		KeyVals:   kv,
	}, msg.FileDescriptor(2))
	testConn1.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 2,
		Offset:         200,
	}, msg.SeekResponse{Offset: 200})
	testConn1.AddBuffer(msg.DATA_OBJ_WRITE_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 2,
		Size:           100,
	}, msg.EmptyResponse{}, bytes.Repeat([]byte(testStr), 25), nil)
	testConn1.AddBuffer(msg.DATA_OBJ_WRITE_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 2,
		Size:           100,
	}, msg.EmptyResponse{}, bytes.Repeat([]byte(testStr), 25), nil)
	testConn1.Add(msg.REPLICA_CLOSE_APN, msg.CloseDataObjectReplicaRequest{
		FileDescriptor: 2,
	}, msg.EmptyResponse{})

	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "file2"), bytes.Repeat([]byte(testStr), 100), 0o600); err != nil {
		t.Fatal(err)
	}

	BufferSize = 100
	MinimumRangeSize = 200
	CopyBufferDelay = 500 * time.Millisecond

	pb := ProgressBar(io.Discard)

	worker := New(testIndexAPI, testTransferAPI, Options{
		MaxThreads:      2,
		ProgressHandler: pb.Handler,
		ErrorHandler:    pb.ErrorHandler,
	})

	worker.UploadDir(t.Context(), dir, "/test", Flags{Delete: true})

	if err := worker.Wait(); err != nil {
		t.Error(err)
	}

	if err := pb.Close(); err != nil {
		t.Error(err)
	}

	// Registrations and transfers must share the same label, otherwise the total is counted twice
	if len(pb.actual) != 0 || pb.bytesTotal != 400 || pb.bytesTransferred != 400 {
		t.Errorf("unexpected progress state: %d pending, %d/%d bytes", len(pb.actual), pb.bytesTransferred, pb.bytesTotal)
	}
}

func TestFromStream(t *testing.T) { //nolint:funlen
	testConn1 := &api.MockConn{}
	testConn2 := &api.MockConn{}

	var n int

	testTransferAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(context.Context) (api.Conn, error) {
			n++

			if n%2 == 1 {
				return testConn1, nil
			}

			return testConn2, nil
		},
		DefaultResource: testDemoResc,
	}

	kv := msg.SSKeyVal{}
	kv.Add(msg.DATA_TYPE_KW, "generic")
	kv.Add(msg.DEST_RESC_NAME_KW, testDemoResc)
	testConn1.Add(msg.DATA_OBJ_OPEN_AN, msg.DataObjectRequest{
		Path:       testFile2,
		CreateMode: 420,
		OpenFlags:  577,
		KeyVals:    kv,
	}, msg.FileDescriptor(1))
	// The order of the next two calls is not defined, but usually it is this
	testConn1.Add(msg.GET_FILE_DESCRIPTOR_INFO_APN, msg.GetDescriptorInfoRequest{
		FileDescriptor: 1,
	}, msg.GetDescriptorInfoResponse{
		DataObjectInfo: map[string]any{
			testReplicaNumber: 1,
			testResourceHier:  testBlub,
		},
		ReplicaToken: testToken,
	})
	testConn1.AddBuffer(msg.DATA_OBJ_WRITE_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Size:           100,
	}, msg.EmptyResponse{}, bytes.Repeat([]byte(testStr), 25), nil)
	testConn1.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Offset:         200,
	}, msg.SeekResponse{Offset: 0})
	testConn1.AddBuffer(msg.DATA_OBJ_WRITE_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Size:           100,
	}, msg.EmptyResponse{}, bytes.Repeat([]byte(testStr), 25), nil)
	testConn1.Add(msg.DATA_OBJ_CLOSE_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
	}, msg.EmptyResponse{})

	kv = msg.SSKeyVal{}
	kv.Add(msg.RESC_HIER_STR_KW, testBlub)
	kv.Add(msg.REPLICA_TOKEN_KW, testToken)
	testConn2.Add(msg.DATA_OBJ_OPEN_AN, msg.DataObjectRequest{
		Path:      testFile2,
		OpenFlags: 1,
		KeyVals:   kv,
	}, msg.FileDescriptor(2))
	testConn2.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 2,
		Offset:         100,
	}, msg.SeekResponse{Offset: 100})
	testConn2.AddBuffer(msg.DATA_OBJ_WRITE_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 2,
		Size:           100,
	}, msg.EmptyResponse{}, bytes.Repeat([]byte(testStr), 25), nil)
	testConn2.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 2,
		Offset:         300,
	}, msg.SeekResponse{Offset: 200})
	testConn2.AddBuffer(msg.DATA_OBJ_WRITE_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 2,
		Size:           100,
	}, msg.EmptyResponse{}, bytes.Repeat([]byte(testStr), 25), nil)
	testConn2.Add(msg.REPLICA_CLOSE_APN, msg.CloseDataObjectReplicaRequest{
		FileDescriptor: 2,
	}, msg.EmptyResponse{})

	BufferSize = 100
	CopyBufferDelay = 500 * time.Millisecond

	worker := New(testTransferAPI, testTransferAPI, Options{
		MaxThreads: 2,
		Output:     os.Stdout,
	})

	worker.FromStream(t.Context(), "stream", bytes.NewReader(bytes.Repeat([]byte(testStr), 100)), testFile2, false, Flags{Delete: true})

	if err := worker.Wait(); err != nil {
		t.Error(err)
	}
}

func TestClientDownload(t *testing.T) { //nolint:funlen
	dir := t.TempDir()

	os.Mkdir(filepath.Join(dir, "file1"), 0o700)
	os.Mkdir(filepath.Join(dir, "file1/subfolder"), 0o700)

	for i := range 4 {
		testConn0 := &api.MockConn{}

		testIndexAPI := &api.API{
			Username: testUser,
			Zone:     testZone,
			Connect: func(context.Context) (api.Conn, error) {
				return testConn0, nil
			},
			DefaultResource: testDemoResc,
		}

		testConn0.AddResponses(responses) // walk

		testConn1 := &api.MockConn{}

		testTransferAPI := &api.API{
			Username: testUser,
			Zone:     testZone,
			Connect: func(context.Context) (api.Conn, error) {
				return testConn1, nil
			},
			DefaultResource: testDemoResc,
		}

		kv := msg.SSKeyVal{}
		kv.Add(msg.DATA_TYPE_KW, "generic")
		kv.Add(msg.DEST_RESC_NAME_KW, testDemoResc)
		testConn1.Add(msg.DATA_OBJ_OPEN_AN, msg.DataObjectRequest{
			Path:       testFile1,
			CreateMode: 420,
			KeyVals:    kv,
		}, msg.FileDescriptor(1))
		testConn1.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{
			FileDescriptor: 1,
			Whence:         2,
		}, msg.SeekResponse{Offset: 4})
		testConn1.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{
			FileDescriptor: 1,
		}, msg.SeekResponse{Offset: 0})
		testConn1.AddBuffer(msg.DATA_OBJ_READ_AN, msg.OpenedDataObjectRequest{
			FileDescriptor: 1,
			Size:           100,
		}, msg.ReadResponse(4), nil, []byte(testStr))
		testConn1.Add(msg.DATA_OBJ_CLOSE_AN, msg.OpenedDataObjectRequest{
			FileDescriptor: 1,
		}, msg.EmptyResponse{})

		BufferSize = 100
		MinimumRangeSize = 200

		worker := New(testIndexAPI, testTransferAPI, Options{
			MaxThreads: 1,
		})

		worker.DownloadDir(t.Context(), dir, "/test", Flags{Exclusive: i%2 == 1})

		if err := worker.Wait(); err != nil {
			t.Error(err)
		}

		if i == 0 {
			continue
		}

		if contents, err := os.ReadFile(filepath.Join(dir, "file1")); err != nil {
			t.Fatal(err)
		} else if string(contents) != testStr {
			t.Errorf("expected 'test', got '%s'", string(contents))
		}
	}
}

func TestToStream(t *testing.T) { //nolint:funlen
	testConn1 := &api.MockConn{}
	testConn2 := &api.MockConn{}

	var n int

	testTransferAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(context.Context) (api.Conn, error) {
			n++

			if n%2 == 1 {
				return testConn1, nil
			}

			return testConn2, nil
		},
		DefaultResource: testDemoResc,
	}

	kv := msg.SSKeyVal{}
	kv.Add(msg.DATA_TYPE_KW, "generic")
	kv.Add(msg.DEST_RESC_NAME_KW, testDemoResc)
	testConn1.Add(msg.DATA_OBJ_OPEN_AN, msg.DataObjectRequest{
		Path:       testFile1,
		CreateMode: 420,
		KeyVals:    kv,
	}, msg.FileDescriptor(1))
	testConn1.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Whence:         2,
	}, msg.SeekResponse{Offset: 304})
	testConn1.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
	}, msg.SeekResponse{Offset: 0})
	// The following two are run in unspecified order, but usually in this order
	testConn1.Add(msg.GET_FILE_DESCRIPTOR_INFO_APN, msg.GetDescriptorInfoRequest{
		FileDescriptor: 1,
	}, msg.GetDescriptorInfoResponse{
		DataObjectInfo: map[string]any{
			testReplicaNumber: 1,
			testResourceHier:  testBlub,
		},
		ReplicaToken: testToken,
	})
	testConn1.AddBuffer(msg.DATA_OBJ_READ_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Size:           100,
	}, msg.ReadResponse(100), nil, bytes.Repeat([]byte(testStr), 25))
	testConn1.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Offset:         200,
	}, msg.SeekResponse{Offset: 200})
	testConn1.AddBuffer(msg.DATA_OBJ_READ_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Size:           100,
	}, msg.ReadResponse(100), nil, bytes.Repeat([]byte(testStr), 25))
	testConn1.Add(msg.DATA_OBJ_CLOSE_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
	}, msg.EmptyResponse{})

	kv = msg.SSKeyVal{}
	kv.Add(msg.RESC_HIER_STR_KW, testBlub)
	kv.Add(msg.REPLICA_TOKEN_KW, testToken)
	testConn2.Add(msg.DATA_OBJ_OPEN_AN, msg.DataObjectRequest{
		Path:    testFile1,
		KeyVals: kv,
	}, msg.FileDescriptor(2))
	testConn2.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 2,
		Offset:         100,
	}, msg.SeekResponse{Offset: 100})
	testConn2.AddBuffer(msg.DATA_OBJ_READ_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 2,
		Size:           100,
	}, msg.ReadResponse(100), nil, bytes.Repeat([]byte(testStr), 25))
	testConn2.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 2,
		Offset:         300,
	}, msg.SeekResponse{Offset: 300})
	testConn2.AddBuffer(msg.DATA_OBJ_READ_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 2,
		Size:           100,
	}, msg.ReadResponse(4), nil, []byte("stop"))
	testConn2.Add(msg.REPLICA_CLOSE_APN, msg.CloseDataObjectReplicaRequest{
		FileDescriptor: 2,
	}, msg.EmptyResponse{})

	BufferSize = 100
	CopyBufferDelay = 500 * time.Millisecond

	worker := New(nil, testTransferAPI, Options{
		MaxThreads: 2,
	})

	worker.ToStream(t.Context(), testStr, io.Discard, testFile1)

	if err := worker.Wait(); err != nil {
		t.Error(err)
	}
}

func TestClientVerify(t *testing.T) {
	testConn := &api.MockConn{}

	testAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(context.Context) (api.Conn, error) {
			return testConn, nil
		},
		DefaultResource: testDemoResc,
	}

	kv := msg.SSKeyVal{}
	kv.Add(msg.DEST_RESC_NAME_KW, testDemoResc)

	testConn.Add(msg.DATA_OBJ_CHKSUM_AN, msg.DataObjectRequest{
		Path:    testFile1,
		KeyVals: kv,
	}, msg.String{
		String: testSha,
	})

	f, err := os.CreateTemp(t.TempDir(), testStr)
	if err != nil {
		t.Fatal(err)
	}

	defer os.Remove(f.Name())

	_, err = f.Write(bytes.Repeat([]byte(testStr), 100))
	if err != nil {
		t.Fatal(err)
	}

	fi, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}

	if err = f.Close(); err != nil {
		t.Fatal(err)
	}

	obj := &api.DataObject{
		Replicas: []api.Replica{},
	}

	if _, _, err := VerifyLocalToRemote(testAPI, nil)(t.Context(), f.Name(), testFile1, fi, obj); err != nil {
		t.Error(err)
	}
}

func TestClientVerifyRemote(t *testing.T) {
	testConn := &api.MockConn{}

	testAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(context.Context) (api.Conn, error) {
			return testConn, nil
		},
		DefaultResource: testDemoResc,
	}

	kv := msg.SSKeyVal{}
	kv.Add(msg.DEST_RESC_NAME_KW, testDemoResc)

	for range 2 {
		testConn.AddResponse(msg.String{
			String: testSha,
		})
	}

	obj := &api.DataObject{
		Replicas: []api.Replica{},
	}

	if _, _, err := VerifyRemoteToRemote(testAPI, testAPI, nil)(t.Context(), testFile1, testFile2, obj, obj); err != nil {
		t.Error(err)
	}
}

func TestClientRemoveDir(t *testing.T) {
	testConn0 := &api.MockConn{}

	testIndexAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(context.Context) (api.Conn, error) {
			return testConn0, nil
		},
		DefaultResource: testDemoResc,
	}

	testConn0.AddResponses(responses) // walk

	testConn1 := &api.MockConn{}

	testTransferAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(context.Context) (api.Conn, error) {
			return testConn1, nil
		},
		DefaultResource: testDemoResc,
	}

	testConn1.Add(msg.DATA_OBJ_UNLINK_AN, msg.DataObjectRequest{
		Path: testFile1,
	}, msg.EmptyResponse{})

	testConn1.Add(msg.RM_COLL_AN, msg.CreateCollectionRequest{
		Name: "/test",
	}, msg.CollectionOperationStat{})

	worker := New(testIndexAPI, testTransferAPI, Options{
		MaxThreads: 1,
	})

	worker.RemoveDir(t.Context(), "/test", Flags{})

	if err := worker.Wait(); err != nil {
		t.Error(err)
	}
}

func TestClientComputeChecksums(t *testing.T) {
	testConn0 := &api.MockConn{}

	testIndexAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(context.Context) (api.Conn, error) {
			return testConn0, nil
		},
		DefaultResource: testDemoResc,
	}

	testConn0.AddResponses(responses) // walk

	testConn1 := &api.MockConn{}

	testTransferAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(context.Context) (api.Conn, error) {
			return testConn1, nil
		},
		DefaultResource: testDemoResc,
	}

	testConn1.Add(msg.DATA_OBJ_CHKSUM_AN, msg.DataObjectRequest{
		Path: testFile1,
		KeyVals: msg.SSKeyVal{
			Length: 3,
			Keys: []msg.KeyWord{
				msg.DEST_RESC_NAME_KW,
				msg.REPL_NUM_KW,
				msg.FORCE_CHKSUM_KW,
			},
			Values: []string{
				testDemoResc,
				"0",
				"",
			},
		},
	}, msg.String{
		String: testSha,
	})

	worker := New(testIndexAPI, testTransferAPI, Options{
		MaxThreads: 1,
	})

	worker.ComputeChecksums(t.Context(), "/test", Flags{IntegrityChecksums: true})

	if err := worker.Wait(); err != nil {
		t.Error(err)
	}
}

func TestComputeChecksumsSchedulesEachReplica(t *testing.T) {
	record := testCopyRecord{
		DataObject: &api.DataObject{
			Replicas: []api.Replica{
				{Number: 0, Status: "1", Checksum: testSha},
				{Number: 1, Status: "1"},
				{Number: 2, Status: "0"},
			},
		},
	}
	queue := make(chan Task, 3)

	(&Worker{}).computeChecksum(testFile1, record, queue, Flags{
		IntegrityChecksums: true,
		CompareChecksums:   true,
	})

	close(queue)

	var got []Task

	for task := range queue {
		got = append(got, task)
	}

	if len(got) != 3 {
		t.Fatalf("got %d tasks, want 3", len(got))
	}

	if got[0].Action != TransferFile || got[0].ReplicaNumber == nil || *got[0].ReplicaNumber != 0 {
		t.Errorf("first task = %#v, want verification for replica 0", got[0])
	}

	if got[1].Action != ComputeChecksum || got[1].ReplicaNumber == nil || *got[1].ReplicaNumber != 1 {
		t.Errorf("second task = %#v, want checksum computation for replica 1", got[1])
	}

	if got[2].Action != ComputeChecksum || got[2].ReplicaNumber == nil || *got[2].ReplicaNumber != 2 {
		t.Errorf("third task = %#v, want checksum computation for replica 2", got[2])
	}
}

func TestClientCopyDir(t *testing.T) {
	for range 10 {
		testConn0 := &api.MockConn{}

		var i atomic.Int32

		testIndexAPI := &api.API{
			Username: testUser,
			Zone:     testZone,
			Connect: func(context.Context) (api.Conn, error) {
				if count := i.Add(1); count == 2 || count == 3 {
					// Deliberately sleep for first two calls to order
					// both calls to Walk
					time.Sleep(time.Duration(count) * time.Second / 10)
				}

				return testConn0, nil
			},
			DefaultResource: testDemoResc,
		}

		testConn0.AddResponse(msg.EmptyResponse{}) // mkdir
		testConn0.AddResponses(responses)          // walk 1
		testConn0.AddResponses(responses[:2])      // walk 2
		testConn0.AddResponse(msg.QueryResponse{}) // walk 2

		testConn1 := &api.MockConn{}

		testTransferAPI := &api.API{
			Username: testUser,
			Zone:     testZone,
			Connect: func(context.Context) (api.Conn, error) {
				return testConn1, nil
			},
			DefaultResource: testDemoResc,
		}

		testConn1.AddResponse(msg.EmptyResponse{}) // Either a copy or a remove

		worker := New(testIndexAPI, testTransferAPI, Options{
			MaxThreads: 1,
		})

		worker.CopyDir(t.Context(), "/test", "/test", Flags{Delete: true})

		if err := worker.Wait(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkerCopyCollectionMetadata(t *testing.T) {
	testConn := &api.MockConn{}

	testAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(context.Context) (api.Conn, error) {
			return testConn, nil
		},
		DefaultResource: testDemoResc,
	}

	// With precomputed metadata changes, copyCollection should create the
	// collection and apply its metadata (two requests).
	testConn.AddResponse(msg.EmptyResponse{}) // CreateCollection
	testConn.AddResponse(msg.EmptyResponse{}) // CopyMetadata

	worker := New(testAPI, testAPI, Options{
		MaxThreads: 1,
	})

	if err := worker.copyCollection(t.Context(), Task{
		Source: testCopySrc,
		Target: testCopyDest,
		Attributes: AttributeChanges{
			ItemType:           api.CollectionType,
			MetadataToCopyFrom: testCopySrc,
		},
	}, Flags{CopyMetadata: true}); err != nil {
		t.Fatal(err)
	}

	if len(testConn.Dialog) != 0 {
		t.Errorf("expected all dialog to be consumed, %d remaining", len(testConn.Dialog))
	}
}

func TestWorkerCopyCollectionWithoutMetadata(t *testing.T) {
	testConn := &api.MockConn{}

	testAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(context.Context) (api.Conn, error) {
			return testConn, nil
		},
		DefaultResource: testDemoResc,
	}

	// Without CopyMetadata, copyCollection should only create the collection.
	testConn.AddResponse(msg.EmptyResponse{}) // CreateCollection

	worker := New(testAPI, testAPI, Options{
		MaxThreads: 1,
	})

	if err := worker.copyCollection(t.Context(), Task{Source: testCopySrc, Target: testCopyDest}, Flags{}); err != nil {
		t.Fatal(err)
	}

	if len(testConn.Dialog) != 0 {
		t.Errorf("expected all dialog to be consumed, %d remaining", len(testConn.Dialog))
	}
}

func TestWorkerCopyActionMetadata(t *testing.T) {
	testConn := &api.MockConn{}

	testAPI := &api.API{
		Username: testUser,
		Zone:     testZone,
		Connect: func(context.Context) (api.Conn, error) {
			return testConn, nil
		},
		DefaultResource: testDemoResc,
	}

	// With precomputed metadata changes, copyAction should copy the data
	// object and then apply the AVUs (two requests).
	testConn.AddResponse(msg.EmptyResponse{}) // CopyDataObject
	testConn.AddResponse(msg.EmptyResponse{}) // CopyMetadata

	worker := New(testAPI, testAPI, Options{
		MaxThreads: 1,
	})

	worker.copyObject(t.Context(), Task{
		Source: testCopySrc,
		Target: testCopyDest,
		Size:   4,
		Attributes: AttributeChanges{
			ItemType:           api.DataObjectType,
			MetadataToCopyFrom: testCopySrc,
		},
	}, Flags{CopyMetadata: true})

	if err := worker.Wait(); err != nil {
		t.Fatal(err)
	}

	if len(testConn.Dialog) != 0 {
		t.Errorf("expected all dialog to be consumed, %d remaining", len(testConn.Dialog))
	}
}
