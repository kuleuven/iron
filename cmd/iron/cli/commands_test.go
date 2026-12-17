package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kuleuven/iron"
	"github.com/kuleuven/iron/api"
	"github.com/kuleuven/iron/msg"
	"github.com/kuleuven/iron/transfer"
	"github.com/spf13/cobra"
)

func TestVersion(t *testing.T) {
	app := testApp(t)

	cmd := app.Command()
	cmd.SetArgs([]string{versionCommandName})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

var whoamiResponses = []any{
	msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 6,
		TotalRowCount:  1,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 201, ResultLen: 1, Values: []string{"10001"}},
			{AttributeIndex: 202, ResultLen: 1, Values: []string{testRods}},
			{AttributeIndex: 204, ResultLen: 1, Values: []string{testTestZoneName}},
			{AttributeIndex: 203, ResultLen: 1, Values: []string{testRodsAdmin}},
			{AttributeIndex: 208, ResultLen: 1, Values: []string{"10000"}},
			{AttributeIndex: 209, ResultLen: 1, Values: []string{"10000"}},
		},
	},
	msg.QueryResponse{
		RowCount:       2,
		AttributeCount: 1,
		TotalRowCount:  2,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 901, ResultLen: 1, Values: []string{testRods, testPublic}},
		},
	},
}

func TestWhoami(t *testing.T) {
	app := testApp(t)

	app.Workdir = testTestZone

	app.AddResponses(whoamiResponses)

	var buf bytes.Buffer

	cmd := app.Command()
	cmd.SetArgs([]string{"whoami"})
	cmd.SetOut(&buf)

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	out := buf.String()

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	// The remote workdir (testTestZone) and the local workdir (wd) must both be
	// reported alongside the user, zone, type and group memberships.
	for _, want := range []string{testRods, testTestZoneName, testRodsAdmin, testPublic, testTestZone, wd, "Remote workdir", "Local workdir"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected whoami output to contain %q, got:\n%s", want, out)
		}
	}

	// The implicit personal group equal to the user name must be filtered out,
	// leaving only "public" in the (sorted) groups list.
	if strings.Contains(out, testPublic+", "+testRods) {
		t.Errorf("expected personal group %q to be omitted, got:\n%s", testRods, out)
	}
}

func TestMkdir(t *testing.T) {
	app := testApp(t)

	app.AddResponse(msg.EmptyResponse{})

	cmd := app.Command()
	cmd.SetArgs([]string{"mkdir", testTestDir})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestRmdir(t *testing.T) {
	app := testApp(t)

	app.AddResponse(msg.CollectionOperationStat{})

	cmd := app.Command()
	cmd.SetArgs([]string{"rmdir", testTestDir})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestReplicate(t *testing.T) {
	const (
		targetResource = "target"
		secondResource = "second"
	)

	tests := []struct {
		name         string
		targets      []string
		targetStatus string
		trimReplicas bool
		replications int
		trims        int
	}{
		{
			name:         "replicate target without trimming",
			targets:      []string{targetResource},
			targetStatus: "0",
			replications: 1,
		},
		{
			name:         "trim replicas when target is already valid",
			targets:      []string{targetResource},
			targetStatus: "1",
			trimReplicas: true,
			trims:        1,
		},
		{
			name:         "replicate to multiple targets",
			targets:      []string{targetResource, secondResource},
			targetStatus: "0",
			replications: 2,
		},
		{
			name:         "replicate to missing target and trim others",
			targets:      []string{targetResource, secondResource},
			targetStatus: "1",
			trimReplicas: true,
			replications: 1,
			trims:        1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := testApp(t)
			addReplicateResponses(app, targetResource, tt.targetStatus, tt.targets, tt.replications, tt.trims)
			runReplicate(t, app, tt.trimReplicas, tt.targets)
		})
	}
}

func runReplicate(t *testing.T, app *mockApp, trimReplicas bool, targets []string) {
	t.Helper()

	args := []string{"replicate"}
	if trimReplicas {
		args = append(args, "--trim-replicas")
	}

	args = append(args, testTestZoneObj1)
	args = append(args, targets...)

	cmd := app.Command()
	cmd.SetArgs(args)

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	if len(app.Dialog) != 0 {
		t.Fatalf("expected command to consume all responses, %d remain", len(app.Dialog))
	}
}

func addReplicateResponses(app *mockApp, targetResource, targetStatus string, targets []string, replications, trims int) {
	objectResponse := msg.QueryResponse{
		RowCount:       2,
		AttributeCount: 14,
		TotalRowCount:  2,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 401, ResultLen: 2, Values: []string{"1", "1"}},
			{AttributeIndex: 500, ResultLen: 2, Values: []string{"1", "1"}},
			{AttributeIndex: 406, ResultLen: 2, Values: []string{testGeneric, testGeneric}},
			{AttributeIndex: 404, ResultLen: 2, Values: []string{"0", "1"}},
			{AttributeIndex: 407, ResultLen: 2, Values: []string{"1024000", "1024000"}},
			{AttributeIndex: 411, ResultLen: 2, Values: []string{testRods, testRods}},
			{AttributeIndex: 412, ResultLen: 2, Values: []string{testTestZoneName, testTestZoneName}},
			{AttributeIndex: 415, ResultLen: 2, Values: []string{testChecksum, testChecksum}},
			{AttributeIndex: 413, ResultLen: 2, Values: []string{targetStatus, "1"}},
			{AttributeIndex: 409, ResultLen: 2, Values: []string{targetResource, testResc1}},
			{AttributeIndex: 410, ResultLen: 2, Values: []string{testPath1, testPath1 + "2"}},
			{AttributeIndex: 422, ResultLen: 2, Values: []string{targetResource + ";leaf", testResc1}},
			{AttributeIndex: 419, ResultLen: 2, Values: []string{"10000", "10000"}},
			{AttributeIndex: 420, ResultLen: 2, Values: []string{"10000", "10000"}},
		},
	}

	app.AddResponse(objectResponse)

	for _, target := range targets {
		app.AddResponse(msg.QueryResponse{
			RowCount:       1,
			AttributeCount: 11,
			TotalRowCount:  1,
			SQLResult: []msg.SQLResult{
				{AttributeIndex: 301, ResultLen: 1, Values: []string{"1"}},
				{AttributeIndex: 317, ResultLen: 1, Values: []string{"1"}},
				{AttributeIndex: 302, ResultLen: 1, Values: []string{target}},
				{AttributeIndex: 303, ResultLen: 1, Values: []string{testTestZoneName}},
				{AttributeIndex: 304, ResultLen: 1, Values: []string{"posix"}},
				{AttributeIndex: 305, ResultLen: 1, Values: []string{"class"}},
				{AttributeIndex: 306, ResultLen: 1, Values: []string{"server"}},
				{AttributeIndex: 307, ResultLen: 1, Values: []string{"/path/to/resc"}},
				{AttributeIndex: 316, ResultLen: 1, Values: []string{"context string"}},
				{AttributeIndex: 311, ResultLen: 1, Values: []string{"10000"}},
				{AttributeIndex: 312, ResultLen: 1, Values: []string{"10000"}},
			},
		})
	}

	for range replications {
		app.AddResponse(msg.EmptyResponse{})
	}

	if trims == 0 {
		return
	}

	if replications > 0 {
		app.AddResponse(objectResponse)
	}

	for range trims {
		app.AddResponse(msg.EmptyResponse{})
	}
}

