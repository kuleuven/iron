//nolint:goconst
package api

import (
	"os"
	"testing"
	"time"

	"github.com/kuleuven/iron/msg"
)

func TestGetCollection(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 7,
		TotalRowCount:  1,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 500, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 503, ResultLen: 1, Values: []string{defaultOwner}},
			{AttributeIndex: 504, ResultLen: 1, Values: []string{testZoneShort}},
			{AttributeIndex: 508, ResultLen: 1, Values: []string{"10000"}},
			{AttributeIndex: 509, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 506, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 512, ResultLen: 1, Values: []string{`{"data_size":42}`}},
		},
	})

	obj, err := testAPI.GetCollection(t.Context(), "/test/coll_name")
	if err != nil {
		t.Fatal(err)
	}

	if !obj.IsDir() {
		t.Error("object should be a dir")
	}

	if obj.Name() != testCollName {
		t.Errorf("object name should be %s, but is %s", testCollName, obj.Name())
	}

	if obj.Size() != 42 {
		t.Errorf("object size should be %d, but is %d", 42, obj.Size())
	}

	if obj.Identifier() != 1 {
		t.Errorf("object id should be %d, but is %d", 1, obj.Identifier())
	}

	if expected := "/test/coll_name"; obj.Path != expected {
		t.Errorf("object path should be %s, but is %s", expected, obj.Path)
	}

	if obj.Mode() != os.FileMode(0o750)|os.ModeDir|os.ModeSetgid {
		t.Errorf("object mode should be %o, but is %o", os.FileMode(0o750)|os.ModeDir, obj.Mode())
	}

	if obj.ModTime() != time.Unix(1, 0) {
		t.Errorf("object modified time should be %s, but is %s", time.Unix(10000, 0), obj.ModTime())
	}
}

func TestGetDataObject(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       2,
		AttributeCount: 14,
		TotalRowCount:  2,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 401, ResultLen: 2, Values: []string{"1", "1"}},
			{AttributeIndex: 500, ResultLen: 2, Values: []string{"1", "1"}},
			{AttributeIndex: 406, ResultLen: 2, Values: []string{testGeneric, testGeneric}},
			{AttributeIndex: 404, ResultLen: 2, Values: []string{"0", "1"}},
			{AttributeIndex: 407, ResultLen: 2, Values: []string{"1024000", "1024000"}},
			{AttributeIndex: 411, ResultLen: 2, Values: []string{defaultOwner, defaultOwner}},
			{AttributeIndex: 412, ResultLen: 1, Values: []string{testZoneShort, testZoneShort}},
			{AttributeIndex: 415, ResultLen: 2, Values: []string{testChecksum, testChecksum}},
			{AttributeIndex: 413, ResultLen: 2, Values: []string{"", ""}},
			{AttributeIndex: 409, ResultLen: 2, Values: []string{testResc1, testResc2}},
			{AttributeIndex: 410, ResultLen: 2, Values: []string{testPath1, testPath2}},
			{AttributeIndex: 422, ResultLen: 2, Values: []string{testDemoRescResc1, testDemoRescResc2}},
			{AttributeIndex: 419, ResultLen: 2, Values: []string{"10000", "10000"}},
			{AttributeIndex: 420, ResultLen: 2, Values: []string{"10000", "10000"}},
		},
	})

	obj, err := testAPI.GetDataObject(t.Context(), "/test/test")
	if err != nil {
		t.Fatal(err)
	}

	if obj.IsDir() {
		t.Error("object should not be a dir")
	}

	if obj.Name() != testStr {
		t.Errorf("object name should be %s, but is %s", testStr, obj.Name())
	}

	if obj.Size() != 1024000 {
		t.Errorf("object size should be %d, but is 7%d", 1024000, obj.Size())
	}

	if obj.Identifier() != 1 {
		t.Errorf("object id should be %d, but is %d", 1, obj.Identifier())
	}

	if expected := "/test/test"; obj.Path != expected {
		t.Errorf("object path should be %s, but is %s", expected, obj.Path)
	}

	if obj.Mode() != os.FileMode(0o640) {
		t.Errorf("object mode should be %o, but is %o", os.FileMode(0o640), obj.Mode())
	}

	if obj.ModTime() != time.Unix(10000, 0) {
		t.Errorf("object modified time should be %s, but is %s", time.Unix(10000, 0), obj.ModTime())
	}
}

