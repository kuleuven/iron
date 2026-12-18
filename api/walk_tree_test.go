//nolint:goconst
package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/kuleuven/iron/msg"
)

// treeConn is a minimal fake iRODS server that serves a static tree of
// collections and data objects, answering the queries used by Walk.
type treeConn struct {
	ids       map[string]int64    // collection path -> id
	objects   map[string][]string // collection path -> data object names
	queries   int
	maxIn     int
	emptyIn   bool
	notInTree bool
}

func newTreeConn(collections []string, objects map[string][]string) *treeConn {
	c := &treeConn{ids: map[string]int64{}, objects: objects}

	for i, p := range collections {
		c.ids[p] = int64(i + 1)
	}

	return c
}

func (c *treeConn) ClientSignature() string { return "" }
func (c *treeConn) NativePassword() string  { return "" }
func (c *treeConn) Close() error            { return nil }

func (c *treeConn) RegisterCloseHandler(func() error) context.CancelFunc {
	return func() {}
}

func (c *treeConn) Request(ctx context.Context, apiNumber msg.APINumber, request, response any) error {
	return c.RequestWithBuffers(ctx, apiNumber, request, response, nil, nil)
}

func parseCondition(value string) []string {
	if after, ok := strings.CutPrefix(value, "in ("); ok {
		inner := strings.TrimSuffix(after, ")")
		if inner == "" {
			return nil
		}

		return strings.Split(strings.Trim(inner, "'"), "','")
	}

	if _, rest, ok := strings.Cut(value, " '"); ok {
		return []string{strings.TrimSuffix(rest, "'")}
	}

	return []string{value}
}

func (c *treeConn) RequestWithBuffers(_ context.Context, _ msg.APINumber, request, response any, _, _ []byte) error {
	req := request.(*msg.QueryRequest)   //nolint:forcetypeassert
	out := response.(*msg.QueryResponse) //nolint:forcetypeassert

	c.queries++

	conds := map[int]string{}

	for i, k := range req.Conditions.Keys {
		conds[k] = req.Conditions.Values[i]

		if req.Conditions.Values[i] == "in ()" {
			c.emptyIn = true

			return errors.New("empty in condition")
		}

		if strings.HasPrefix(req.Conditions.Values[i], "in (") {
			c.maxIn = max(c.maxIn, len(parseCondition(req.Conditions.Values[i])))
		}
	}

	var rows []map[msg.ColumnNumber]string

	switch msg.ColumnNumber(req.Selects.Keys[0]) { //nolint:exhaustive
	case msg.ICAT_COLUMN_COLL_ID:
		rows = c.collectionRows(conds)
	case msg.ICAT_COLUMN_D_DATA_ID:
		rows = c.objectRows(conds)
	default:
		c.notInTree = true
	}

	if len(rows) == 0 {
		return &msg.IRODSError{Code: msg.CAT_NO_ROWS_FOUND}
	}

	*out = msg.QueryResponse{RowCount: len(rows), AttributeCount: len(req.Selects.Keys), TotalRowCount: len(rows)}

	for _, k := range req.Selects.Keys {
		res := msg.SQLResult{AttributeIndex: msg.ColumnNumber(k), ResultLen: len(rows)}

		for _, row := range rows {
			res.Values = append(res.Values, row[msg.ColumnNumber(k)])
		}

		out.SQLResult = append(out.SQLResult, res)
	}

	return nil
}

func (c *treeConn) collectionRows(conds map[int]string) []map[msg.ColumnNumber]string {
	row := func(p string) map[msg.ColumnNumber]string {
		return map[msg.ColumnNumber]string{
			msg.ICAT_COLUMN_COLL_ID:          strconv.FormatInt(c.ids[p], 10),
			msg.ICAT_COLUMN_COLL_NAME:        p,
			msg.ICAT_COLUMN_COLL_OWNER_NAME:  "owner",
			msg.ICAT_COLUMN_COLL_OWNER_ZONE:  "zone",
			msg.ICAT_COLUMN_COLL_CREATE_TIME: "10000",
			msg.ICAT_COLUMN_COLL_MODIFY_TIME: "10000",
			msg.ICAT_COLUMN_COLL_INHERITANCE: "0",
			msg.ICAT_COLUMN_COLL_INFO2:       "",
		}
	}

	if v, ok := conds[msg.ICAT_COLUMN_COLL_NAME.Int()]; ok && strings.HasPrefix(v, "= ") {
		name := parseCondition(v)[0]
		if _, ok := c.ids[name]; ok {
			return []map[msg.ColumnNumber]string{row(name)}
		}

		return nil
	}

	var paths []string

	for p := range c.ids {
		paths = append(paths, p)
	}

	sort.Strings(paths)

	parents := parseCondition(conds[msg.ICAT_COLUMN_COLL_PARENT_NAME.Int()])

	var rows []map[msg.ColumnNumber]string

	for _, p := range paths {
		parent, _ := Split(p)
		if p != "/" && slices.Contains(parents, parent) {
			rows = append(rows, row(p))
		}
	}

	return rows
}