func TestClassifyReplicas(t *testing.T) {
	object := &api.DataObject{
		Replicas: []api.Replica{
			{Number: 0, Status: "0", ResourceHierarchy: "target;leaf1"},
			{Number: 1, Status: "1", ResourceHierarchy: "target;leaf2"},
			{Number: 2, Status: "1", ResourceHierarchy: "elsewhere"},
			{Number: 3, Status: "0", ResourceHierarchy: "second"},
		},
	}

	goodReplicas, otherReplicas := classifyReplicas(object, []string{"target", "second"})

	if !reflect.DeepEqual(goodReplicas, map[string][]int{"target": {1}}) {
		t.Errorf("unexpected good replicas: %v", goodReplicas)
	}

	if !slices.Equal(otherReplicas, []int{0, 2, 3}) {
		t.Errorf("expected other replicas [0 2 3], got %v", otherReplicas)
	}
}

func TestUnlock(t *testing.T) {
	app := testApp(t)

	app.Client.API.Admin = true

	app.AddResponse(msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 14,
		TotalRowCount:  1,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 401, ResultLen: 2, Values: []string{"1"}},
			{AttributeIndex: 500, ResultLen: 2, Values: []string{"1"}},
			{AttributeIndex: 406, ResultLen: 2, Values: []string{testGeneric}},
			{AttributeIndex: 404, ResultLen: 2, Values: []string{"2"}},
			{AttributeIndex: 407, ResultLen: 2, Values: []string{"1024000"}},
			{AttributeIndex: 411, ResultLen: 2, Values: []string{testRods}},
			{AttributeIndex: 412, ResultLen: 1, Values: []string{testTestZoneName}},
			{AttributeIndex: 415, ResultLen: 2, Values: []string{testChecksum}},
			{AttributeIndex: 413, ResultLen: 2, Values: []string{intermediateReplicaStatus}},
			{AttributeIndex: 409, ResultLen: 2, Values: []string{"resc"}},
			{AttributeIndex: 410, ResultLen: 2, Values: []string{testPath1}},
			{AttributeIndex: 422, ResultLen: 2, Values: []string{"demoResc;resc"}},
			{AttributeIndex: 419, ResultLen: 2, Values: []string{"10000"}},
			{AttributeIndex: 420, ResultLen: 2, Values: []string{"10000"}},
		},
	})

	app.AddResponse(msg.EmptyResponse{})
	app.AddResponse(msg.EmptyResponse{})

	cmd := app.Command()
	cmd.SetArgs([]string{"--admin", "unlock", "testfile"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

type unlockRecordingConn struct {
	*api.MockConn
	conditions [][]string
}

func (c *unlockRecordingConn) Request(ctx context.Context, number msg.APINumber, request, response any) error {
	if query, ok := request.(*msg.QueryRequest); ok {
		c.conditions = append(c.conditions, slices.Clone(query.Conditions.Values))
	}

	return c.MockConn.Request(ctx, number, request, response)
}

func TestFindLockedObjsEscapesLikePath(t *testing.T) {
	app := testApp(t)
	conn := &unlockRecordingConn{MockConn: app.MockConn}
	app.Client.API.Connect = func(context.Context) (api.Conn, error) { return conn, nil }
	app.AddResponses([]any{msg.QueryResponse{}, msg.QueryResponse{}})

	_, err := app.findLockedObjs(app.Command(), `/zone/a_%\dir`)
	if err != nil {
		t.Fatal(err)
	}

	if len(conn.conditions) != 2 {
		t.Fatalf("got %d queries, want 2", len(conn.conditions))
	}

	if want := `= '/zone/a_%\dir'`; !slices.Contains(conn.conditions[0], want) {
		t.Errorf("exact query conditions = %q, want %q", conn.conditions[0], want)
	}

	if want := `LIKE '/zone/a\_\%\\dir/%'`; !slices.Contains(conn.conditions[1], want) {
		t.Errorf("recursive query conditions = %q, want %q", conn.conditions[1], want)
	}
}

func TestUnlockObjPreservesLockedSiblingReplicas(t *testing.T) {
	app := testApp(t)
	app.Client.API.Admin = true

	addModifyReplicaRequest := func(replicaNumber int, attribute msg.KeyWord, value string) {
		keyVals := msg.SSKeyVal{}
		keyVals.Add(attribute, value)
		keyVals.Add(msg.ADMIN_KW, "")

		app.Add(msg.MOD_DATA_OBJ_META_AN, msg.ModDataObjMetaRequest{
			DataObj: msg.DataObjectInfo{
				ObjPath: testTestPath,
				ReplNum: replicaNumber,
			},
			KeyVals: keyVals,
		}, msg.EmptyResponse{})
	}

	addModifyReplicaRequest(1, dataSizeKW, staleReplicaStatus)
	addModifyReplicaRequest(1, replStatusKW, staleReplicaStatus)
	addModifyReplicaRequest(2, replStatusKW, goodReplicaStatus)
	addModifyReplicaRequest(3, replStatusKW, goodReplicaStatus)

	dataObj := &api.DataObject{
		Path: testTestPath,
		Replicas: []api.Replica{
			{Number: 0, Status: goodReplicaStatus},
			{Number: 1, Status: intermediateReplicaStatus},
			{Number: 2, Status: writeLockedReplicaStatus},
			{Number: 3, Status: readLockedReplicaStatus},
		},
	}

	cmd := app.Command()
	cmd.SetContext(t.Context())

	if err := app.unlockObj(cmd, dataObj); err != nil {
		t.Fatal(err)
	}

	if len(app.Dialog) != 0 {
		t.Errorf("unlock left %d expected replica updates unused", len(app.Dialog))
	}
}

func TestUnlockDir(t *testing.T) {
	app := testApp(t)

	app.Client.API.Admin = true

	app.AddResponses(statResponses[:2])
	app.AddResponse(msg.QueryResponse{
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
			{AttributeIndex: 404, ResultLen: 2, Values: []string{"2", "4"}},
			{AttributeIndex: 407, ResultLen: 2, Values: []string{"1024000", "1024000"}},
			{AttributeIndex: 411, ResultLen: 2, Values: []string{testRods, testRods}},
			{AttributeIndex: 412, ResultLen: 2, Values: []string{testZoneShort, testZoneShort}},
			{AttributeIndex: 415, ResultLen: 2, Values: []string{testChecksum, testChecksum}},
			{AttributeIndex: 413, ResultLen: 2, Values: []string{intermediateReplicaStatus, writeLockedReplicaStatus}},
			{AttributeIndex: 409, ResultLen: 2, Values: []string{testResc1, testResc2}},
			{AttributeIndex: 410, ResultLen: 2, Values: []string{testPath1, "/path2"}},
			{AttributeIndex: 422, ResultLen: 2, Values: []string{testDemoRescResc1, testDemoRescResc2}},
			{AttributeIndex: 419, ResultLen: 2, Values: []string{"10000", "10000"}},
			{AttributeIndex: 420, ResultLen: 2, Values: []string{"10000", "10000"}},
		},
	})
	app.AddResponse(msg.QueryResponse{})

	// Fixes
	for range 3 {
		app.AddResponse(msg.EmptyResponse{})
	}

	cmd := app.Command()
	cmd.SetArgs([]string{"--admin", "unlock", testTestPath})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestTree(t *testing.T) {
	app := testApp(t)

	app.AddResponses(responses)

	app.AddResponse(msg.QueryResponse{})
	app.AddResponse(msg.QueryResponse{})

	cmd := app.Command()
	cmd.SetArgs([]string{"tree", testTestZone})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestList(t *testing.T) {
	app := testApp(t)

	app.AddResponses(responses)

	cmd := app.Command()
	cmd.SetArgs([]string{"ls", testTestZone})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestListExtra(t *testing.T) {
	app := testApp(t)

	app.AddResponses(responses)

	app.AddResponses([]any{
		msg.QueryResponse{
			RowCount:       1,
			AttributeCount: 3,
			TotalRowCount:  1,
			ContinueIndex:  0,
			SQLResult: []msg.SQLResult{
				{AttributeIndex: 711, ResultLen: 2, Values: []string{testOwn}},
				{AttributeIndex: 713, ResultLen: 2, Values: []string{"500"}},
				{AttributeIndex: 500, ResultLen: 2, Values: []string{"1"}},
			},
		},
		msg.QueryResponse{
			RowCount:       1,
			AttributeCount: 6,
			TotalRowCount:  1,
			ContinueIndex:  0,
			SQLResult: []msg.SQLResult{
				{AttributeIndex: 201, ResultLen: 1, Values: []string{"500"}},
				{AttributeIndex: 202, ResultLen: 1, Values: []string{"username"}},
				{AttributeIndex: 204, ResultLen: 1, Values: []string{"testZone"}},
				{AttributeIndex: 203, ResultLen: 1, Values: []string{"rodsuser"}},
				{AttributeIndex: 208, ResultLen: 1, Values: []string{"10000"}},
				{AttributeIndex: 209, ResultLen: 1, Values: []string{"10000"}},
			},
		},
		msg.QueryResponse{},
		msg.QueryResponse{},
		msg.QueryResponse{},
		msg.QueryResponse{},
		msg.QueryResponse{},
	})

	cmd := app.Command()
	cmd.SetArgs([]string{"ls", "--acl", "--meta", testTestZone})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestListJSON(t *testing.T) {
	app := testApp(t)

	app.AddResponses(responses)

	cmd := app.Command()
	cmd.SetArgs([]string{"ls", "--json", testTestZone})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

var statResponses = []any{
	msg.QueryResponse{},
	msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 7,
		TotalRowCount:  1,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 500, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 503, ResultLen: 1, Values: []string{testTestZoneColl}},
			{AttributeIndex: 504, ResultLen: 1, Values: []string{testZoneShort}},
			{AttributeIndex: 508, ResultLen: 1, Values: []string{"10000"}},
			{AttributeIndex: 509, ResultLen: 1, Values: []string{"2024"}},
			{AttributeIndex: 506, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 512, ResultLen: 1, Values: []string{""}},
		},
	},
	msg.QueryResponse{},
	msg.QueryResponse{},
	msg.QueryResponse{},
	msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 1,
		TotalRowCount:  1,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 407, ResultLen: 1, Values: []string{"100"}},
		},
	},
}