func TestGetResource(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 11,
		TotalRowCount:  1,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 301, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 317, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 302, ResultLen: 1, Values: []string{"resc_name"}},
			{AttributeIndex: 303, ResultLen: 1, Values: []string{testTestZone}},
			{AttributeIndex: 304, ResultLen: 1, Values: []string{"posix"}},
			{AttributeIndex: 305, ResultLen: 1, Values: []string{"class"}},
			{AttributeIndex: 306, ResultLen: 1, Values: []string{"server"}},
			{AttributeIndex: 307, ResultLen: 1, Values: []string{"/path/to/resc"}},
			{AttributeIndex: 316, ResultLen: 1, Values: []string{"context string"}},
			{AttributeIndex: 311, ResultLen: 1, Values: []string{"10000"}},
			{AttributeIndex: 312, ResultLen: 1, Values: []string{"10000"}},
		},
	})

	_, err := testAPI.GetResource(t.Context(), testTestPath)
	if err != nil {
		t.Fatal(err)
	}
}

func TestGetUser(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 6,
		TotalRowCount:  1,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 201, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 202, ResultLen: 1, Values: []string{testUsername}},
			{AttributeIndex: 204, ResultLen: 1, Values: []string{testTestZone}},
			{AttributeIndex: 203, ResultLen: 1, Values: []string{testRodsUser}},
			{AttributeIndex: 208, ResultLen: 1, Values: []string{"10000"}},
			{AttributeIndex: 209, ResultLen: 1, Values: []string{"10000"}},
		},
	})

	_, err := testAPI.GetUser(t.Context(), testTestPath)
	if err != nil {
		t.Fatal(err)
	}
}

func TestListUsers(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 6,
		TotalRowCount:  1,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 201, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 202, ResultLen: 1, Values: []string{testUsername}},
			{AttributeIndex: 204, ResultLen: 1, Values: []string{testTestZone}},
			{AttributeIndex: 203, ResultLen: 1, Values: []string{testRodsUser}},
			{AttributeIndex: 208, ResultLen: 1, Values: []string{"10000"}},
			{AttributeIndex: 209, ResultLen: 1, Values: []string{"10000"}},
		},
	})

	list, err := testAPI.ListUsers(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if len(list) != 1 {
		t.Errorf("expected 1 user, got %d", len(list))
	}
}

func TestListResources(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 11,
		TotalRowCount:  1,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 301, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 317, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 302, ResultLen: 1, Values: []string{"resc_name"}},
			{AttributeIndex: 303, ResultLen: 1, Values: []string{testTestZone}},
			{AttributeIndex: 304, ResultLen: 1, Values: []string{"posix"}},
			{AttributeIndex: 305, ResultLen: 1, Values: []string{"class"}},
			{AttributeIndex: 306, ResultLen: 1, Values: []string{"server"}},
			{AttributeIndex: 307, ResultLen: 1, Values: []string{"/path/to/resc"}},
			{AttributeIndex: 316, ResultLen: 1, Values: []string{"context string"}},
			{AttributeIndex: 311, ResultLen: 1, Values: []string{"10000"}},
			{AttributeIndex: 312, ResultLen: 1, Values: []string{"10000"}},
		},
	})

	list, err := testAPI.ListResources(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if len(list) != 1 {
		t.Errorf("expected 1 user, got %d", len(list))
	}
}

func TestListSubCollections(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 8,
		TotalRowCount:  1,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 500, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 501, ResultLen: 1, Values: []string{testCollName}},
			{AttributeIndex: 503, ResultLen: 1, Values: []string{defaultOwner}},
			{AttributeIndex: 504, ResultLen: 1, Values: []string{testZoneShort}},
			{AttributeIndex: 508, ResultLen: 1, Values: []string{"10000"}},
			{AttributeIndex: 509, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 506, ResultLen: 1, Values: []string{"0"}},
			{AttributeIndex: 512, ResultLen: 1, Values: []string{""}},
		},
	})

	_, err := testAPI.ListSubCollections(t.Context(), testTestPath)
	if err != nil {
		t.Fatal(err)
	}
}

