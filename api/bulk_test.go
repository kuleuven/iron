//nolint:goconst
package api

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/kuleuven/iron/msg"
)

// aclConn is a fake server answering ACL and user queries.
type aclConn struct {
	acl         []msg.SQLResult // answer to the first non-user query
	users       map[int64]bool  // known users
	userQueries [][]string
	otherCount  int
}

func (c *aclConn) ClientSignature() string { return "" }
func (c *aclConn) NativePassword() string  { return "" }
func (c *aclConn) Close() error            { return nil }

func (c *aclConn) RegisterCloseHandler(func() error) context.CancelFunc {
	return func() {}
}

func (c *aclConn) Request(ctx context.Context, apiNumber msg.APINumber, request, response any) error {
	return c.RequestWithBuffers(ctx, apiNumber, request, response, nil, nil)
}

func (c *aclConn) RequestWithBuffers(_ context.Context, _ msg.APINumber, request, response any, _, _ []byte) error {
	req := request.(*msg.QueryRequest)   //nolint:forcetypeassert
	out := response.(*msg.QueryResponse) //nolint:forcetypeassert

	if msg.ColumnNumber(req.Selects.Keys[0]) != msg.ICAT_COLUMN_USER_ID {
		c.otherCount++

		if len(c.acl) == 0 {
			return &msg.IRODSError{Code: msg.CAT_NO_ROWS_FOUND}
		}

		*out = msg.QueryResponse{RowCount: len(c.acl[0].Values), AttributeCount: len(c.acl), TotalRowCount: len(c.acl[0].Values), SQLResult: c.acl}

		return nil
	}

	ids := parseCondition(req.Conditions.Values[0])

	c.userQueries = append(c.userQueries, ids)

	var found []string

	for _, id := range ids {
		n, _ := strconv.ParseInt(id, 10, 64)
		if c.users[n] {
			found = append(found, id)
		}
	}

	if len(found) == 0 {
		return &msg.IRODSError{Code: msg.CAT_NO_ROWS_FOUND}
	}

	*out = msg.QueryResponse{RowCount: len(found), AttributeCount: 6, TotalRowCount: len(found)}

	column := func(col msg.ColumnNumber, f func(id string) string) {
		res := msg.SQLResult{AttributeIndex: col, ResultLen: len(found)}

		for _, id := range found {
			res.Values = append(res.Values, f(id))
		}

		out.SQLResult = append(out.SQLResult, res)
	}

	column(msg.ICAT_COLUMN_USER_ID, func(id string) string { return id })
	column(msg.ICAT_COLUMN_USER_NAME, func(id string) string { return "user" + id })
	column(msg.ICAT_COLUMN_USER_ZONE, func(string) string { return testZoneShort })
	column(msg.ICAT_COLUMN_USER_TYPE, func(string) string { return testRodsUser })
	column(msg.ICAT_COLUMN_USER_CREATE_TIME, func(string) string { return "10000" })
	column(msg.ICAT_COLUMN_USER_MODIFY_TIME, func(string) string { return "10000" })

	return nil
}

func newACLAPI(conn *aclConn) *API {
	return &API{
		Username: "testuser",
		Zone:     testZoneShort,
		Connect: func(context.Context) (Conn, error) {
			return conn, nil
		},
	}
}

func aclRows(userIDs ...int) []msg.SQLResult {
	names := make([]string, len(userIDs))
	ids := make([]string, len(userIDs))

	for i, id := range userIDs {
		names[i] = testOwn
		ids[i] = strconv.Itoa(id)
	}

	return []msg.SQLResult{
		{AttributeIndex: msg.ICAT_COLUMN_COLL_ACCESS_NAME, ResultLen: len(ids), Values: names},
		{AttributeIndex: msg.ICAT_COLUMN_COLL_ACCESS_USER_ID, ResultLen: len(ids), Values: ids},
	}
}

func knownUsers(ids ...int) map[int64]bool {
	m := map[int64]bool{}

	for _, id := range ids {
		m[int64(id)] = true
	}

	return m
}

func TestListAccessNoRows(t *testing.T) {
	conn := &aclConn{}

	out, err := newACLAPI(conn).ListAccess(t.Context(), testTestPath, CollectionType)
	if err != nil {
		t.Fatal(err)
	}

	if len(out) != 0 {
		t.Fatalf("expected no access, got %v", out)
	}

	if len(conn.userQueries) != 0 {
		t.Fatalf("expected no user queries, got %v", conn.userQueries)
	}
}

func TestListAccessDuplicateUsers(t *testing.T) {
	conn := &aclConn{acl: aclRows(7, 8, 7, 99), users: knownUsers(7, 8)}

	out, err := newACLAPI(conn).ListAccess(t.Context(), testTestPath, CollectionType)
	if err != nil {
		t.Fatal(err)
	}

	if len(conn.userQueries) != 1 || len(conn.userQueries[0]) != 3 {
		t.Fatalf("expected a single query with 3 distinct ids, got %v", conn.userQueries)
	}

	if len(out) != 4 {
		t.Fatalf("expected 4 access entries, got %d", len(out))
	}

	for i, name := range []string{"user7", "user8", "user7", ""} {
		if out[i].User.Name != name {
			t.Errorf("entry %d: expected user %q, got %q", i, name, out[i].User.Name)
		}
	}

	if out[3].User.ID != 99 {
		t.Errorf("unresolved user should keep its id, got %d", out[3].User.ID)
	}
}

