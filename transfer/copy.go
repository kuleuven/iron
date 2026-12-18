package transfer

import (
	"errors"
	"io"
	"sync"
	"time"
)

var BufferSize int64 = 8 * 1024 * 1024

var MinimumRangeSize int64 = 32 * 1024 * 1024

func calculateRangeSize(size int64, threads int) int64 {
	rangeSize := size / int64(threads)

	// Align rangeSize to a multiple of BufferSize
	if rangeSize%BufferSize != 0 {
		rangeSize += BufferSize - rangeSize%BufferSize
	}

	if rangeSize < MinimumRangeSize {
		rangeSize = MinimumRangeSize
	}

	for rangeSize*int64(threads) < size {
		rangeSize += BufferSize
	}

	return rangeSize
}

var CopyBufferDelay time.Duration

var bufferPool sync.Pool

// getBuffer returns a buffer of exactly n bytes, reusing a pooled buffer when
// one with sufficient capacity is available. It is safe to change BufferSize
// at any time, as the requested length is always passed explicitly.
func getBuffer(n int64) []byte {
	if n < 1 {
		n = 1
	}

	if p, ok := bufferPool.Get().(*[]byte); ok {
		if int64(cap(*p)) >= n {
			return (*p)[:n]
		}
	}

	return make([]byte, n)
}

func putBuffer(b []byte) {
	if cap(b) > 0 {
		b = b[:cap(b)]
		bufferPool.Put(&b)
	}
}

// bufferLength returns the buffer length to use for a copy of the given size,
// where a size <= 0 means that the size is unknown.
func bufferLength(size int64) int64 {
	if size > 0 && size < BufferSize {
		return size
	}

	return BufferSize
}

func copyBuffer(w io.Writer, r io.Reader, pw *progressWriter) error {
	return copyBufferSize(w, r, pw, 0)
}

// copyBufferSize copies r to w. The buffer is capped at size+1 when the size is known (> 0),
// so that readers can still signal the end of the data with a short read.
func copyBufferSize(w io.Writer, r io.Reader, pw *progressWriter, size int64) error {
	if CopyBufferDelay > 0 {
		time.Sleep(CopyBufferDelay)
	}

	if size > 0 {
		size++
	}

	buffer := getBuffer(bufferLength(size))
	defer putBuffer(buffer)

	// Prevent using WriteTo here, we ensure that the buffer is used
	r = &ioReader{r}

	_, err := io.CopyBuffer(io.MultiWriter(w, pw), r, buffer)

	return err
}

type ioReader struct {
	reader io.Reader
}

func (r *ioReader) Read(p []byte) (int, error) {
	return r.reader.Read(p)
}

type CircularWriter struct {
	WriteSeekCloser WriteSeekCloser
	MaxThreads      int
	Reopen          func() (WriteSeekCloser, error)

	workers         []*writeThread
	offset          int64
	nextWorkerIndex int
}

type writeThread struct {
	writer WriteSeekCloser
	buffer []byte
	offset int64
	length int
	write  chan struct{}
	done   chan error
}

func (w *CircularWriter) Write(data []byte) (int, error) {
	if len(w.workers) < w.MaxThreads {
		writer := w.WriteSeekCloser

		if len(w.workers) > 0 {
			var err error

			writer, err = w.Reopen()
			if err != nil {
				return 0, err
			}
		}

		thread := &writeThread{
			writer: writer,
			buffer: getBuffer(int64(len(data))),
			write:  make(chan struct{}),
			done:   make(chan error, 1),
		}

		w.workers = append(w.workers, thread)

		go thread.Run()
	}

	worker := w.workers[w.nextWorkerIndex]

	// Wait for worker to be ready
	if err := <-worker.done; err != nil {
		return 0, err
	}

	if len(worker.buffer) < len(data) {
		putBuffer(worker.buffer)

		worker.buffer = getBuffer(int64(len(data)))
	}

	copy(worker.buffer, data)

	worker.offset = w.offset
	worker.length = len(data)

	worker.write <- struct{}{}

	w.nextWorkerIndex = (w.nextWorkerIndex + 1) % w.MaxThreads
	w.offset += int64(len(data))

	return len(data), nil
}

func (wt *writeThread) Run() {
	defer close(wt.done)

	if CopyBufferDelay > 0 {
		time.Sleep(CopyBufferDelay)
	}

	// We start ready
	wt.done <- nil

	for range wt.write {
		_, err := wt.writer.Seek(wt.offset, io.SeekStart)
		if err != nil {
			wt.done <- err

			continue
		}

		_, err = wt.writer.Write(wt.buffer[:wt.length])

		wt.done <- err
	}

	wt.done <- wt.writer.Close()
}