func TestStat(t *testing.T) {
	app := testApp(t)

	app.AddResponses(statResponses)

	cmd := app.Command()
	cmd.SetArgs([]string{"stat", testTestZoneColl})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestStatJSON(t *testing.T) {
	app := testApp(t)

	app.AddResponses(statResponses)

	cmd := app.Command()
	cmd.SetArgs([]string{"stat", "--json", testTestZoneColl})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestMv(t *testing.T) {
	app := testApp(t)

	app.AddResponses(statResponses[:2])
	app.AddResponse(msg.EmptyResponse{})

	cmd := app.Command()
	cmd.SetArgs([]string{"mv", testTestZoneColl, "/testzone/coll2"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestRm(t *testing.T) {
	app := testApp(t)

	app.AddResponses(statResponses[:2])
	app.AddResponse(msg.CollectionOperationStat{})

	cmd := app.Command()
	cmd.SetArgs([]string{"rm", testTestZoneColl})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestCopy(t *testing.T) {
	for _, flags := range [][]string{
		nil,
		{"--exclusive"},
		{"--verify-checksum"},
		{"--" + dryrunOption},
		{"--sync-modtime"},
	} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			testCopy(t, flags)
		})
	}
}

func testCopy(t *testing.T, flags []string) {
	t.Helper()

	app := testApp(t)

	record := msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 14,
		TotalRowCount:  1,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 401, ResultLen: 2, Values: []string{"1"}},
			{AttributeIndex: 500, ResultLen: 2, Values: []string{"1"}},
			{AttributeIndex: 406, ResultLen: 2, Values: []string{testGeneric}},
			{AttributeIndex: 404, ResultLen: 2, Values: []string{"0"}},
			{AttributeIndex: 407, ResultLen: 2, Values: []string{"1024000"}},
			{AttributeIndex: 411, ResultLen: 2, Values: []string{testRods}},
			{AttributeIndex: 412, ResultLen: 1, Values: []string{testTestZoneName}},
			{AttributeIndex: 415, ResultLen: 2, Values: []string{testChecksum}},
			{AttributeIndex: 413, ResultLen: 2, Values: []string{""}},
			{AttributeIndex: 409, ResultLen: 2, Values: []string{"resc"}},
			{AttributeIndex: 410, ResultLen: 2, Values: []string{testPath1}},
			{AttributeIndex: 422, ResultLen: 2, Values: []string{"demoResc;resc"}},
			{AttributeIndex: 419, ResultLen: 2, Values: []string{"10000"}},
			{AttributeIndex: 420, ResultLen: 2, Values: []string{"10000"}},
		},
	}
	app.AddResponse(record)
	app.AddResponse(record)

	if !slices.Contains(flags, "--"+dryrunOption) {
		app.AddResponse(msg.EmptyResponse{})
	}

	if slices.Contains(flags, "--sync-modtime") {
		app.Add(msg.TOUCH_APN, msg.TouchDataObjectReplicaRequest{
			Path: "/testzone/coll2/file",
			Options: msg.TouchOptions{
				SecondsSinceEpoch: 10000,
				NoCreate:          true,
			},
		}, msg.EmptyResponse{})
	}

	if slices.Contains(flags, "--verify-checksum") {
		for range 2 {
			app.AddResponse(msg.String{String: testChecksumValue})
		}
	}

	args := append([]string{"cp", "--threads=1"}, flags...)

	cmd := app.Command()
	cmd.SetArgs(append(args, "/testzone/coll/file", "/testzone/coll2/"))

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	if len(app.Dialog) != 0 {
		t.Errorf("expected all dialog to be consumed, %d remaining", len(app.Dialog))
	}
}