func TestListAccessBatchesUsers(t *testing.T) {
	var ids []int

	for i := range 2*batchSize + 5 {
		ids = append(ids, i+1)
	}

	conn := &aclConn{acl: aclRows(ids...), users: knownUsers(ids...)}

	out, err := newACLAPI(conn).ListAccess(t.Context(), testTestPath, CollectionType)
	if err != nil {
		t.Fatal(err)
	}

	if len(conn.userQueries) != 3 {
		t.Fatalf("expected 3 user queries, got %d", len(conn.userQueries))
	}

	for _, q := range conn.userQueries {
		if len(q) > batchSize {
			t.Fatalf("batch too large: %d", len(q))
		}
	}

	for i, a := range out {
		if a.User.Name != fmt.Sprintf("user%d", i+1) {
			t.Fatalf("entry %d: unexpected user %q", i, a.User.Name)
		}
	}
}

func TestBulkResolveUsersDedupe(t *testing.T) {
	conn := &aclConn{users: knownUsers(5, 6)}
	b := bulk{}

	for i := range 50 {
		b[int64(1000+i)] = &Attributes{Access: []struct {
			UserID     int64
			Permission string
		}{{UserID: 5, Permission: testOwn}, {UserID: 6, Permission: "read_object"}}}
	}

	if err := b.resolveUsers(t.Context(), newACLAPI(conn)); err != nil {
		t.Fatal(err)
	}

	if len(conn.userQueries) != 1 || len(conn.userQueries[0]) != 2 {
		t.Fatalf("expected one query with two ids, got %v", conn.userQueries)
	}

	if got := b.Access(1000); len(got) != 2 || got[0].User.Name != "user5" {
		t.Fatalf("unexpected access: %v", got)
	}

	// Resolving again should not query anything
	if err := b.resolveUsers(t.Context(), newACLAPI(conn)); err != nil {
		t.Fatal(err)
	}

	if len(conn.userQueries) != 1 {
		t.Fatalf("expected no additional queries, got %v", conn.userQueries)
	}
}

func TestBulkResolveUsersOrphans(t *testing.T) {
	conn := &aclConn{users: knownUsers(5)}
	b := bulk{
		1000: &Attributes{Access: []struct {
			UserID     int64
			Permission string
		}{{UserID: 5, Permission: testOwn}, {UserID: 77, Permission: testOwn}}},
		1001: &Attributes{Access: []struct {
			UserID     int64
			Permission string
		}{{UserID: 77, Permission: testOwn}}},
	}

	api := newACLAPI(conn)

	for range 3 {
		if err := b.resolveUsers(t.Context(), api); err != nil {
			t.Fatal(err)
		}
	}

	if len(conn.userQueries) != 1 {
		t.Fatalf("orphans should not be requeried, got %v", conn.userQueries)
	}

	if got := b.Access(1000); len(got) != 1 || got[0].User.ID != 5 {
		t.Fatalf("orphan access should be skipped: %v", got)
	}

	if got := b.Access(1001); len(got) != 0 {
		t.Fatalf("expected no access, got %v", got)
	}
}

func TestBulkResolveUsersBatches(t *testing.T) {
	var ids []int

	for i := range batchSize + 1 {
		ids = append(ids, 10+i)
	}

	conn := &aclConn{users: knownUsers(ids...)}
	b := bulk{}

	for i, id := range ids {
		b[int64(1000+i)] = &Attributes{Access: []struct {
			UserID     int64
			Permission string
		}{{UserID: int64(id), Permission: testOwn}}}
	}

	if err := b.resolveUsers(t.Context(), newACLAPI(conn)); err != nil {
		t.Fatal(err)
	}

	if len(conn.userQueries) != 2 || len(conn.userQueries[0]) != batchSize || len(conn.userQueries[1]) != 1 {
		t.Fatalf("unexpected batches: %v", conn.userQueries)
	}
}

func TestBulkPrefetchCollectionsACL(t *testing.T) {
	conn := &aclConn{acl: append(aclRows(5, 5), msg.SQLResult{AttributeIndex: msg.ICAT_COLUMN_COLL_ID, ResultLen: 2, Values: []string{"1", "2"}}), users: knownUsers(5)}
	b := bulk{}

	if err := b.PrefetchCollections(t.Context(), newACLAPI(conn), []int64{1, 2}, FetchAccess); err != nil {
		t.Fatal(err)
	}

	if len(conn.userQueries) != 1 || !slices.Equal(conn.userQueries[0], []string{"5"}) {
		t.Fatalf("unexpected user queries: %v", conn.userQueries)
	}

	if len(b.Access(1)) != 1 || len(b.Access(2)) != 1 {
		t.Fatalf("unexpected access: %v %v", b.Access(1), b.Access(2))
	}
}
