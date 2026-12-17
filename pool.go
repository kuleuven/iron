package iron

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/kuleuven/iron/api"
)

// Pool returns a subset of connections that can be used
// for dedicated API calls. The connections remain in the pool
// until the pool is Closed.
type Pool struct {
	client *Client

	parent   *Pool
	children []*Pool

	maxConns             int
	allowConcurrentUse   bool
	discardConnectionAge time.Duration

	available, all, reused []Conn
	waiting                int
	ready                  chan Conn
	done                   chan struct{} // closed when the pool is closed
	stopDiscard            chan struct{}
	closed                 bool
	closeOnce              sync.Once
	closeErr               error
	lock                   sync.Mutex

	*api.API
}

func newPool(client *Client) *Pool {
	pool := &Pool{
		client:               client,
		maxConns:             client.option.MaxConns,
		allowConcurrentUse:   client.option.AllowConcurrentUse,
		discardConnectionAge: client.option.DiscardConnectionAge,
		ready:                make(chan Conn, client.option.MaxConns),
		done:                 make(chan struct{}),
	}

	// Register api
	pool.API = &api.API{
		Username: client.env.Username,
		Zone:     client.env.Zone,
		Connect: func(ctx context.Context) (api.Conn, error) {
			return pool.Connect(ctx)
		},
		// DefaultResource: client.env.DefaultResource,
	}

	if client.option.Admin {
		pool.Admin = true
	}

	if pool.discardConnectionAge > 0 {
		pool.stopDiscard = make(chan struct{})

		go pool.discardOldConnectionsLoop()
	}

	return pool
}

func newChildPool(parent *Pool, size int) *Pool {
	child := newPool(parent.client)

	parent.children = append(parent.children, child)
	parent.maxConns -= size

	child.parent = parent
	child.allowConcurrentUse = false
	child.maxConns = size

	return child
}

// Pool returns a subset of connections that can be used
// for dedicated API calls. The connections remain in the pool
// until the pool is Closed.
// The call will block until the requested number of connections are available.
func (c *Client) Pool(size int) (*Pool, error) {
	return c.defaultPool.Pool(size)
}

// ReplaceDefaultPool sets the default pool, i.e.
// the pool from which connections are taken if client.Connect() is called.
// The previous default pool will be returned.
// Use with care, it will overwrite the default pool, but subpools of the
// existing pool will retain their original parent pool, and the caller is
// responsible for closing the returned original pool.
func (c *Client) ReplaceDefaultPool(pool *Pool) *Pool {
	defaultPool := c.defaultPool

	c.defaultPool = pool

	return defaultPool
}

// Pool returns a subpool of connections
// It will block until the requested number of connections are available.
func (p *Pool) Pool(size int) (*Pool, error) {
	p.lock.Lock()
	defer p.lock.Unlock()

	if p.closed {
		return nil, ErrPoolClosed
	}

	if p.maxConns < 1 {
		return nil, errPoolExhausted
	}

	if size < 1 {
		size = p.maxConns
	}

	if size > p.maxConns {
		return nil, fmt.Errorf("%w: parent pool has %d connections, requested %d", ErrNoConnectionsAvailable, p.maxConns, size)
	}

	child := newChildPool(p, size)

	// We need to shrink the parent pool
	for len(p.all) > p.maxConns {
		if len(p.available) > 0 {
			conn := p.available[0]
			p.available = slices.Delete(p.available, 0, 1)

			if p.unregister(conn) {
				child.all = append(child.all, conn)
				child.available = append(child.available, conn)

				continue
			}
		}

		// Need to wait for a connection to be ready
		// None available, block until one becomes available
		p.waiting++
		p.lock.Unlock()

		conn := <-p.ready

		p.lock.Lock()

		if conn == nil || !p.unregister(conn) {
			continue
		}

		child.all = append(child.all, conn)
		child.available = append(child.available, conn)
	}

	return child, nil
}

// Connect returns a new connection to the iRODS server. It will first try to reuse an available connection.
// If all connections are busy, it will create a new one up to the maximum number of connections.
// If the maximum number of connections has been reached, it will block until a connection becomes available,
// or reuse an existing connection in case AllowConcurrentUse is enabled.
func (p *Pool) Connect(ctx context.Context) (Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	p.lock.Lock()

	if p.closed {
		p.lock.Unlock()

		return nil, ErrPoolClosed
	}

	if conn, err := p.tryConnect(ctx); err != ErrNoConnectionsAvailable {
		defer p.lock.Unlock()

		return conn, err
	}

	// Without connections of its own, the pool can never serve a request
	if p.maxConns < 1 {
		p.lock.Unlock()

		return nil, errPoolExhausted
	}

	if p.allowConcurrentUse && len(p.all) > 0 {
		defer p.lock.Unlock()

		first := p.all[0]

		// Rotate the connection list
		p.all = append(slices.Delete(p.all, 0, 1), first)

		// Mark the connection as reused
		p.reused = append(p.reused, first)

		return &returnOnClose{Conn: first, pool: p}, nil
	}

	// None available, block until one becomes available
	p.waiting++
	p.lock.Unlock()

	return p.waitForConnection(ctx)
}