func TestTransferFlags(t *testing.T) {
	for _, syncModTime := range []bool{false, true} {
		options := transfer.Options{}
		flags := transfer.Flags{SyncModTime: syncModTime}
		cmd := &cobra.Command{}
		addTransferFlags(cmd, &flags)
		addTransferOptionFlags(cmd, &options)

		if flags.SyncModTime != syncModTime || options.MaxThreads != 5 {
			t.Fatalf("unexpected defaults: %+v, %+v", options, flags)
		}

		if got := strings.Contains(cmd.Flags().Lookup("sync-modtime").Usage, "Disable with --sync-modtime=false."); got != syncModTime {
			t.Errorf("sync-modtime help disable hint = %v, want %v", got, syncModTime)
		}

		if err := cmd.ParseFlags([]string{
			"--exclusive", "--newer", "--delete", "--checksum",
			"--verify-checksum", "--" + dryrunOption, "--sync-modtime=false", "--threads=2",
		}); err != nil {
			t.Fatal(err)
		}

		if !flags.Exclusive || !flags.OnlyIfNewer || !flags.Delete ||
			!flags.CompareChecksums || !flags.IntegrityChecksums || !options.DryRun ||
			flags.SyncModTime || options.MaxThreads != 2 {
			t.Errorf("flags did not update transfer settings: %+v, %+v", options, flags)
		}
	}
}

