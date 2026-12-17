package api

import (
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/kuleuven/iron/msg"
)

func TestMatchingModes(t *testing.T) {
	apiModes := []int{
		O_RDONLY,
		O_WRONLY,
		O_RDWR,
		O_CREAT,
		O_EXCL,
		O_TRUNC,
		O_APPEND,
	}

	osModes := []int{
		os.O_RDONLY,
		os.O_WRONLY,
		os.O_RDWR,
		os.O_CREATE,
		os.O_EXCL,
		os.O_TRUNC,
		os.O_APPEND,
	}

	for i, apiMode := range apiModes {
		if apiMode != osModes[i] {
			t.Fatalf("mode %d does not match os mode %d", apiMode, osModes[i])
		}
	}
}

func TestCreateCollection(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.EmptyResponse{})

	if err := testAPI.CreateCollection(t.Context(), testStr); err != nil {
		t.Fatal(err)
	}
}

func TestCreateCollectionAll(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.EmptyResponse{})

	if err := testAPI.CreateCollectionAll(t.Context(), testStr); err != nil {
		t.Fatal(err)
	}
}

func TestCreateCollectionAllAdmin(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponses([]any{
		&msg.IRODSError{
			Code: -818000,
		},
		&msg.IRODSError{
			Code: -1105000,
		},
		msg.EmptyResponse{},
		msg.EmptyResponse{},
	})

	if err := testAPI.AsAdmin().CreateCollectionAll(t.Context(), "/test/home/test/path/to/folder"); err != nil {
		t.Fatal(err)
	}
}

func TestCreateCollectionAllAdminFailure(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponses([]any{
		&msg.IRODSError{
			Code: -818000,
		},
		&msg.IRODSError{
			Code: -1,
		},
	})

	if err, ok := testAPI.AsAdmin().CreateCollectionAll(t.Context(), "/test/home/test/path/to/folder").(*msg.IRODSError); !ok || err.Code != -818000 {
		t.Fatal(err)
	}
}

func TestDeleteCollection(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.CollectionOperationStat{})

	if err := testAPI.DeleteCollection(t.Context(), testStr, true); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteCollectionAll(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.CollectionOperationStat{})

	if err := testAPI.DeleteCollectionAll(t.Context(), testStr, true); err != nil {
		t.Fatal(err)
	}
}

func TestRenameCollection(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.EmptyResponse{})

	if err := testAPI.RenameCollection(t.Context(), testStr, "test2"); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteDataObject(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.EmptyResponse{})

	if err := testAPI.DeleteDataObject(t.Context(), testStr, true); err != nil {
		t.Fatal(err)
	}
}

func TestReplicateDataObject(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.EmptyResponse{})

	if err := testAPI.WithNumThreads(1).ReplicateDataObject(t.Context(), testStr, "otherResource"); err != nil {
		t.Fatal(err)
	}
}

func TestTrimDataObject(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.EmptyResponse{})

	if err := testAPI.TrimDataObject(t.Context(), testStr, "otherResource"); err != nil {
		t.Fatal(err)
	}
}

func TestTrimDataObjectReplica(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.EmptyResponse{})

	if err := testAPI.TrimDataObjectReplica(t.Context(), testStr, 0); err != nil {
		t.Fatal(err)
	}
}

func TestRenameDataObject(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.EmptyResponse{})

	if err := testAPI.RenameDataObject(t.Context(), testStr, "test2"); err != nil {
		t.Fatal(err)
	}
}

func TestCopyDataObject(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force=%t", force), func(t *testing.T) {
			testAPI := newAPI()
			request := msg.DataObjectCopyRequest{
				Paths: []msg.DataObjectRequest{
					{Path: testStr, OperationType: msg.OPER_TYPE_COPY_DATA_OBJ_SRC, Threads: 3},
					{Path: "test2", OperationType: msg.OPER_TYPE_COPY_DATA_OBJ_DEST, Threads: 3},
				},
			}

			if force {
				request.Paths[1].KeyVals.Add(msg.FORCE_FLAG_KW, "")
			}

			request.Paths[1].KeyVals.Add(msg.DEST_RESC_NAME_KW, testDemoResc)

			testAPI.Add(msg.DATA_OBJ_COPY_AN, request, msg.EmptyResponse{})

			if err := testAPI.WithNumThreads(3).CopyDataObject(t.Context(), testStr, "test2", force); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCopyDataObjectReplica(t *testing.T) {
	testAPI := newAPI()
	request := msg.DataObjectCopyRequest{
		Paths: []msg.DataObjectRequest{
			{Path: testStr, OperationType: msg.OPER_TYPE_COPY_DATA_OBJ_SRC},
			{Path: testTestPath, OperationType: msg.OPER_TYPE_COPY_DATA_OBJ_DEST},
		},
	}
	request.Paths[0].KeyVals.Add(msg.REPL_NUM_KW, "0")
	request.Paths[1].KeyVals.Add(msg.FORCE_FLAG_KW, "")
	request.Paths[1].KeyVals.Add(msg.DEST_RESC_NAME_KW, testDemoResc)
	testAPI.Add(msg.DATA_OBJ_COPY_AN, request, msg.EmptyResponse{})

	if err := testAPI.WithReplicaNumber(0).CopyDataObject(t.Context(), testStr, testTestPath, true); err != nil {
		t.Fatal(err)
	}
}

func TestChecksum(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.String{
		String: "sha2:aabbaabbaabbaabbaabb",
	})

	if _, err := testAPI.Checksum(t.Context(), testStr, false); err != nil {
		t.Fatal(err)
	}
}