func (c *treeConn) objectRows(conds map[int]string) []map[msg.ColumnNumber]string {
	var rows []map[msg.ColumnNumber]string

	for _, id := range parseCondition(conds[msg.ICAT_COLUMN_D_COLL_ID.Int()]) {
		for p, cid := range c.ids {
			if strconv.FormatInt(cid, 10) != id {
				continue
			}

			for i, name := range c.objects[p] {
				rows = append(rows, map[msg.ColumnNumber]string{
					msg.ICAT_COLUMN_D_DATA_ID:       fmt.Sprintf("%d", 1000*cid+int64(i)),
					msg.ICAT_COLUMN_DATA_NAME:       name,
					msg.ICAT_COLUMN_D_COLL_ID:       id,
					msg.ICAT_COLUMN_DATA_TYPE_NAME:  "generic",
					msg.ICAT_COLUMN_DATA_REPL_NUM:   "0",
					msg.ICAT_COLUMN_DATA_SIZE:       "10",
					msg.ICAT_COLUMN_D_OWNER_NAME:    "owner",
					msg.ICAT_COLUMN_D_OWNER_ZONE:    "zone",
					msg.ICAT_COLUMN_D_DATA_CHECKSUM: "",
					msg.ICAT_COLUMN_D_REPL_STATUS:   "1",
					msg.ICAT_COLUMN_D_RESC_NAME:     "resc",
					msg.ICAT_COLUMN_D_DATA_PATH:     "/phys/" + name,
					msg.ICAT_COLUMN_D_RESC_HIER:     "resc",
					msg.ICAT_COLUMN_D_CREATE_TIME:   "10000",
					msg.ICAT_COLUMN_D_MODIFY_TIME:   "10000",
				})
			}
		}
	}

	return rows
}

// newTestTree creates /z with n children c000.., each with two subcollections and two objects.
func newTestTree(n int) (*treeConn, []string) {
	colls := []string{"/z"}
	objects := map[string][]string{"/z": {"root.txt"}}

	for i := range n {
		c := fmt.Sprintf("/z/c%03d", i)
		colls = append(colls, c, c+"/a", c+"/b")
		objects[c] = []string{"f1", "f2"}
		objects[c+"/b"] = []string{"g"}
	}

	slices.Sort(colls)

	var all []string

	all = append(all, colls...)

	for p, names := range objects {
		for _, name := range names {
			all = append(all, p+"/"+name)
		}
	}

	slices.Sort(all)

	return newTreeConn(colls, objects), all
}

func newTreeAPI(conn *treeConn) *API {
	return &API{
		Username: "testuser",
		Zone:     "zone",
		Connect: func(context.Context) (Conn, error) {
			return conn, nil
		},
	}
}

func setMaxBatchLength(t *testing.T, n int) {
	t.Helper()

	old := maxBatchLength
	maxBatchLength = n

	t.Cleanup(func() { maxBatchLength = old })
}

var walkModes = []struct {
	name string
	opts []WalkOption
}{
	{"default", nil},
	{"breadthfirst", []WalkOption{BreadthFirst}},
	{"lexographical", []WalkOption{LexographicalOrder}},
	{"noskip", []WalkOption{LexographicalOrder, NoSkip}},
}

var batchSizes = []struct {
	name string
	max  int
}{
	{"single", 14000},
	{"multibatch", 40},
	{"tiny", 1},
}