func TestListDataObjects(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       2,
		AttributeCount: 16,
		TotalRowCount:  2,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 401, ResultLen: 2, Values: []string{"1", "1"}},
			{AttributeIndex: 501, ResultLen: 2, Values: []string{testTestPath, testTestPath}},
			{AttributeIndex: 403, ResultLen: 2, Values: []string{"obj_name", "obj_name"}},
			{AttributeIndex: 500, ResultLen: 2, Values: []string{"1", "1"}},
			{AttributeIndex: 406, ResultLen: 2, Values: []string{testGeneric, testGeneric}},
			{AttributeIndex: 404, ResultLen: 2, Values: []string{"0", "1"}},
			{AttributeIndex: 407, ResultLen: 2, Values: []string{"1024000", "1024000"}},
			{AttributeIndex: 411, ResultLen: 2, Values: []string{defaultOwner, defaultOwner}},
			{AttributeIndex: 412, ResultLen: 1, Values: []string{testZoneShort, testZoneShort}},
			{AttributeIndex: 415, ResultLen: 2, Values: []string{testChecksum, testChecksum}},
			{AttributeIndex: 413, ResultLen: 2, Values: []string{"", ""}},
			{AttributeIndex: 409, ResultLen: 2, Values: []string{testResc1, testResc2}},
			{AttributeIndex: 410, ResultLen: 2, Values: []string{testPath1, testPath2}},
			{AttributeIndex: 422, ResultLen: 2, Values: []string{testDemoRescResc1, testDemoRescResc2}},
			{AttributeIndex: 419, ResultLen: 2, Values: []string{"10000", "10000"}},
			{AttributeIndex: 420, ResultLen: 2, Values: []string{"10000", "10000"}},
		},
	})

	objs, err := testAPI.ListDataObjectsInCollection(t.Context(), testTestPath)
	if err != nil {
		t.Fatal(err)
	}

	if len(objs) != 1 || len(objs[0].Replicas) != 2 {
		t.Fatalf("expected 1 object with 2 replicas, got %d objects", len(objs))
	}
}

func TestListDataObjectsInterleavedReplicas(t *testing.T) {
	testAPI := newAPI()

	// 4 distinct objects followed by a second replica for object 1 forces slice reallocation.
	ids := []string{"1", "2", "3", "4", "1"}
	names := []string{"obj1", "obj2", "obj3", "obj4", "obj1"}
	replNums := []string{"0", "0", "0", "0", "1"}
	colls := []string{testTestPath, testTestPath, testTestPath, testTestPath, testTestPath}
	collIDs := []string{"1", "1", "1", "1", "1"}
	types := []string{testGeneric, testGeneric, testGeneric, testGeneric, testGeneric}
	sizes := []string{"10", "20", "30", "40", "10"}
	owners := []string{defaultOwner, defaultOwner, defaultOwner, defaultOwner, defaultOwner}
	zones := []string{testZoneShort, testZoneShort, testZoneShort, testZoneShort, testZoneShort}
	checksums := []string{testChecksum, testChecksum, testChecksum, testChecksum, testChecksum}
	statuses := []string{"1", "1", "1", "1", "1"}
	rescs := []string{testResc1, testResc1, testResc1, testResc1, testResc2}
	paths := []string{testPath1, testPath1, testPath1, testPath1, testPath2}
	hiers := []string{testDemoRescResc1, testDemoRescResc1, testDemoRescResc1, testDemoRescResc1, testDemoRescResc2}
	times := []string{"10000", "10000", "10000", "10000", "10000"}

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       5,
		AttributeCount: 16,
		TotalRowCount:  5,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 401, ResultLen: 5, Values: ids},
			{AttributeIndex: 501, ResultLen: 5, Values: colls},
			{AttributeIndex: 403, ResultLen: 5, Values: names},
			{AttributeIndex: 500, ResultLen: 5, Values: collIDs},
			{AttributeIndex: 406, ResultLen: 5, Values: types},
			{AttributeIndex: 404, ResultLen: 5, Values: replNums},
			{AttributeIndex: 407, ResultLen: 5, Values: sizes},
			{AttributeIndex: 411, ResultLen: 5, Values: owners},
			{AttributeIndex: 412, ResultLen: 5, Values: zones},
			{AttributeIndex: 415, ResultLen: 5, Values: checksums},
			{AttributeIndex: 413, ResultLen: 5, Values: statuses},
			{AttributeIndex: 409, ResultLen: 5, Values: rescs},
			{AttributeIndex: 410, ResultLen: 5, Values: paths},
			{AttributeIndex: 422, ResultLen: 5, Values: hiers},
			{AttributeIndex: 419, ResultLen: 5, Values: times},
			{AttributeIndex: 420, ResultLen: 5, Values: times},
		},
	})

	objs, err := testAPI.ListDataObjectsInCollection(t.Context(), testTestPath)
	if err != nil {
		t.Fatal(err)
	}

	if len(objs) != 4 {
		t.Fatalf("expected 4 objects, got %d", len(objs))
	}

	if len(objs[0].Replicas) != 2 {
		t.Fatalf("expected object 1 to have 2 replicas after slice reallocation, got %d", len(objs[0].Replicas))
	}
}