func (p *Pool) waitForConnection(ctx context.Context) (Conn, error) {
	var conn Conn

	select {
	case conn = <-p.ready:
	case <-p.done:
		p.lock.Lock()

		if p.waiting > 0 {
			p.waiting--
		}

		p.lock.Unlock()

		return nil, ErrPoolClosed
	case <-ctx.Done():
		p.lock.Lock()

		select {
		case conn = <-p.ready:
			if conn == nil && p.waiting > 0 {
				p.waiting--
				p.ready <- nil
			}

			p.lock.Unlock()

			if conn != nil {
				return nil, errors.Join(ctx.Err(), p.returnConn(conn))
			}

			// A discarded connection handed this waiter a creation permit.
			return nil, ctx.Err()
		default:
			p.waiting--
			p.lock.Unlock()

			return nil, ctx.Err()
		}
	}

	if conn != nil {
		return &returnOnClose{Conn: conn, pool: p}, nil
	}

	p.lock.Lock()
	defer p.lock.Unlock()

	// We received a token from a returned connection that was closed
	// In this case we are allowed to create a new connection.
	// AtFirstUse is not needed here: waiting only happens when all connections
	// are in use, so an earlier tryConnect already ran client.firstUse.
	conn, err := p.newConn(ctx)
	if err != nil {
		if p.waiting > 0 {
			p.waiting--
			p.ready <- nil
		}

		return nil, err
	}

	return &returnOnClose{Conn: conn, pool: p}, nil
}

// ConnectAvailable returns a list of available connections to the iRODS server,
// up to the specified number. If no connections are available, it will return
// an empty list. Retrieved connections must be closed by the caller.
// If n is negative, it will return all available connections.
func (p *Pool) ConnectAvailable(ctx context.Context, n int) ([]Conn, error) {
	p.lock.Lock()

	if p.closed {
		p.lock.Unlock()

		return nil, ErrPoolClosed
	}

	pool := []Conn{}

	for ; n != 0; n-- {
		conn, err := p.tryConnect(ctx)
		if err == ErrNoConnectionsAvailable {
			break
		} else if err != nil {
			p.lock.Unlock()

			return nil, errors.Join(err, closeAll(pool))
		}

		pool = append(pool, conn)
	}

	p.lock.Unlock()

	return pool, nil
}

func closeAll(pool []Conn) error {
	var err error

	for _, conn := range pool {
		err = errors.Join(err, conn.Close())
	}

	return err
}

var ErrNoConnectionsAvailable = errors.New("no connections available")

// ErrPoolClosed is returned when a connection is requested from a closed pool.
var ErrPoolClosed = errors.New("pool is closed")

// errPoolExhausted is returned when all connections of a pool have been allocated to sub-pools.
// Waiting for a connection would block until a sub-pool is closed, which might never happen.
var errPoolExhausted = fmt.Errorf("%w: all connections of the pool have been allocated to sub-pools", ErrNoConnectionsAvailable)

func (p *Pool) tryConnect(ctx context.Context) (Conn, error) {
	p.discardOldConnections()

	if len(p.available) > 0 {
		conn := p.available[0]
		p.available = slices.Delete(p.available, 0, 1)

		p.client.firstUse.Do(func() {
			if p.client.option.AtFirstUse != nil {
				p.client.option.AtFirstUse(conn.API())
			}
		})

		return &returnOnClose{Conn: conn, pool: p}, nil
	}

	if len(p.all) < p.maxConns {
		conn, err := p.newConn(ctx)
		if err != nil {
			return nil, err
		}

		p.client.firstUse.Do(func() {
			if p.client.option.AtFirstUse != nil {
				p.client.option.AtFirstUse(conn.API())
			}
		})

		return &returnOnClose{Conn: conn, pool: p}, nil
	}

	return nil, ErrNoConnectionsAvailable
}