func TestWalkTreeAllModes(t *testing.T) {
	for _, mode := range walkModes {
		for _, bs := range batchSizes {
			t.Run(mode.name+"/"+bs.name, func(t *testing.T) {
				setMaxBatchLength(t, bs.max)

				conn, all := newTestTree(12)

				var visited []string

				err := newTreeAPI(conn).Walk(t.Context(), "/z", func(path string, _ Record, err error) error {
					visited = append(visited, path)

					return err
				}, mode.opts...)
				if err != nil {
					t.Fatal(err)
				}

				if conn.emptyIn {
					t.Fatal("empty in condition issued")
				}

				got := slices.Clone(visited)

				slices.Sort(got)

				if !slices.Equal(got, all) {
					t.Fatalf("unexpected visited paths:\n%v\nexpected:\n%v", got, all)
				}

				if slices.Contains(mode.opts, LexographicalOrder) && !slices.IsSortedFunc(visited, ComparePaths) {
					t.Fatalf("not in lexographical order: %v", visited)
				}
			})
		}
	}
}

func testWalkTreeSkipAll(t *testing.T, mode struct {
	name string
	opts []WalkOption
}, bs struct {
	name string
	max  int
}, stopAt string,
) {
	setMaxBatchLength(t, bs.max)

	conn, _ := newTestTree(12)

	var after bool

	err := newTreeAPI(conn).Walk(t.Context(), "/z", func(path string, _ Record, err error) error {
		if after {
			t.Errorf("walk function called for %s after SkipAll", path)
		}

		if path == stopAt {
			after = true

			return SkipAll
		}

		return err
	}, mode.opts...)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	if !after {
		t.Fatal("stop path not visited")
	}
}

func TestWalkTreeSkipAll(t *testing.T) {
	for _, mode := range walkModes {
		for _, bs := range batchSizes {
			for _, stopAt := range []string{"/z", "/z/c003", "/z/c005/a", "/z/c007/f1", "/z/c011/b/g"} {
				t.Run(mode.name+"/"+bs.name+"/"+stopAt, func(t *testing.T) {
					testWalkTreeSkipAll(t, mode, bs, stopAt)
				})
			}
		}
	}
}

func TestWalkTreeSkipAllOnError(t *testing.T) {
	for _, mode := range walkModes {
		t.Run(mode.name, func(t *testing.T) {
			conn, _ := newTestTree(3)
			conn.ids["/z/bad"] = 99
			conn.maxIn = 0

			calls := 0

			err := newTreeAPI(conn).Walk(t.Context(), "/nonexistent", func(path string, _ Record, err error) error {
				calls++

				if err == nil {
					t.Error("expected error")
				}

				return SkipAll
			}, mode.opts...)
			if err != nil {
				t.Fatal(err)
			}

			if calls != 1 {
				t.Fatalf("expected 1 call, got %d", calls)
			}
		})
	}
}

func TestWalkTreeNoSkip(t *testing.T) {
	for _, bs := range batchSizes {
		for _, skip := range []error{SkipDir, SkipSubDirs} {
			for _, at := range []string{"/z", "/z/c002", "/z/c010/b"} {
				t.Run(bs.name+"/"+skip.Error()+"/"+at, func(t *testing.T) {
					setMaxBatchLength(t, bs.max)

					conn, _ := newTestTree(12)

					err := newTreeAPI(conn).Walk(t.Context(), "/z", func(path string, _ Record, err error) error {
						if path == at {
							return skip
						}

						return err
					}, LexographicalOrder, NoSkip)
					if !errors.Is(err, ErrSkipNotAllowed) {
						t.Fatalf("expected ErrSkipNotAllowed, got %v", err)
					}
				})
			}
		}
	}
}

func TestMakeCollectionBatches(t *testing.T) {
	setMaxBatchLength(t, 20)

	parents := []Collection{
		{Path: "/a/b"},
		{Path: "/a/this/path/is/longer/than/the/limit"},
		{Path: "/a/q'uote"},
		{Path: "/a/c"},
		{Path: "/a/d"},
		{Path: "/a/e"},
	}

	batches := makeCollectionBatches(parents)

	var total int

	for _, batch := range batches {
		if len(batch) == 0 {
			t.Fatal("empty batch")
		}

		total += len(batch)
	}

	if total != len(parents) {
		t.Fatalf("expected %d collections, got %d", len(parents), total)
	}

	if len(batches[1]) != 1 || batches[1][0].Path != parents[1].Path {
		t.Fatalf("long path should have its own batch: %v", batches)
	}

	// The long path is first in an empty batch situation
	batches = makeCollectionBatches(parents[1:2])
	if len(batches) != 1 || len(batches[0]) != 1 {
		t.Fatalf("unexpected batches: %v", batches)
	}

	if len(makeCollectionBatches(nil)) != 0 {
		t.Fatal("expected no batches")
	}
}