func TestListMetadataDataObject(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       2,
		AttributeCount: 3,
		TotalRowCount:  2,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 600, ResultLen: 2, Values: []string{testKey, testKey}},
			{AttributeIndex: 601, ResultLen: 2, Values: []string{testValue, "1"}},
			{AttributeIndex: 602, ResultLen: 2, Values: []string{testUnit, ""}},
		},
	})

	meta, err := testAPI.ListMetadata(t.Context(), "/test/object", DataObjectType)
	if err != nil {
		t.Fatal(err)
	}

	if len(meta) != 2 {
		t.Errorf("metadata size should be %d, but is %d", 2, len(meta))
	}
}

func TestListMetadataCollection(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       2,
		AttributeCount: 3,
		TotalRowCount:  2,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 610, ResultLen: 2, Values: []string{testKey, testKey}},
			{AttributeIndex: 611, ResultLen: 2, Values: []string{testValue, "1"}},
			{AttributeIndex: 612, ResultLen: 2, Values: []string{testUnit, ""}},
		},
	})

	meta, err := testAPI.ListMetadata(t.Context(), testTestPath, CollectionType)
	if err != nil {
		t.Fatal(err)
	}

	if len(meta) != 2 {
		t.Errorf("metadata size should be %d, but is %d", 2, len(meta))
	}
}

func TestListMetadataResource(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       2,
		AttributeCount: 3,
		TotalRowCount:  2,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 630, ResultLen: 2, Values: []string{testKey, testKey}},
			{AttributeIndex: 631, ResultLen: 2, Values: []string{testValue, "1"}},
			{AttributeIndex: 632, ResultLen: 2, Values: []string{testUnit, ""}},
		},
	})

	meta, err := testAPI.ListMetadata(t.Context(), testStr, ResourceType)
	if err != nil {
		t.Fatal(err)
	}

	if len(meta) != 2 {
		t.Errorf("metadata size should be %d, but is %d", 2, len(meta))
	}
}

func TestListMetadataUser(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       2,
		AttributeCount: 3,
		TotalRowCount:  2,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 640, ResultLen: 2, Values: []string{testKey, testKey}},
			{AttributeIndex: 641, ResultLen: 2, Values: []string{testValue, "1"}},
			{AttributeIndex: 642, ResultLen: 2, Values: []string{testUnit, ""}},
		},
	})

	meta, err := testAPI.ListMetadata(t.Context(), testStr, UserType)
	if err != nil {
		t.Fatal(err)
	}

	if len(meta) != 2 {
		t.Errorf("metadata size should be %d, but is %d", 2, len(meta))
	}
}