func (p *Pool) newConn(ctx context.Context) (Conn, error) {
	conn, err := p.client.newConn(ctx)
	if err != nil {
		return nil, err
	}

	p.all = append(p.all, conn)

	return conn, nil
}

func (p *Pool) returnConn(conn Conn) error {
	p.lock.Lock()
	defer p.lock.Unlock()

	// If the pool is closed, return the connection to the parent pool
	if p.closed && p.parent != nil {
		return p.parent.returnConn(conn)
	}

	// If the connection is reused, remove it from the reused list and return
	for i := range p.reused {
		if p.reused[i] != conn {
			continue
		}

		p.reused = slices.Delete(p.reused, i, i+1)

		return nil
	}

	// In case of errors, we must discard the connection
	if conn.TransportErrors() > 0 || conn.SQLErrors() > 0 || p.discardConnectionAge > 0 && time.Since(conn.ConnectedAt()) > p.discardConnectionAge {
		if p.unregister(conn) {
			// If someone is waiting for a connection, we must inform them
			// that it is allowed to call newConn()
			if p.waiting > 0 {
				p.waiting--
				p.ready <- nil
			}
		}

		return conn.Close()
	}

	// If someone is waiting for a connection, pass the connection to them
	if p.waiting > 0 {
		p.waiting--
		p.ready <- conn

		return nil
	}

	p.available = append(p.available, conn)

	return nil
}

func (p *Pool) unregister(conn Conn) bool {
	for i := range p.all {
		if p.all[i] != conn {
			continue
		}

		p.all = slices.Delete(p.all, i, i+1)

		return true
	}

	return false
}

func (p *Pool) discardOldConnectionsLoop() {
	interval := max(p.discardConnectionAge/2, time.Nanosecond)
	ticker := time.NewTicker(interval)

	defer ticker.Stop()

	for {
		select {
		case <-p.stopDiscard:
			return
		case <-ticker.C:
			p.lock.Lock()
			p.discardOldConnections()
			p.lock.Unlock()
		}
	}
}

func (p *Pool) discardOldConnections() {
	if p.closed || p.discardConnectionAge <= 0 {
		return
	}

	now := time.Now()

	for i, conn := range slices.Backward(p.available) {
		if now.Sub(conn.ConnectedAt()) <= p.discardConnectionAge {
			continue
		}

		j := slices.Index(p.all, conn)
		if j == -1 {
			continue
		}

		p.available = slices.Delete(p.available, i, i+1)
		p.all = slices.Delete(p.all, j, j+1)

		_ = conn.Close()
	}
}

// Close returns all connections managed by the pool to the parent pool.
// Connections that were not returned to the pool yet, will be returned
// to the parent pool later.
func (p *Pool) Close() error {
	p.closeOnce.Do(func() {
		p.lock.Lock()

		if p.stopDiscard != nil {
			close(p.stopDiscard)
		}

		// Wake up everyone waiting for a connection of this pool
		close(p.done)

		// Ensure all children are closed
		children := p.children
		p.children = nil
		p.lock.Unlock()

		var closeErr error

		for _, child := range children {
			closeErr = errors.Join(closeErr, child.Close())
		}

		p.lock.Lock()
		defer p.lock.Unlock()

		p.closed = true
		p.closeErr = errors.Join(p.closeErr, closeErr)

		// If there is a parent pool, return connections to it
		if p.parent != nil {
			p.parent.lock.Lock() // Slow lock
			defer p.parent.lock.Unlock()

			p.parent.all = append(p.parent.all, p.all...)
			p.parent.reused = append(p.parent.reused, p.reused...)
			p.parent.maxConns += p.maxConns
			p.parent.children = slices.DeleteFunc(p.parent.children, func(c *Pool) bool { return c == p })

			for _, conn := range p.available {
				if !p.parent.closed && p.parent.waiting > 0 {
					p.parent.waiting--
					p.parent.ready <- conn
				} else {
					p.parent.available = append(p.parent.available, conn)
				}
			}

			p.all = nil
			p.available = nil
			p.reused = nil
			p.maxConns = 0

			return
		}

		// If there is no parent pool, close all connections
		for _, conn := range p.all {
			p.closeErr = errors.Join(p.closeErr, conn.Close())
		}

		p.all = nil
		p.available = nil
		p.reused = nil
	})

	return p.closeErr
}

type returnOnClose struct {
	Conn
	once     sync.Once
	closeErr error
	pool     *Pool
}

func (r *returnOnClose) Close() error {
	r.once.Do(func() {
		r.closeErr = r.pool.returnConn(r.Conn)
	})

	return r.closeErr
}