func TestOpenDataObject(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponses([]any{
		msg.FileDescriptor(1),
		msg.SeekResponse{
			Offset: 100,
		},
	})

	testAPI.AddBuffer(msg.DATA_OBJ_READ_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Size:           15,
	}, msg.ReadResponse(11), nil, []byte("testcontent"))

	testAPI.AddResponse(msg.EmptyResponse{})
	testAPI.AddResponse(msg.EmptyResponse{})

	file, err := testAPI.OpenDataObject(t.Context(), testStr, O_WRONLY|O_APPEND)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := file.Read(make([]byte, 15)); err != io.EOF {
		t.Fatalf("expected EOF, got %v", err)
	}

	if _, err := file.Write([]byte(testStr)); err != nil {
		t.Fatal(err)
	}

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestTouchDataObject(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponses([]any{
		msg.FileDescriptor(1),
		msg.GetDescriptorInfoResponse{
			DataObjectInfo: map[string]any{
				testReplicaNumber: 1,
				testResourceHier:  testStringType,
			},
		},
		msg.EmptyResponse{},
		msg.EmptyResponse{},
	})

	file, err := testAPI.OpenDataObject(t.Context(), testStr, O_WRONLY|O_TRUNC)
	if err != nil {
		t.Fatal(err)
	}

	size, err := file.Size()
	if err != nil {
		t.Fatal(err)
	}

	if size != 0 {
		t.Fatalf("expected size 0, got %d", size)
	}

	err = file.Touch(time.Now())
	if err != nil {
		t.Fatal(err)
	}

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenDataObjectSize(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponses([]any{
		msg.FileDescriptor(1),
		msg.SeekResponse{
			Offset: 100,
		},
		msg.EmptyResponse{},
	})

	file, err := testAPI.OpenDataObject(t.Context(), testStr, O_WRONLY|O_APPEND)
	if err != nil {
		t.Fatal(err)
	}

	size, err := file.Size()
	if err != nil {
		t.Fatal(err)
	}

	if size != 100 {
		t.Fatalf("expected size 100, got %d", size)
	}

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenDataObjectSize2(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponses([]any{
		msg.FileDescriptor(1),
		msg.SeekResponse{
			Offset: 100,
		},
		msg.SeekResponse{
			Offset: 0,
		},
		msg.EmptyResponse{},
	})

	file, err := testAPI.OpenDataObject(t.Context(), testStr, O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}

	size, err := file.Size()
	if err != nil {
		t.Fatal(err)
	}

	if size != 100 {
		t.Fatalf("expected size 100, got %d", size)
	}

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestTruncateDataObject(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponses([]any{
		msg.FileDescriptor(1),
		msg.GetDescriptorInfoResponse{
			DataObjectInfo: map[string]any{
				testReplicaNumber: 1,
				testResourceHier:  testStringType,
			},
		},
		msg.EmptyResponse{},
		msg.EmptyResponse{},
	})

	file, err := testAPI.OpenDataObject(t.Context(), testStr, O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}

	err = file.Truncate(10)
	if err != nil {
		t.Fatal(err)
	}

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCreateDataObjectTruncate(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponses([]any{
		msg.FileDescriptor(1),
		msg.GetDescriptorInfoResponse{
			DataObjectInfo: map[string]any{
				testReplicaNumber: 1,
				testResourceHier:  testStringType,
			},
		},
		msg.GetDescriptorInfoResponse{
			DataObjectInfo: map[string]any{
				testReplicaNumber: 1,
				testResourceHier:  testStringType,
			},
		},
		msg.EmptyResponse{},
		msg.EmptyResponse{},
	})

	testAPI2 := &MockConn{}

	testAPI2.AddResponses([]any{
		msg.FileDescriptor(2),
		msg.EmptyResponse{},
	})

	file, err := testAPI.CreateDataObject(t.Context(), testStr, O_CREAT|O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}

	file2, err := file.Reopen(testAPI2, O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}

	err = file2.Truncate(10)
	if err != nil {
		t.Fatal(err)
	}

	ch := make(chan error)

	go func() {
		ch <- file.Close()
	}()

	go func() {
		ch <- file2.Close()
	}()

	if err := <-ch; err != nil {
		t.Fatal(err)
	}

	if err := <-ch; err != nil {
		t.Fatal(err)
	}
}

func TestModifyAccess(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponses([]any{
		msg.EmptyResponse{},
		msg.EmptyResponse{},
	})

	if err := testAPI.ModifyAccess(t.Context(), testTestPath, testStr, testOwn, false); err != nil {
		t.Fatal(err)
	}

	if err := testAPI.ModifyAccess(t.Context(), testTestPath, "test#remoteZone", testOwn, false); err != nil {
		t.Fatal(err)
	}
}

func TestSetCollectionInheritance(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponses([]any{
		msg.EmptyResponse{},
		msg.EmptyResponse{},
	})

	if err := testAPI.SetCollectionInheritance(t.Context(), testTestPath, true, true); err != nil {
		t.Fatal(err)
	}

	if err := testAPI.SetCollectionInheritance(t.Context(), testTestPath, false, false); err != nil {
		t.Fatal(err)
	}
}

func TestAddMetadata(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.EmptyResponse{})

	if err := testAPI.AddMetadata(t.Context(), testTestPath, CollectionType, Metadata{
		Name:  testStr,
		Value: testStr,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveMetadata(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.EmptyResponse{})

	if err := testAPI.RemoveMetadata(t.Context(), testTestPath, CollectionType, Metadata{
		Name:  testStr,
		Value: testStr,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSetMetadata(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.EmptyResponse{})

	if err := testAPI.SetMetadata(t.Context(), testTestPath, CollectionType, Metadata{
		Name:  testStr,
		Value: testStr,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCopyMetadata(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.EmptyResponse{})

	if err := testAPI.CopyMetadata(t.Context(), testTestPath, CollectionType, "/test2", CollectionType); err != nil {
		t.Fatal(err)
	}
}

func TestModifyMetadata(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.EmptyResponse{})

	add := []Metadata{
		{
			Name:  testStr,
			Value: testStr,
		},
	}

	remove := []Metadata{
		{
			Name:  "test2",
			Value: testStr,
		},
	}

	if err := testAPI.ModifyMetadata(t.Context(), testTestPath, CollectionType, add, remove); err != nil {
		t.Fatal(err)
	}
}

func TestHandleSizeSeekEndAfterTruncate(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.FileDescriptor(1))
	testAPI.AddResponses([]any{
		msg.SeekResponse{Offset: 100},
		msg.SeekResponse{Offset: 0},
	})
	testAPI.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{FileDescriptor: 1, Whence: 0, Offset: 35}, msg.SeekResponse{Offset: 35})
	testAPI.AddResponses([]any{
		msg.GetDescriptorInfoResponse{
			DataObjectInfo: map[string]any{
				testReplicaNumber: 1,
				testResourceHier:  testStringType,
			},
		},
		msg.EmptyResponse{},
		msg.EmptyResponse{},
	})

	file, err := testAPI.OpenDataObject(t.Context(), testStr, O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}

	if size, err := file.Size(); err != nil || size != 100 {
		t.Fatalf("expected size 100, got %d (%v)", size, err)
	}

	if err := file.Truncate(40); err != nil {
		t.Fatal(err)
	}

	if size, err := file.Size(); err != nil || size != 40 {
		t.Fatalf("expected size 40, got %d (%v)", size, err)
	}

	if pos, err := file.Seek(-5, io.SeekEnd); err != nil || pos != 35 {
		t.Fatalf("expected position 35, got %d (%v)", pos, err)
	}

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenDataObjectExclWithoutCreate(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponses([]any{
		msg.FileDescriptor(1),
		msg.SeekResponse{Offset: 100},
		msg.SeekResponse{Offset: 0},
		msg.EmptyResponse{},
	})

	file, err := testAPI.OpenDataObject(t.Context(), testStr, O_WRONLY|O_EXCL)
	if err != nil {
		t.Fatal(err)
	}

	if size, err := file.Size(); err != nil || size != 100 {
		t.Fatalf("expected size 100, got %d (%v)", size, err)
	}

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}
