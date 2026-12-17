package api

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/kuleuven/iron/msg"
)

func TestEscapeLike(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"", ""},
		{"plain/path", "plain/path"},
		{"100%_done", `100\%\_done`},
		{`a\%_b\`, `a\\\%\_b\\`},
		{"café", "café"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got := EscapeLike(tt.input); got != tt.want {
				t.Errorf("EscapeLike(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestQuery(t *testing.T) {
	resp := msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 6,
		TotalRowCount:  1,
		ContinueIndex:  1,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 500, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 501, ResultLen: 1, Values: []string{testCollName}},
			{AttributeIndex: 508, ResultLen: 1, Values: []string{"10000"}},
			{AttributeIndex: 404, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 998, ResultLen: 1, Values: []string{"5.5"}},
			{AttributeIndex: 999, ResultLen: 1, Values: []string{"0"}},
		},
	}

	testAPI := newAPI()

	testAPI.AddResponses([]any{resp, resp})

	resp.ContinueIndex = 0

	testAPI.AddResponse(resp)

	results := testAPI.AsAdmin().Query(msg.ICAT_COLUMN_COLL_ID, msg.ICAT_COLUMN_COLL_NAME, msg.ICAT_COLUMN_COLL_CREATE_TIME, msg.ICAT_COLUMN_DATA_REPL_NUM, msg.ColumnNumber(998), msg.ColumnNumber(999)).With(Equal(msg.ICAT_COLUMN_COLL_ID, 1)).Limit(2).Execute(t.Context())

	var items int

	for results.Next() {
		var (
			collID   int64
			collName string
			collTime time.Time
			uintr    uint16
			floatr   float64
			boolr    bool
		)

		if err := results.Scan(&collID, &collName, &collTime, &uintr, &floatr, &boolr); err != nil {
			t.Fatal(err)
		}

		if err := results.Scan(&collID, &collName, &collTime, &uintr, &floatr, &boolr, &boolr); err != ErrAttributeOutOfBound {
			t.Fatalf("expected %s, got %v", ErrAttributeOutOfBound, err)
		}

		items++
	}

	if err := results.Err(); err != nil {
		t.Fatal(err)
	}

	if items != 2 {
		t.Fatalf("expected 1 item, got %d", items)
	}

	if err := results.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestParseTime(t *testing.T) {
	_, err := parseTime("9999")
	if err != nil {
		t.Fatal(err)
	}

	_, err = parseTime("bad")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestQueryRow(t *testing.T) {
	testAPI := newAPI()

	testAPI.AddResponse(msg.QueryResponse{
		RowCount:       1,
		AttributeCount: 6,
		TotalRowCount:  1,
		ContinueIndex:  0,
		SQLResult: []msg.SQLResult{
			{AttributeIndex: 500, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 501, ResultLen: 1, Values: []string{testCollName}},
			{AttributeIndex: 508, ResultLen: 1, Values: []string{"10000"}},
			{AttributeIndex: 404, ResultLen: 1, Values: []string{"1"}},
			{AttributeIndex: 998, ResultLen: 1, Values: []string{"5.5"}},
			{AttributeIndex: 999, ResultLen: 1, Values: []string{"0"}},
		},
	})

	results := testAPI.QueryRow(msg.ICAT_COLUMN_COLL_ID, msg.ICAT_COLUMN_COLL_NAME, msg.ICAT_COLUMN_COLL_CREATE_TIME, msg.ICAT_COLUMN_DATA_REPL_NUM, msg.ColumnNumber(998), msg.ColumnNumber(999)).Where(msg.ICAT_COLUMN_COLL_ID, "= '1'").Execute(t.Context())

	var (
		collID   int64
		collName string
		collTime time.Time
		uintr    uint16
		floatr   float64
		boolr    bool
	)

	if err := results.Scan(&collID, &collName, &collTime, &uintr, &floatr, &boolr); err != nil {
		t.Fatal(err)
	}
}

type funcConn struct {
	handler  func(req *msg.QueryRequest, resp *msg.QueryResponse) error
	requests []msg.QueryRequest
	closeErr error
}

func (c *funcConn) ClientSignature() string { return "" }
func (c *funcConn) NativePassword() string  { return "" }
func (c *funcConn) Close() error            { return c.closeErr }

func (c *funcConn) RegisterCloseHandler(func() error) context.CancelFunc {
	return func() {}
}

func (c *funcConn) Request(_ context.Context, _ msg.APINumber, request, response any) error {
	req := request.(*msg.QueryRequest)    //nolint:forcetypeassert
	resp := response.(*msg.QueryResponse) //nolint:forcetypeassert

	c.requests = append(c.requests, *req)

	return c.handler(req, resp)
}

func (c *funcConn) RequestWithBuffers(ctx context.Context, apiNumber msg.APINumber, request, response any, _, _ []byte) error {
	return c.Request(ctx, apiNumber, request, response)
}

func newFuncAPI(conn *funcConn) *API {
	return &API{
		Connect: func(context.Context) (Conn, error) { return conn, nil },
	}
}

func pageResponse(rows, continueIndex int) msg.QueryResponse {
	values := make([]string, rows)
	for i := range values {
		values[i] = "1"
	}

	return msg.QueryResponse{
		RowCount:       rows,
		AttributeCount: 1,
		TotalRowCount:  rows,
		ContinueIndex:  continueIndex,
		SQLResult:      []msg.SQLResult{{AttributeIndex: msg.ICAT_COLUMN_COLL_ID, ResultLen: rows, Values: values}},
	}
}

func TestResultCloseReportsCursorError(t *testing.T) {
	closeErr := errors.New("close failed")

	conn := &funcConn{handler: func(req *msg.QueryRequest, resp *msg.QueryResponse) error {
		if req.ContinueIndex > 0 {
			return closeErr
		}

		*resp = pageResponse(2, 7)

		return nil
	}}

	results := newFuncAPI(conn).Query(msg.ICAT_COLUMN_COLL_ID).Limit(1).Execute(t.Context())

	n := 0

	for results.Next() {
		n++
	}

	if n != 1 {
		t.Fatalf("expected 1 row, got %d", n)
	}

	if err := results.Err(); err != nil {
		t.Fatalf("iteration error should be unaffected, got %v", err)
	}

	if err := results.Close(); !errors.Is(err, closeErr) {
		t.Fatalf("expected close error, got %v", err)
	}

	if err := results.Close(); !errors.Is(err, closeErr) {
		t.Fatalf("expected close error on second close, got %v", err)
	}
}

func TestResultCloseKeepsIterationError(t *testing.T) {
	pageErr := errors.New("page failed")

	conn := &funcConn{handler: func(req *msg.QueryRequest, resp *msg.QueryResponse) error {
		if req.ContinueIndex > 0 {
			return pageErr
		}

		*resp = pageResponse(1, 7)

		return nil
	}}

	results := newFuncAPI(conn).Query(msg.ICAT_COLUMN_COLL_ID).Execute(t.Context())

	for results.Next() {
	}

	if err := results.Close(); err != nil {
		t.Fatalf("unexpected close error: %v", err)
	}

	if err := results.Err(); !errors.Is(err, pageErr) {
		t.Fatalf("expected iteration error, got %v", err)
	}
}

func TestResultLimitPages(t *testing.T) {
	conn := &funcConn{handler: func(req *msg.QueryRequest, resp *msg.QueryResponse) error {
		switch req.ContinueIndex {
		case 0:
			*resp = pageResponse(3, 7)
		default:
			*resp = pageResponse(min(req.MaxRows, 3), 0)
		}

		return nil
	}}

	q := newFuncAPI(conn).Query(msg.ICAT_COLUMN_COLL_ID)
	q.maxRows = 3

	results := q.Limit(5).Execute(t.Context())

	n := 0

	for results.Next() {
		n++
	}

	if n != 5 {
		t.Fatalf("expected 5 rows, got %d", n)
	}

	if len(conn.requests) < 2 || conn.requests[1].MaxRows != 2 {
		t.Fatalf("expected second page to be limited to 2 rows, got %v", conn.requests)
	}
}

func TestResultUnlimitedPages(t *testing.T) {
	conn := &funcConn{handler: func(req *msg.QueryRequest, resp *msg.QueryResponse) error {
		if req.ContinueIndex == 0 {
			*resp = pageResponse(3, 7)
		} else {
			*resp = pageResponse(2, 0)
		}

		return nil
	}}

	results := newFuncAPI(conn).Query(msg.ICAT_COLUMN_COLL_ID).Execute(t.Context())

	n := 0

	for results.Next() {
		n++
	}

	if n != 5 {
		t.Fatalf("expected 5 rows, got %d", n)
	}

	if results.Query.resultLimit != 0 {
		t.Fatalf("limit of unlimited query should stay 0, got %d", results.Query.resultLimit)
	}

	if conn.requests[1].MaxRows != 500 {
		t.Fatalf("unexpected max rows %d", conn.requests[1].MaxRows)
	}
}

func TestScanDoesNotPanic(t *testing.T) {
	conn := &funcConn{handler: func(_ *msg.QueryRequest, resp *msg.QueryResponse) error {
		*resp = pageResponse(1, 0)

		return nil
	}}

	results := newFuncAPI(conn).Query(msg.ICAT_COLUMN_COLL_ID).Execute(t.Context())

	defer results.Close()

	if !results.Next() {
		t.Fatal("expected row")
	}

	var a, b int

	if err := results.Scan(&a, &b); !errors.Is(err, ErrAttributeOutOfBound) {
		t.Fatalf("expected ErrAttributeOutOfBound, got %v", err)
	}

	if err := results.Scan(nil); !errors.Is(err, ErrInvalidDestination) {
		t.Fatalf("expected ErrInvalidDestination, got %v", err)
	}

	if err := results.Scan(a); !errors.Is(err, ErrInvalidDestination) {
		t.Fatalf("expected ErrInvalidDestination, got %v", err)
	}

	var nilPtr *int

	if err := results.Scan(nilPtr); !errors.Is(err, ErrInvalidDestination) {
		t.Fatalf("expected ErrInvalidDestination, got %v", err)
	}

	if err := results.Scan(&a); err != nil {
		t.Fatal(err)
	}

	row := newFuncAPI(conn).QueryRow(msg.ICAT_COLUMN_COLL_ID).Execute(t.Context())

	if err := row.Scan(&a, &b); !errors.Is(err, ErrAttributeOutOfBound) {
		t.Fatalf("expected ErrAttributeOutOfBound, got %v", err)
	}

	if err := row.Scan(nil); !errors.Is(err, ErrInvalidDestination) {
		t.Fatalf("expected ErrInvalidDestination, got %v", err)
	}
}

func TestResultColumnsNilResult(t *testing.T) {
	failed := &API{Connect: func(context.Context) (Conn, error) { return nil, errors.New("no connection") }}

	results := failed.Query(msg.ICAT_COLUMN_COLL_ID).Execute(t.Context())

	if cols := results.Columns(); len(cols) != 0 {
		t.Fatalf("expected no columns, got %v", cols)
	}

	if err := results.Scan(new(int)); err == nil {
		t.Fatal("expected error")
	}
}

func buildConditions(q PreparedQuery) msg.ISKeyVal {
	r := &Result{Query: q}
	r.Query.api = &API{}
	r.buildQuery()

	return r.query.Conditions
}

func TestPreparedQueryConditionsNotShared(t *testing.T) {
	base := newAPI().Query(msg.ICAT_COLUMN_COLL_ID).Where(msg.ICAT_COLUMN_COLL_NAME, "= 'a'")

	q1 := base.Where(msg.ICAT_COLUMN_COLL_OWNER_NAME, "= 'x'")
	q2 := base.With(Equal(msg.ICAT_COLUMN_COLL_OWNER_NAME, "y"), Equal(msg.ICAT_COLUMN_COLL_ID, 1))

	if got := buildConditions(base); len(got.Keys) != 1 {
		t.Fatalf("base query was modified: %v", got)
	}

	if got := buildConditions(q1); !slices.Equal(got.Values, []string{"= 'a'", "= 'x'"}) {
		t.Fatalf("unexpected conditions: %v", got)
	}

	if got := buildConditions(q2); len(got.Keys) != 3 {
		t.Fatalf("unexpected conditions: %v", got)
	}

	row := newAPI().QueryRow(msg.ICAT_COLUMN_COLL_ID).Where(msg.ICAT_COLUMN_COLL_NAME, "= 'a'")
	row1 := row.With(Equal(msg.ICAT_COLUMN_COLL_ID, 1))
	row2 := row.Where(msg.ICAT_COLUMN_COLL_ID, "= '2'")

	if len(row.conditions) != 1 || len(row1.conditions) != 2 || row1.conditions[msg.ICAT_COLUMN_COLL_ID][0] != "= '1'" || row2.conditions[msg.ICAT_COLUMN_COLL_ID][0] != "= '2'" {
		t.Fatalf("single row queries share conditions: %v %v %v", row.conditions, row1.conditions, row2.conditions)
	}
}

func TestPreparedQueryMultipleConditionsPerColumn(t *testing.T) {
	q := newAPI().Query(msg.ICAT_COLUMN_COLL_ID).
		Where(msg.ICAT_COLUMN_COLL_MODIFY_TIME, "> '1'").
		Where(msg.ICAT_COLUMN_COLL_NAME, "= 'a'").
		With(Condition{Column: msg.ICAT_COLUMN_COLL_MODIFY_TIME, Op: "<", Value: "'9'"})

	want := []string{"= 'a'", "> '1'", "< '9'"}

	for range 20 {
		got := buildConditions(q)

		if !slices.Equal(got.Values, want) || got.Keys[0] != msg.ICAT_COLUMN_COLL_NAME.Int() || got.Keys[1] != msg.ICAT_COLUMN_COLL_MODIFY_TIME.Int() || got.Keys[2] != msg.ICAT_COLUMN_COLL_MODIFY_TIME.Int() {
			t.Fatalf("unexpected conditions: %v", got)
		}
	}
}