func TestTransferCommandDefaults(t *testing.T) {
	app := testApp(t)

	for _, cmd := range []*cobra.Command{app.cp(), app.upload(), app.download()} {
		t.Run(cmd.Name(), func(t *testing.T) {
			for _, name := range []string{
				"exclusive", "newer", testDelete, "checksum", "verify-checksum",
				testInclude, testIgnore, "sync-modtime", testThreads, dryrunOption,
			} {
				if cmd.Flags().Lookup(name) == nil {
					t.Errorf("missing flag --%s", name)
				}
			}

			syncModTime, err := cmd.Flags().GetBool("sync-modtime")
			if err != nil {
				t.Fatal(err)
			}

			if syncModTime != (cmd.Name() != "cp") {
				t.Errorf("unexpected sync-modtime default: %v", syncModTime)
			}
		})
	}
}

func TestTransferPatternFlags(t *testing.T) {
	t.Setenv("IRON_INCLUDE", "*.json,*.xml")
	t.Setenv("IRON_IGNORE", "*.tmp,cache")

	app := testApp(t)

	for _, cmd := range []*cobra.Command{app.cp(), app.upload(), app.download()} {
		t.Run(cmd.Name(), func(t *testing.T) {
			for name, want := range map[string][]string{
				testInclude: {"*.json", "*.xml"},
				testIgnore:  {"*.tmp", "cache"},
			} {
				assertPatternFlag(t, cmd, name, want)

				if err := cmd.Flags().Set(name, "*.txt,*.csv"); err != nil {
					t.Fatal(err)
				}

				if err := cmd.Flags().Set(name, "*.log"); err != nil {
					t.Fatal(err)
				}

				assertPatternFlag(t, cmd, name, []string{"*.txt", "*.csv", "*.log"})
			}
		})
	}
}

func assertPatternFlag(t *testing.T, cmd *cobra.Command, name string, want []string) {
	t.Helper()

	got, err := cmd.Flags().GetStringSlice(name)
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("--%s patterns = %v, want %v", name, got, want)
	}
}