func (w *CircularWriter) Close() error { //nolint:dupl
	if len(w.workers) == 0 {
		return w.WriteSeekCloser.Close()
	}

	allErrors := make(chan error, 2*len(w.workers))

	var wg sync.WaitGroup

	for _, worker := range w.workers {
		close(worker.write)

		wg.Go(func() {
			for e := range worker.done {
				allErrors <- e
			}
		})
	}

	wg.Wait()

	close(allErrors)

	for _, worker := range w.workers {
		putBuffer(worker.buffer)
	}

	var err error

	for e := range allErrors {
		err = errors.Join(err, e)
	}

	return err
}

type CircularReader struct {
	ReadSeekCloser io.ReadSeekCloser
	MaxThreads     int
	Reopen         func() (io.ReadSeekCloser, error)
	Size           int64

	workers         []*readThread
	offset          int64
	consumed        int64
	nextWorkerIndex int
}

type readThread struct {
	reader io.ReadSeekCloser
	buffer []byte
	offset int64
	size   int64
	length int
	read   chan struct{}
	done   chan error
}

func (r *CircularReader) Read(data []byte) (int, error) { //nolint:funlen
	if r.Size == 0 {
		return 0, io.EOF
	}

	for len(r.workers) < r.MaxThreads && r.offset < r.Size {
		reader := r.ReadSeekCloser

		if len(r.workers) > 0 {
			var err error

			reader, err = r.Reopen()
			if err != nil {
				return 0, err
			}
		}

		thread := &readThread{
			reader: reader,
			buffer: getBuffer(bufferLength(r.Size)),
			offset: r.offset,
			size:   r.Size,
			read:   make(chan struct{}, 1),
			done:   make(chan error, 1),
		}

		go thread.Run()

		r.offset += int64(len(thread.buffer))
		r.workers = append(r.workers, thread)
	}

	worker := r.workers[r.nextWorkerIndex]

	// Wait for worker to be ready
	if err := <-worker.done; err != nil {
		return 0, err
	}

	start := int(r.consumed - worker.offset)
	if start < 0 || start >= worker.length {
		// The source returned less data than expected
		return 0, io.ErrUnexpectedEOF
	}

	n := copy(data, worker.buffer[start:worker.length])

	r.consumed += int64(n)

	if n < worker.length-start {
		// Need to read more from the same buffer
		worker.done <- nil

		return n, nil
	}

	if r.consumed >= r.Size {
		return n, io.EOF
	}

	if r.offset < r.Size {
		// Prefetch next batch
		worker.offset = r.offset
		worker.read <- struct{}{}

		r.offset += int64(len(worker.buffer))
	}

	r.nextWorkerIndex = (r.nextWorkerIndex + 1) % len(r.workers)

	return n, nil
}

func (rt *readThread) Run() {
	defer close(rt.done)

	if CopyBufferDelay > 0 {
		time.Sleep(CopyBufferDelay)
	}

	// Start with a read
	rt.doRead()

	for range rt.read {
		rt.doRead()
	}

	rt.done <- rt.reader.Close()
}

// read reads a single chunk from the reader, and signals when the end of the file is reached.
// If an error occurs, it is signaled through the done channel.
func (rt *readThread) doRead() {
	rt.length = 0

	_, err := rt.reader.Seek(rt.offset, io.SeekStart)
	if errors.Is(err, io.EOF) {
		rt.done <- nil

		return
	} else if err != nil {
		rt.done <- err

		return
	}

	remaining := rt.size - rt.offset
	requested := min(int64(len(rt.buffer)), remaining)

	n, err := io.ReadFull(rt.reader, rt.buffer[:int(requested)])
	rt.length = n

	if err == io.EOF || err == io.ErrUnexpectedEOF {
		err = nil
	}

	rt.done <- err
}

func (r *CircularReader) Close() error { //nolint:dupl
	if len(r.workers) == 0 {
		return r.ReadSeekCloser.Close()
	}

	allErrors := make(chan error, 2*len(r.workers))

	var wg sync.WaitGroup

	for _, worker := range r.workers {
		close(worker.read)

		wg.Go(func() {
			for e := range worker.done {
				allErrors <- e
			}
		})
	}

	wg.Wait()

	close(allErrors)

	for _, worker := range r.workers {
		putBuffer(worker.buffer)
	}

	var err error

	for e := range allErrors {
		err = errors.Join(err, e)
	}

	return err
}