func TestListAccessCollection(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponses([]any{
		msg.QueryResponse{
			RowCount:       2,
			AttributeCount: 2,
			TotalRowCount:  2,
			ContinueIndex:  0,
			SQLResult: []msg.SQLResult{
				{AttributeIndex: 711, ResultLen: 2, Values: []string{testOwn, "read_object"}},
				{AttributeIndex: 713, ResultLen: 2, Values: []string{"1", "2"}},
			},
		},
		msg.QueryResponse{
			RowCount:       1,
			AttributeCount: 6,
			TotalRowCount:  1,
			ContinueIndex:  0,
			SQLResult: []msg.SQLResult{
				{AttributeIndex: 201, ResultLen: 1, Values: []string{"1"}},
				{AttributeIndex: 202, ResultLen: 1, Values: []string{testUsername}},
				{AttributeIndex: 204, ResultLen: 1, Values: []string{testTestZone}},
				{AttributeIndex: 203, ResultLen: 1, Values: []string{testRodsUser}},
				{AttributeIndex: 208, ResultLen: 1, Values: []string{"10000"}},
				{AttributeIndex: 209, ResultLen: 1, Values: []string{"10000"}},
			},
		},
	})

	_, err := testAPI.ListAccess(t.Context(), "/test/test", CollectionType)
	if err != nil {
		t.Fatal(err)
	}
}

func TestListAccessDataObject(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponses([]any{
		msg.QueryResponse{
			RowCount:       2,
			AttributeCount: 2,
			TotalRowCount:  2,
			ContinueIndex:  0,
			SQLResult: []msg.SQLResult{
				{AttributeIndex: 701, ResultLen: 2, Values: []string{testOwn, "read_object"}},
				{AttributeIndex: 703, ResultLen: 2, Values: []string{"1", "2"}},
			},
		},
		msg.QueryResponse{
			RowCount:       1,
			AttributeCount: 6,
			TotalRowCount:  1,
			ContinueIndex:  0,
			SQLResult: []msg.SQLResult{
				{AttributeIndex: 201, ResultLen: 1, Values: []string{"1"}},
				{AttributeIndex: 202, ResultLen: 1, Values: []string{testUsername}},
				{AttributeIndex: 204, ResultLen: 1, Values: []string{testTestZone}},
				{AttributeIndex: 203, ResultLen: 1, Values: []string{testRodsUser}},
				{AttributeIndex: 208, ResultLen: 1, Values: []string{"10000"}},
				{AttributeIndex: 209, ResultLen: 1, Values: []string{"10000"}},
			},
		},
	})

	_, err := testAPI.ListAccess(t.Context(), "/test/test", DataObjectType)
	if err != nil {
		t.Fatal(err)
	}
}

func TestListDataObjectsRootCollection(t *testing.T) {
	testAPI := newAPI()

	one := func(index msg.ColumnNumber, value string) msg.SQLResult {
		return msg.SQLResult{AttributeIndex: index, ResultLen: 1, Values: []string{value}}
	}

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 16,
		TotalRowCount:  1,
		SQLResult: []msg.SQLResult{
			one(401, "1"), one(501, "/"), one(403, "obj_name"), one(500, "1"), one(406, testGeneric),
			one(404, "0"), one(407, "10"), one(411, defaultOwner), one(412, testZoneShort), one(415, testChecksum),
			one(413, "1"), one(409, testResc1), one(410, testPath1), one(422, testDemoRescResc1), one(419, "10000"), one(420, "10000"),
		},
	})

	objs, err := testAPI.ListDataObjectsInCollection(t.Context(), "/")
	if err != nil {
		t.Fatal(err)
	}

	if len(objs) != 1 || objs[0].Path != "/obj_name" {
		t.Fatalf("unexpected objects: %v", objs)
	}
}

func TestDataObjectPrefersGoodReplicas(t *testing.T) {
	obj := &DataObject{Replicas: []Replica{
		{Status: "0", Size: 100, ModifiedAt: time.Unix(500, 0)},
		{Status: "1", Size: 10, ModifiedAt: time.Unix(100, 0)},
		{Status: "1", Size: 20, ModifiedAt: time.Unix(200, 0)},
	}}

	if obj.Size() != 20 {
		t.Errorf("expected size 20, got %d", obj.Size())
	}

	if !obj.ModTime().Equal(time.Unix(200, 0)) {
		t.Errorf("expected mod time 200, got %s", obj.ModTime())
	}

	obj = &DataObject{Replicas: []Replica{
		{Status: "0", Size: 100, ModifiedAt: time.Unix(500, 0)},
		{Status: "2", Size: 10, ModifiedAt: time.Unix(100, 0)},
	}}

	if obj.Size() != 100 || !obj.ModTime().Equal(time.Unix(500, 0)) {
		t.Errorf("expected fallback to all replicas, got %d %s", obj.Size(), obj.ModTime())
	}
}