func TestTouch(t *testing.T) {
	app := testApp(t)

	app.AddResponse(msg.QueryResponse{})
	app.AddResponse(msg.QueryResponse{})

	app.AddResponse(msg.FileDescriptor(1))
	app.AddResponse(msg.GetDescriptorInfoResponse{
		DataObjectInfo: map[string]any{
			"replica_number":     1,
			"resource_hierarchy": "string",
		},
	})
	app.AddResponse(msg.EmptyResponse{})
	app.AddResponse(msg.EmptyResponse{})

	cmd := app.Command()
	cmd.SetArgs([]string{"touch", testTestZoneObj1})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestChecksum(t *testing.T) {
	app := testApp(t)

	app.AddResponse(msg.String{
		String: testChecksumValue,
	})

	cmd := app.Command()
	cmd.SetArgs([]string{testChecksum, testTestZoneObj1})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestChecksumReplicaZero(t *testing.T) {
	app := testApp(t)

	var keyVals msg.SSKeyVal

	keyVals.Add(msg.REPL_NUM_KW, "0")
	app.Add(msg.DATA_OBJ_CHKSUM_AN, msg.DataObjectRequest{
		Path:    testTestZoneObj1,
		KeyVals: keyVals,
	}, msg.String{String: testChecksumValue})

	cmd := app.Command()
	cmd.SetArgs([]string{testChecksum, testReplicaFlag, "0", testTestZoneObj1})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	if len(app.Dialog) != 0 {
		t.Errorf("expected all dialog to be consumed, %d remaining", len(app.Dialog))
	}
}

func TestChecksumsDoesNotAcceptReplicaFlag(t *testing.T) {
	cmd := testApp(t).checksums()
	cmd.SetArgs([]string{"--compute", testReplicaFlag, "0", testTestZone})

	err := cmd.ExecuteContext(t.Context())
	if err == nil || !strings.Contains(err.Error(), "unknown flag") {
		t.Fatalf("expected --replica to be rejected, got %v", err)
	}
}

func TestReplicaFlagRejectsCollectionTransfers(t *testing.T) {
	t.Run("upload directory", func(t *testing.T) {
		app := testApp(t)
		dir := t.TempDir()
		cmd := app.upload()
		cmd.SetArgs([]string{testReplicaFlag, "0", dir, "/target/"})

		err := cmd.ExecuteContext(t.Context())
		if err == nil || !strings.Contains(err.Error(), "single data object") {
			t.Fatalf("expected single-object restriction, got %v", err)
		}
	})

	for _, name := range []string{testDownloadCommand, "cp"} {
		t.Run(name+" collection", func(t *testing.T) {
			app := testApp(t)
			app.AddResponses([]any{msg.QueryResponse{}, statResponses[1]})

			var cmd *cobra.Command

			target := "/target/"
			if name == testDownloadCommand {
				cmd = app.download()
				target = t.TempDir() + string(os.PathSeparator)
			} else {
				cmd = app.cp()
			}

			cmd.SetArgs([]string{testReplicaFlag, "0", testTestZone, target})

			err := cmd.ExecuteContext(t.Context())
			if err == nil || !strings.Contains(err.Error(), "single data object") {
				t.Fatalf("expected single-object restriction, got %v", err)
			}
		})
	}
}

func TestReplicaDisplayFlagsRemainBoolean(t *testing.T) {
	app := testApp(t)

	for _, cmd := range []*cobra.Command{app.list(), app.stat()} {
		flag := cmd.Flags().Lookup(replicaFlagName)
		if flag == nil || flag.Value.Type() != "bool" {
			t.Errorf("%s --replica display flag type = %v, want bool", cmd.Name(), flag)
		}
	}
}

func TestPWD(t *testing.T) {
	app := testApp(t)

	cmd := app.pwd()

	cmd.SetArgs([]string{})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestLocal(t *testing.T) {
	app := testApp(t)

	cmd := app.local()

	cmd.SetArgs([]string{testPwd})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	cmd.SetArgs([]string{"cd", "."})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	cmd.SetArgs([]string{"ls"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestMetaList(t *testing.T) {
	app := testApp(t)

	app.AddResponses(statResponses[:len(statResponses)-2])

	cmd := app.Command()
	cmd.SetArgs([]string{testMeta, "ls", testTestZoneColl})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestMetaBasicOps(t *testing.T) {
	for _, op := range []string{"add", "rm", "set"} {
		app := testApp(t)

		app.AddResponses(statResponses[:2])
		app.AddResponse(msg.EmptyResponse{})

		cmd := app.Command()
		cmd.SetArgs([]string{testMeta, op, testTestZoneColl, "a", "b"})

		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMetaUnset(t *testing.T) {
	app := testApp(t)

	app.AddResponses(statResponses[:3])
	app.AddResponse(msg.EmptyResponse{})
	app.AddResponse(msg.EmptyResponse{})

	cmd := app.Command()
	cmd.SetArgs([]string{testMeta, "unset", testTestZoneColl, "a"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestCat(t *testing.T) {
	app := testApp(t)

	app.AddResponse(msg.FileDescriptor(1))
	app.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Size:           0,
		Whence:         2,
	}, msg.SeekResponse{
		Offset: 100,
	})
	app.Add(msg.DATA_OBJ_LSEEK_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Size:           0,
		Whence:         0,
	}, msg.SeekResponse{
		Offset: 0o0,
	})
	app.AddBuffer(msg.DATA_OBJ_READ_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Size:           100,
	}, msg.ReadResponse(100), nil, bytes.Repeat([]byte("hello"), 20))
	app.AddResponse(msg.EmptyResponse{})

	cmd := app.Command()
	cmd.SetArgs([]string{"cat", testThreadsFlag, "1", testTestZoneObj1})

	transfer.BufferSize = 200

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestHead(t *testing.T) {
	app := testApp(t)

	app.AddResponse(msg.FileDescriptor(1))
	app.AddBuffer(msg.DATA_OBJ_READ_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Size:           4096,
	}, msg.ReadResponse(120), nil, bytes.Repeat([]byte("hello\n"), 20))
	app.AddResponse(msg.EmptyResponse{})

	cmd := app.Command()
	cmd.SetArgs([]string{"head", testTestZoneObj1})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestSave(t *testing.T) {
	app := testApp(t)

	app.AddResponse(msg.FileDescriptor(1))
	app.AddBuffer(msg.DATA_OBJ_WRITE_AN, msg.OpenedDataObjectRequest{
		FileDescriptor: 1,
		Size:           6,
	}, msg.EmptyResponse{}, []byte("hello\n"), nil)
	app.AddResponse(msg.EmptyResponse{})

	cmd := app.Command()
	cmd.SetArgs([]string{"save", testThreadsFlag, "1", testTestZoneObj1})
	cmd.SetIn(strings.NewReader("hello\n"))

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestCD(t *testing.T) {
	app := testApp(t)

	// mock the workdir store
	app.persistWorkdir = func(_ context.Context, _, _ string) error {
		return nil
	}

	app.AddResponse(statResponses[1])
	app.AddResponse(msg.EmptyResponse{})

	cmd := app.Command()
	cmd.SetArgs([]string{"cd", testTestDir})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestSleep(t *testing.T) {
	app := testApp(t)

	cmd := app.Command()
	cmd.SetArgs([]string{"sleep", "0.1"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestPS(t *testing.T) {
	app := testApp(t)

	app.AddResponse(msg.QueryResponse{
		AttributeCount: 9,
		RowCount:       1,
		ContinueIndex:  -1,
		TotalRowCount:  1,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 1000001, ResultLen: 1, Values: []string{"10"}},
			{AttributeIndex: 1000002, ResultLen: 1, Values: []string{"1764600000"}},
			{AttributeIndex: 1000003, ResultLen: 1, Values: []string{testUser}},
			{AttributeIndex: 1000004, ResultLen: 1, Values: []string{testZoneShort}},
			{AttributeIndex: 1000005, ResultLen: 1, Values: []string{testUser}},
			{AttributeIndex: 1000006, ResultLen: 1, Values: []string{testZoneShort}},
			{AttributeIndex: 1000007, ResultLen: 1, Values: []string{"1.2.3.4"}},
			{AttributeIndex: 1000008, ResultLen: 1, Values: []string{"example.org"}},
			{AttributeIndex: 1000009, ResultLen: 1, Values: []string{"iron"}},
		},
	})

	cmd := app.Command()
	cmd.SetArgs([]string{"ps"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestQuery(t *testing.T) {
	app := testApp(t)

	app.AddResponse(msg.String{
		String: `{"DATA_NAME":{"R_DATA_MAIN":"data_name"}}`,
	})

	app.AddResponse(msg.String{
		String: `[["test", "1"]]`,
	})

	cmd := app.Command()

	cmd.SetArgs([]string{"query"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	cmd.SetArgs([]string{"query", "SELECT DATA_NAME, DATA_SIZE"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

var tokenizeTests = []struct {
	name     string
	query    string
	expected []string
}{
	{
		name:     "simple spaces",
		query:    "SELECT col1 col2 col3",
		expected: []string{testSelect, testCol1, testCol2, testCol3},
	},
	{
		name:     "commas without parentheses",
		query:    "col1,col2,col3",
		expected: []string{testCol1, testCol2, testCol3},
	},
	{
		name:     "mixed spaces and commas",
		query:    "SELECT col1, col2, col3",
		expected: []string{testSelect, testCol1, testCol2, testCol3},
	},
	{
		name:     "parentheses preserve contents",
		query:    "SELECT func(col1, col2) col3",
		expected: []string{testSelect, "func(col1, col2)", testCol3},
	},
	{
		name:     "nested parentheses",
		query:    "SELECT func(nested(a, b), c) col3",
		expected: []string{testSelect, "func(nested(a, b), c)", testCol3},
	},
	{
		name:     "empty string",
		query:    "",
		expected: []string{},
	},
	{
		name:     "single token",
		query:    testSelect,
		expected: []string{testSelect},
	},
	{
		name:     "only spaces",
		query:    "   ",
		expected: []string{},
	},
	{
		name:     "complex query",
		query:    "SELECT DISTINCT col1, func(col2, col3) WHERE col4",
		expected: []string{testSelect, "DISTINCT", testCol1, "func(col2, col3)", "WHERE", "col4"},
	},
}

func TestTokenize(t *testing.T) {
	for _, tt := range tokenizeTests {
		t.Run(tt.name, func(t *testing.T) {
			result := tokenize(tt.query)

			if len(result) != len(tt.expected) {
				t.Fatalf("expected %d tokens, got %d\nexpected: %v\ngot: %v",
					len(tt.expected), len(result), tt.expected, result)
			}

			for i := range result {
				if result[i] != tt.expected[i] {
					t.Errorf("token %d: expected %q, got %q", i, tt.expected[i], result[i])
				}
			}
		})
	}
}

var guessColumnsTests = []struct {
	name     string
	query    string
	expected []string
}{
	{
		name:     "simple select",
		query:    "SELECT col1",
		expected: []string{testCol1},
	},
	{
		name:     "select multiple columns",
		query:    "SELECT col1 col2 col3",
		expected: []string{testCol1, testCol2, testCol3},
	},
	{
		name:     "select distinct",
		query:    "SELECT DISTINCT col1 col2",
		expected: []string{testCol1, testCol2},
	},
	{
		name:     "comma separated columns",
		query:    "SELECT col1,col2,col3",
		expected: []string{testCol1, testCol2, testCol3},
	},
	{
		name:     "stops at WHERE",
		query:    "SELECT col1 col2 WHERE col3",
		expected: []string{testCol1, testCol2},
	},
	{
		name:     "stops at GROUP",
		query:    "SELECT col1 col2 GROUP BY col3",
		expected: []string{testCol1, testCol2},
	},
	{
		name:     "stops at ORDER",
		query:    "SELECT col1 col2 ORDER BY col3",
		expected: []string{testCol1, testCol2},
	},
	{
		name:     "stops at LIMIT",
		query:    "SELECT col1 col2 LIMIT 10",
		expected: []string{testCol1, testCol2},
	},
	{
		name:     "stops at OFFSET",
		query:    "SELECT col1 col2 OFFSET 5",
		expected: []string{testCol1, testCol2},
	},
	{
		name:     "function with parentheses",
		query:    "SELECT func(col1, col2) col3",
		expected: []string{"func(col1, col2)", testCol3},
	},
	{
		name:     "mixed commas in tokens",
		query:    "SELECT col1, col2, col3",
		expected: []string{testCol1, testCol2, testCol3},
	},
	{
		name:     "empty query",
		query:    "",
		expected: []string{},
	},
	{
		name:     "only keywords",
		query:    "SELECT DISTINCT",
		expected: []string{},
	},
	{
		name:     "case insensitive keywords",
		query:    "select col1 where col2",
		expected: []string{testCol1},
	},
	{
		name:     "trailing commas",
		query:    "SELECT col1,col2,",
		expected: []string{testCol1, testCol2},
	},
}

func TestGuessColumns(t *testing.T) {
	for _, tt := range guessColumnsTests {
		t.Run(tt.name, func(t *testing.T) {
			result := guessColumns(tt.query)

			if len(result) != len(tt.expected) {
				t.Fatalf("expected %d columns, got %d\nexpected: %v\ngot: %v",
					len(tt.expected), len(result), tt.expected, result)
			}

			for i := range result {
				if result[i] != tt.expected[i] {
					t.Errorf("column %d: expected %q, got %q", i, tt.expected[i], result[i])
				}
			}
		})
	}
}

func TestLocalPathEndsWithSeparator(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/foo/", true},
		{"/foo", false},
		{"", false},
		{"plain", false},
	}

	for _, tt := range tests {
		if got := localPathEndsWithSeparator(tt.path); got != tt.want {
			t.Errorf("localPathEndsWithSeparator(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

func TestHiddenColumnsSelectionDoesNotModifyDefaults(t *testing.T) {
	defaults := []string{"a", "b", "c"}

	if got := hiddenColumnsSelection([]string{"-b"}, defaults); !reflect.DeepEqual(got, []string{"a", "c"}) {
		t.Fatalf("unexpected selection %v", got)
	}

	if !reflect.DeepEqual(defaults, []string{"a", "b", "c"}) {
		t.Fatalf("defaults were modified: %v", defaults)
	}
}

func TestHiddenColumnsSelection(t *testing.T) {
	defaults := []string{"a", "b", "c"}

	tests := []struct {
		name    string
		columns []string
		want    []string
	}{
		{"no changes", nil, []string{"a", "b", "c"}},
		{"add", []string{"+d"}, []string{"a", "b", "c", "d"}},
		{"remove", []string{"-b"}, []string{"a", "c"}},
		{"add and remove", []string{"-a", "+x"}, []string{"b", "c", "x"}},
		{"remove unknown", []string{"-unknown"}, []string{"a", "b", "c"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := append([]string(nil), defaults...)
			got := hiddenColumnsSelection(tt.columns, input)

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("hiddenColumnsSelection(%v, %v) = %v, want %v", tt.columns, defaults, got, tt.want)
			}
		})
	}
}

type capturingPrinter struct {
	names []string
}

func (c *capturingPrinter) Setup(_, _, _ bool)              {}
func (c *capturingPrinter) Print(name string, _ api.Record) { c.names = append(c.names, name) }
func (c *capturingPrinter) Flush()                          {}

func TestFindFunc(t *testing.T) {
	captured := &capturingPrinter{}

	fn := findFunc(captured)

	if err := fn("/a", nil, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	boom := errors.New("boom")
	if fn("/x", nil, boom) != boom {
		t.Errorf("expected propagated error %v", boom)
	}

	if len(captured.names) != 1 || captured.names[0] != "/a" {
		t.Errorf("captured.names = %v, want [/a]", captured.names)
	}
}

func TestHostPort(t *testing.T) {
	tests := []struct {
		name string
		host string
		port int
		want string
	}{
		{name: "host and port", host: testExampleHost, port: 1247, want: testExampleHost + ":1247"},
		{name: "host without port", host: testExampleHost, want: testExampleHost},
		{name: "port without host", port: 1247, want: ""},
		{name: "empty", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hostPort(tt.host, tt.port); got != tt.want {
				t.Errorf("hostPort(%q, %d) = %q, want %q", tt.host, tt.port, got, tt.want)
			}
		})
	}
}

func TestWhoamiRows(t *testing.T) {
	app := testApp(t)

	client, err := iron.New(t.Context(), iron.Env{
		Zone:            testTempZone,
		ProxyUsername:   "proxy",
		ProxyZone:       "proxyZone",
		Host:            testExampleHost,
		Port:            1247,
		AuthScheme:      "native",
		DefaultResource: "demoResc",
	}, iron.Option{
		HandshakeFunc: func(context.Context) (iron.Conn, error) {
			return app.mockConn, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	defer client.Close()

	app.Client = client
	app.Workdir = "/remote/workdir"
	app.Environment = defaultEnvironment

	createdAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	rows := app.whoamiRows(&api.User{
		ID:        42,
		Name:      testAlice,
		Zone:      testTempZone,
		Type:      testRodsUser,
		CreatedAt: createdAt,
	}, []string{"public", "research"}, "/local/workdir")

	want := [][2]string{
		{"Environment", defaultEnvironment},
		{"User", testAlice},
		{"Zone", testTempZone},
		{"ID", "42"},
		{"Type", testRodsUser},
		{"Proxy user", "proxy#proxyZone"},
		{"Host", testExampleHost + ":1247"},
		{"Authentication", "native"},
		{"Default resource", "demoResc"},
		{"Remote workdir", "/remote/workdir"},
		{"Local workdir", "/local/workdir"},
		{"Created", createdAt.Format(time.RFC3339)},
		{"Groups", "public, research"},
	}

	if !reflect.DeepEqual(rows, want) {
		t.Errorf("whoamiRows() = %#v, want %#v", rows, want)
	}
}

func TestPrintQueryResultsNoColumns(t *testing.T) {
	cmd := &cobra.Command{}

	if err := printQueryResults(cmd, []string{"select"}, nil); !errors.Is(err, errNoQueryColumns) {
		t.Fatalf("expected errNoQueryColumns, got %v", err)
	}
}

func TestToMapDataObjectWithoutReplicas(t *testing.T) {
	record := &fakeRecord{name: "object", sys: &api.DataObject{ID: 1}}

	if got := toMap("object", record); got == nil {
		t.Fatal("expected a map")
	}
}
