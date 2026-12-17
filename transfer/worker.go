package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/kuleuven/iron/api"
	"github.com/kuleuven/iron/msg"
	"golang.org/x/sync/errgroup"
)

// Flags controls an individual operation. Pass a separate value for each
// submission; the worker does not retain mutable operation settings.
type Flags struct {
	// ReplicaNumber selects the replica used by a single-object operation.
	// Upload selects the destination replica; download and copy select the source replica.
	ReplicaNumber *int
	// Do not overwrite existing files
	Exclusive bool
	// Delete unrecognized files at the target when downloading or uploading a directory
	Delete bool
	// Don't update files in place. If set, a data object will be removed
	// and a new data object will be created, instead of updating the original object
	DisableUpdateInPlace bool
	// SkipTrash indicates whether files should be moved to the trash or not
	SkipTrash bool
	// RemovePerDirectory indicates that, when removing a directory recursively (RemoveDir),
	// each collection should be removed with a single recursive server-side operation
	// (DeleteCollectionAll) instead of removing every data object individually. Data objects
	// are not removed individually in this mode, since they are removed along with their
	// parent collection.
	RemovePerDirectory bool
	// Sync modification time
	SyncModTime bool
	// OnlyIfNewer indicates whether files should only be transferred
	// if the source file is newer than the destination file,
	// based on the modification time, when syncing directories (UploadDir, DownloadDir, CopyDir, RemoteCopyDir).
	OnlyIfNewer bool
	// CompareChecksums indicates whether checksums should be verified
	// to compare two existing file when syncing directories (UploadDir, DownloadDir, CopyDir, RemoteCopyDir).
	CompareChecksums bool
	// IntegrityChecksums indicates whether checksums should be computed before
	// and after the transfer to verify the integrity of the transfer (Upload, Download, UploadDir, DownloadDir, Copy, CopyDir, RemoteCopy, RemoteCopyDir).
	IntegrityChecksums bool
	// CopyMetadata indicates whether AVU metadata should be copied along with
	// data objects and collections when copying (Copy, CopyDir, RemoteCopy, RemoteCopyDir).
	CopyMetadata bool
	// CopyACL indicates whether access permissions should be copied along with
	// data objects and collections when copying (Copy, CopyDir, RemoteCopy, RemoteCopyDir).
	CopyACL bool
	// MapACLZone indicates whether access permissions of users and groups in the
	// source zone should be granted to the users and groups with the same name in
	// the target zone when copying ACLs between servers (RemoteCopy, RemoteCopyDir).
	// Principals of other zones are copied unchanged.
	MapACLZone bool
	// FilterPatterns indicates patterns to include when uploading, downloading or copying a directory (UploadDir, DownloadDir, CopyDir, RemoteCopyDir).
	// The pattern syntax is the same as filepath.Match. The matching is done against the base name of the file, directories are always included.
	// If multiple patterns are specified, a file must match at least one of them to be included.
	FilterPatterns []string
	// IgnorePatterns indicates patterns to ignore when uploading, downloading or copying a directory (UploadDir, DownloadDir, CopyDir, RemoteCopyDir).
	// The pattern syntax is the same as filepath.Match. The matching is done against the base name of the file or directory.
	// IgnorePatterns takes precedence over FilterPatterns. If a file or directory matches an ignore pattern, it will be excluded even if it matches an include pattern.
	IgnorePatterns []string
}

// Options configures a worker's resources and reporting.
type Options struct {
	// DryRun will only print actions. No actual transfers will be performed. Progress and errors will still be reported.
	DryRun bool
	// MaxThreads indicates the maximum threads per transferred file.
	// The transfer pool must be able to provide at least this many connections.
	MaxThreads int
	// MaxQueued indicates the maximum number of queued files
	// when uploading or downloading a directory.
	MaxQueued int
	// Output will, if set, display a progress bar and occurring errors
	// If ErrorHandler or ProgressHandler is set, this option is ignored
	Output io.Writer
	// Progress handler, called with the context of the operation being reported,
	// including planned actions in dry-run mode.
	ProgressHandler func(ctx context.Context, progress Progress)
	// Error handler, called with the context of the operation that failed.
	// If this callback is not set or returns an error, the worker will stop and Wait() will return the error
	ErrorHandler func(ctx context.Context, source, target string, err error) error
}

type Worker struct {
	IndexPool    *api.API
	TransferPool *api.API

	// Remote pools for handling transfers to a different iRODS instance
	// Only used when copying remotely (RemoteCopy, RemoteCopyDir)
	RemoteIndexPool    *api.API
	RemoteTransferPool *api.API

	// Options
	options Options

	// Internal waitgroup
	wg errgroup.Group

	// Serializes the acquisition of the connections of a transfer. A transfer
	// that needs several connections must not wait for connections while holding
	// some, since concurrent transfers could then block each other forever.
	startLock chan struct{}

	// Hooks for Wait() function
	onwait func()
	closer func() error
}

func (worker *Worker) lockStart(ctx context.Context) (func(), error) {
	if worker.startLock == nil {
		worker.startLock = make(chan struct{}, 1)
	}

	select {
	case worker.startLock <- struct{}{}:
		return func() { <-worker.startLock }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func apiWithReplicaNumber(a *api.API, replicaNumber *int) *api.API {
	if replicaNumber == nil {
		return a
	}

	return a.WithReplicaNumber(*replicaNumber)
}

// maxPerDirectorySkip limits the number of data objects directly inside a single directory
// for which removeAll skips an individual RemoveFile task when Flags.RemovePerDirectory is
// set, since the recursive server-side removal of that directory may not scale to an
// unbounded number of objects. The limit applies per directory, not across the whole tree.
const maxPerDirectorySkip = 10000

func New(indexPool, transferPool *api.API, options Options) *Worker {
	var (
		onwait func()
		closer func() error
	)

	if options.Output != nil && options.ProgressHandler == nil && options.ErrorHandler == nil {
		p := ProgressBar(options.Output)

		options.ProgressHandler = p.Handler
		options.ErrorHandler = p.ErrorHandler
		onwait = p.ScanCompleted
		closer = p.Close
	}

	if options.ErrorHandler == nil {
		options.ErrorHandler = func(ctx context.Context, source, _ string, err error) error {
			return fmt.Errorf("%s: %w", ProgressLabel(ctx, source, ""), err)
		}
	}

	if options.ProgressHandler == nil {
		options.ProgressHandler = func(_ context.Context, _ Progress) {
			// Ignore
		}
	}

	if options.MaxThreads <= 0 {
		options.MaxThreads = 1
	}

	return &Worker{
		IndexPool:    indexPool,
		TransferPool: transferPool,
		options:      options,
		onwait:       onwait,
		closer:       closer,
		startLock:    make(chan struct{}, 1),
	}
}

type Progress struct {
	Action      Action
	Label       string
	Size        int64
	Transferred int64
	Increment   int64
	StartedAt   time.Time
	FinishedAt  time.Time
	Failed      bool
	// DryRun marks a planned action that was not performed.
	DryRun bool
	// ReplicaNumber is set when the action targets a specific replica.
	ReplicaNumber *int
}

type progressWriter struct {
	ctx      context.Context //nolint:containedctx // io.Writer and io.Closer cannot accept the submission context.
	progress Progress
	handler  func(ctx context.Context, progress Progress)
	sync.Mutex
}

func (pw *progressWriter) Write(buf []byte) (int, error) {
	pw.Lock()
	defer pw.Unlock()

	if n := len(buf); n > 0 {
		pw.progress.Transferred += int64(n)
		pw.progress.Increment = int64(n)

		pw.handler(pw.ctx, pw.progress)
	}

	return len(buf), nil
}

func (pw *progressWriter) Close() error {
	pw.Lock()
	defer pw.Unlock()

	pw.progress.FinishedAt = time.Now()
	pw.progress.Increment = 0

	if pw.progress.Size > 0 {
		pw.progress.Failed = pw.progress.Failed || pw.progress.Transferred != pw.progress.Size
	}

	pw.handler(pw.ctx, pw.progress)

	return nil
}

func (pw *progressWriter) Fail() {
	pw.Lock()
	defer pw.Unlock()

	pw.progress.Failed = true
}

// Wait for all transfers to finish
func (worker *Worker) Wait() error {
	if worker.onwait != nil {
		worker.onwait()
	}

	err := worker.wg.Wait()

	if worker.closer != nil {
		err = errors.Join(err, worker.closer())
	}

	return err
}

// Drain waits for submitted work without closing progress. Submission must be
// paused until it returns. A worker may be reused only after a successful drain.
func (worker *Worker) Drain() error {
	if err := worker.wg.Wait(); err != nil {
		return err
	}

	worker.wg = errgroup.Group{}

	return nil
}

// Upload schedules the upload of a local file to the iRODS server using parallel transfers.
// The local file refers to the local file system. The remote file refers to an iRODS path.
// The call blocks until the transfer of all chunks has started.
func (worker *Worker) Upload(ctx context.Context, local, remote string, flags Flags) {
	r, err := os.Open(local)
	if err != nil {
		worker.Error(ctx, local, remote, err)

		return
	}

	stat, err := r.Stat()
	if err != nil {
		worker.Error(ctx, local, remote, errors.Join(err, r.Close()))

		return
	}

	worker.FromReader(ctx, &fileReader{
		name: local,
		stat: stat,
		File: r,
	}, remote, flags)
}

type Reader interface {
	Name() string
	Size() int64
	ModTime() time.Time
	io.ReaderAt
	io.Closer
}

type ChecksumReader interface {
	Reader
	Checksum(ctx context.Context) ([]byte, error)
}

type fileReader struct {
	name string
	stat os.FileInfo
	*os.File
	checksum []byte
}

func (r fileReader) Name() string {
	return r.name
}

func (r fileReader) Size() int64 {
	return r.stat.Size()
}

func (r fileReader) ModTime() time.Time {
	return r.stat.ModTime()
}

func (r fileReader) Checksum(ctx context.Context) ([]byte, error) {
	if len(r.checksum) > 0 {
		return r.checksum, nil
	}

	return Sha256Checksum(ctx, r.name)
}

// FromReader schedules the upload of a reader to the iRODS server using parallel transfers.
// The remote file refers to an iRODS path.
// The call blocks until the transfer of all chunks has started.
func (worker *Worker) FromReader(ctx context.Context, r Reader, remote string, flags Flags) { //nolint:funlen // Transfer setup and cleanup are intentionally kept together.
	if worker.options.DryRun {
		worker.transferProgress(ctx, ProgressLabel(ctx, r.Name(), remote), r.Size())

		if err := r.Close(); err != nil {
			worker.Error(ctx, r.Name(), remote, err)
		}

		return
	}

	unlock, err := worker.lockStart(ctx)
	if err != nil {
		worker.Error(ctx, r.Name(), remote, err)

		return
	}
	defer unlock()

	mode := api.O_CREAT | api.O_WRONLY | api.O_TRUNC

	if flags.Exclusive {
		mode |= api.O_EXCL
	}

	w, err := tryOpenDataObject(ctx, worker.TransferPool, remote, mode, flags.ReplicaNumber)
	if err != nil {
		worker.Error(ctx, r.Name(), remote, errors.Join(err, r.Close()))

		return
	}

	pw := worker.transferProgress(ctx, ProgressLabel(ctx, r.Name(), remote), r.Size())

	rr := &ReaderAtRangeReader{ReaderAt: r}

	ww := &ReopenRangeWriter{
		WriteSeekCloser: w,
		Reopen: func() (WriteSeekCloser, error) {
			return w.Reopen(nil, api.O_WRONLY)
		},
	}

	wg := worker.copyRanges(ww, rr, pw, r.Size())

	worker.wg.Go(func() error {
		defer pw.Close()

		err := errors.Join(wg.Wait(), ww.Close())
		if err != nil {
			pw.Fail()
		}

		// Sync the modification time of the remote file if the option is enabled.
		if flags.SyncModTime {
			err = errors.Join(err, w.Touch(r.ModTime()))
		}

		// Retrieve the connection from the writer
		conn, closeErr := w.CloseReturnConnection()
		if err != nil || closeErr != nil {
			return worker.options.ErrorHandler(ctx, r.Name(), remote,
				errors.Join(err, closeErr, conn.Close(), r.Close(), apiWithReplicaNumber(worker.IndexPool, flags.ReplicaNumber).DeleteDataObject(ctx, remote, true)),
			)
		}

		// Recreate an API instance using the retrieved connection
		a := ConnectionAsAPI(worker.TransferPool, conn)

		defer a.Close()

		return worker.finishUpload(ctx, a.API, r, remote, flags)
	})
}

func (worker *Worker) finishUpload(ctx context.Context, a *api.API, r Reader, remote string, flags Flags) error {
	var err error

	a = apiWithReplicaNumber(a, flags.ReplicaNumber)

	if cr, ok := r.(ChecksumReader); ok && flags.IntegrityChecksums {
		_, _, err = compareChecksums(ctx, cr.Checksum, func(ctx context.Context) ([]byte, error) {
			return a.Checksum(ctx, remote, false)
		})
	}

	err = errors.Join(err, r.Close())
	if err == nil {
		return nil
	}

	err = errors.Join(err, a.DeleteDataObject(ctx, remote, true))

	return worker.options.ErrorHandler(ctx, r.Name(), remote, err)
}

func tryOpenDataObject(ctx context.Context, a *api.API, remote string, mode int, replicaNumber *int) (api.File, error) {
	w, err := apiWithReplicaNumber(a, replicaNumber).OpenDataObject(ctx, remote, mode)
	if err == nil {
		return w, nil
	}

	code, ok := api.ErrorCode(err)
	if !ok {
		return nil, err
	}

	if code == msg.HIERARCHY_ERROR {
		if err2 := a.RenameDataObject(ctx, remote, remote+".bad"); err2 == nil {
			return apiWithReplicaNumber(a, replicaNumber).OpenDataObject(ctx, remote, mode|api.O_EXCL)
		}
	}

	if code == -510017 && mode&api.O_EXCL != 0 {
		return nil, fmt.Errorf("cannot upload exclusively: %s", os.ErrExist)
	}

	return nil, err
}

// FromStream schedules the upload of a io.Reader to the iRODS server using parallel transfers.
// In contrast to FromReader, FromStream will block until the full file has been uploaded.
// The remote file refers to an iRODS path.
func (worker *Worker) FromStream(ctx context.Context, name string, r io.Reader, remote string, appendToFile bool, flags Flags) { //nolint:funlen // Streaming setup and cleanup are intentionally kept together.
	if worker.options.DryRun {
		worker.transferProgress(ctx, ProgressLabel(ctx, name, remote), 0)

		return
	}

	// Connections are acquired while streaming, so hold the lock until the stream has been written
	unlock, err := worker.lockStart(ctx)
	if err != nil {
		worker.Error(ctx, name, remote, err)

		return
	}
	defer unlock()

	mode := api.O_CREAT | api.O_WRONLY | api.O_TRUNC

	if appendToFile {
		mode = api.O_CREAT | api.O_WRONLY | api.O_APPEND
	}

	if flags.Exclusive {
		mode |= api.O_EXCL
	}

	w, err := tryOpenDataObject(ctx, worker.TransferPool, remote, mode, flags.ReplicaNumber)
	if err != nil {
		worker.Error(ctx, name, remote, err)

		return
	}

	// Schedule the upload
	pw := &progressWriter{
		ctx: ctx,
		progress: Progress{
			Action:    TransferFile,
			Label:     name,
			Size:      0, // Size is unknown
			StartedAt: time.Now(),
		},
		handler: worker.options.ProgressHandler,
	}

	// When appending, the handle is positioned at the end of the existing data
	var start int64

	if appendToFile {
		start, err = w.Seek(0, io.SeekCurrent)
		if err != nil {
			worker.Error(ctx, name, remote, errors.Join(err, w.Close()))

			return
		}
	}

	ww := &CircularWriter{
		WriteSeekCloser: w,
		MaxThreads:      worker.options.MaxThreads,
		Reopen: func() (WriteSeekCloser, error) {
			return w.Reopen(nil, api.O_WRONLY)
		},
		offset: start,
	}

	err = errors.Join(copyBuffer(ww, r, pw), ww.Close())
	if err != nil {
		pw.Fail()

		// Never delete a pre-existing object that we were appending to
		if !appendToFile {
			err = errors.Join(err, apiWithReplicaNumber(worker.IndexPool, flags.ReplicaNumber).DeleteDataObject(ctx, remote, true))
		}

		worker.Error(ctx, name, remote, err)
	}

	_ = pw.Close()
}

// Download schedules the download of a remote file from the iRODS server using parallel transfers.
// The local file refers to the local file system. The remote file refers to an iRODS path.
// The call blocks until the transfer of all chunks has started.
func (worker *Worker) Download(ctx context.Context, local, remote string, flags Flags) {
	worker.download(ctx, local, remote, flags, time.Time{})
}

// download implements Download. A non-zero modTime is the already known
// modification time of the remote file, which saves a lookup for SyncModTime.
func (worker *Worker) download(ctx context.Context, local, remote string, flags Flags, modTime time.Time) {
	if worker.options.DryRun {
		worker.toWriter(ctx, &fileWriter{
			name: local,
			File: nil,
		}, remote, flags, modTime)

		return
	}

	mode := os.O_CREATE | os.O_WRONLY | os.O_TRUNC

	if flags.Exclusive {
		mode |= os.O_EXCL
	}

	w, err := os.OpenFile(local, mode, 0o600)
	if errors.Is(err, os.ErrExist) && flags.Exclusive {
		worker.Error(ctx, local, remote, fmt.Errorf("cannot download exclusively: %w", os.ErrExist))

		return
	} else if err != nil {
		worker.Error(ctx, local, remote, err)

		return
	}

	worker.toWriter(ctx, &fileWriter{
		name: local,
		File: w,
	}, remote, flags, modTime)
}

type Writer interface {
	Name() string
	io.WriterAt
	io.Closer
	Remove() error
	Touch(mtime time.Time) error
}

type ChecksumWriter interface {
	Writer
	Checksum(ctx context.Context) ([]byte, error)
}

type fileWriter struct {
	name string
	*os.File
}

func (w fileWriter) Name() string {
	return w.name
}

func (w fileWriter) Remove() error {
	return os.Remove(w.name)
}

func (w fileWriter) Touch(mtime time.Time) error {
	return os.Chtimes(w.name, time.Time{}, mtime)
}

func (w fileWriter) Checksum(ctx context.Context) ([]byte, error) {
	return Sha256Checksum(ctx, w.name)
}

// ToWriter schedules the download of a remote file from the iRODS server using parallel transfers.
// The remote file refers to an iRODS path.
// The call blocks until the transfer of all chunks has started.
func (worker *Worker) ToWriter(ctx context.Context, w Writer, remote string, flags Flags) {
	worker.toWriter(ctx, w, remote, flags, time.Time{})
}

func (worker *Worker) toWriter(ctx context.Context, w Writer, remote string, flags Flags, modTime time.Time) { //nolint:funlen // Download setup and cleanup are intentionally kept together.
	unlock, err := worker.lockStart(ctx)
	if err != nil {
		worker.Error(ctx, remote, w.Name(), err)

		return
	}
	defer unlock()

	r, err := apiWithReplicaNumber(worker.TransferPool, flags.ReplicaNumber).OpenDataObject(ctx, remote, api.O_RDONLY)
	if err != nil {
		if !worker.options.DryRun {
			err = errors.Join(err, w.Close(), w.Remove())
		}

		worker.Error(ctx, remote, w.Name(), err)

		return
	}

	size, err := findSize(r)
	if err != nil {
		err = errors.Join(err, r.Close())
		if !worker.options.DryRun {
			err = errors.Join(err, w.Close(), w.Remove())
		}

		worker.Error(ctx, remote, w.Name(), err)

		return
	}

	if worker.options.DryRun {
		defer r.Close()

		worker.transferProgress(ctx, ProgressLabel(ctx, remote, w.Name()), size)

		return
	}

	pw := worker.transferProgress(ctx, ProgressLabel(ctx, remote, w.Name()), size)

	ww := &WriterAtRangeWriter{WriterAt: w}

	rr := &ReopenRangeReader{
		ReadSeekCloser: r,
		Reopen: func() (io.ReadSeekCloser, error) {
			return r.Reopen(nil, api.O_RDONLY)
		},
	}

	wg := worker.copyRanges(ww, rr, pw, size)

	worker.wg.Go(func() error {
		defer pw.Close()

		err := errors.Join(wg.Wait(), rr.Close(), w.Close())
		if err != nil {
			pw.Fail()
		}

		// Retrieve the connection from the writer
		conn, closeErr := r.CloseReturnConnection()
		if err != nil || closeErr != nil {
			return worker.options.ErrorHandler(ctx, remote, w.Name(), errors.Join(err, closeErr, conn.Close()))
		}

		// Recreate an API instance using the retrieved connection
		a := ConnectionAsAPI(worker.TransferPool, conn)

		defer a.Close()

		return worker.finishDownload(ctx, a.API, w, remote, flags, modTime)
	})
}

func (worker *Worker) finishDownload(ctx context.Context, a *api.API, w Writer, remote string, flags Flags, modTime time.Time) error {
	a = apiWithReplicaNumber(a, flags.ReplicaNumber)
	if cw, ok := w.(ChecksumWriter); ok && flags.IntegrityChecksums {
		_, _, err := compareChecksums(ctx, cw.Checksum, func(ctx context.Context) ([]byte, error) {
			return a.Checksum(ctx, remote, false)
		})
		if err != nil {
			return worker.options.ErrorHandler(ctx, remote, w.Name(), errors.Join(err, w.Remove()))
		}
	}

	if !flags.SyncModTime {
		return nil
	}

	if modTime.IsZero() {
		obj, err := a.GetDataObject(ctx, remote)
		if err != nil {
			return worker.options.ErrorHandler(ctx, remote, w.Name(), err)
		}

		modTime = obj.ModTime()
	}

	if err := w.Touch(modTime); err != nil {
		return worker.options.ErrorHandler(ctx, remote, w.Name(), err)
	}

	return nil
}

func (worker *Worker) transferProgress(ctx context.Context, label string, size int64) *progressWriter {
	pw := &progressWriter{
		ctx: ctx,
		progress: Progress{
			Action:    TransferFile,
			Label:     label,
			Size:      size,
			StartedAt: time.Now(),
		},
		handler: worker.options.ProgressHandler,
	}

	if worker.options.DryRun {
		pw.progress.Transferred = size
		pw.progress.FinishedAt = time.Now()
		pw.progress.DryRun = true
	}

	pw.handler(ctx, pw.progress)

	return pw
}

func (worker *Worker) copyRanges(dst RangeWriter, src RangeReader, pw *progressWriter, size int64) *errgroup.Group {
	var wg errgroup.Group

	rangeSize := calculateRangeSize(size, worker.options.MaxThreads)

	for offset := int64(0); offset < size; offset += rangeSize {
		w := dst.Range(offset, rangeSize)
		r := src.Range(offset, rangeSize)

		wg.Go(func() error {
			return copyBufferSize(w, r, pw, min(rangeSize, size-offset))
		})
	}

	return &wg
}

func findSize(r interface {
	io.Seeker
	Size() (int64, error)
},
) (int64, error) {
	if size, err := r.Size(); err == nil {
		return size, nil
	}

	size, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}

	_, err = r.Seek(0, io.SeekStart)
	if err != nil {
		return 0, err
	}

	return size, nil
}

// ToStream schedules the download into a io.Writer from the iRODS server.
// The remote file refers to an iRODS path.
// The call blocks until the transfer has started.
func (worker *Worker) ToStream(ctx context.Context, name string, w io.Writer, remote string) {
	worker.ToStreamWithReplicaNumber(ctx, name, w, remote, nil)
}

// ToStreamWithReplicaNumber streams a data object from a selected replica.
func (worker *Worker) ToStreamWithReplicaNumber(ctx context.Context, name string, w io.Writer, remote string, replicaNumber *int) { //nolint:funlen // Streaming setup and cleanup are intentionally kept together.
	// Connections are acquired while streaming, so the lock is held until the stream has been read
	unlock, err := worker.lockStart(ctx)
	if err != nil {
		worker.Error(ctx, name, remote, err)

		return
	}

	unlockOnce := sync.OnceFunc(unlock)
	defer unlockOnce()

	r, err := apiWithReplicaNumber(worker.TransferPool, replicaNumber).OpenDataObject(ctx, remote, api.O_RDONLY)
	if err != nil {
		worker.Error(ctx, name, remote, err)

		return
	}

	size, err := findSize(r)
	if err != nil {
		worker.Error(ctx, name, remote, errors.Join(err, r.Close()))

		return
	}

	if worker.options.DryRun {
		defer r.Close()

		worker.transferProgress(ctx, name, size)

		return
	}

	// Schedule the download
	pw := &progressWriter{
		ctx: ctx,
		progress: Progress{
			Action:    TransferFile,
			Label:     name,
			Size:      size,
			StartedAt: time.Now(),
		},
		handler: worker.options.ProgressHandler,
	}

	pw.handler(ctx, pw.progress)

	rr := &CircularReader{
		ReadSeekCloser: r,
		MaxThreads:     worker.options.MaxThreads,
		Reopen: func() (io.ReadSeekCloser, error) {
			return r.Reopen(nil, api.O_RDONLY)
		},
		Size: size,
	}

	worker.wg.Go(func() error {
		defer unlockOnce()

		err := errors.Join(copyBufferSize(w, rr, pw, size), rr.Close())
		defer pw.Close()

		if err != nil {
			pw.Fail()

			return worker.options.ErrorHandler(ctx, name, remote, err)
		}

		return nil
	})
}

// RemoteCopy schedules a remote copy between two iRODS servers using parallel transfers.
// The remote files refer to an iRODS path.
// The call blocks until the transfer of all chunks has started.
func (worker *Worker) RemoteCopy(ctx context.Context, remote1, remote2 string, flags Flags) {
	var attributes AttributeChanges

	if options := copyAttributeWalkOptions(flags); len(options) > 0 { //nolint:nestif // Attribute validation intentionally stays with the copy setup.
		var err error

		sourceRecord, err := worker.TransferPool.GetRecord(ctx, remote1, options...)
		if err != nil {
			worker.Error(ctx, remote1, remote2, err)

			return
		}

		if sourceRecord.Type() != api.DataObjectType {
			worker.Error(ctx, remote1, remote2, api.ErrInvalidItemType)

			return
		}

		targetRecord, err := worker.RemoteTransferPool.GetRecord(ctx, remote2, options...)
		if err != nil && !errors.Is(err, api.ErrNoRowFound) {
			worker.Error(ctx, remote1, remote2, err)

			return
		}

		if targetRecord != nil && targetRecord.Type() != api.DataObjectType {
			worker.Error(ctx, remote1, remote2, api.ErrInvalidItemType)

			return
		}

		attributes, err = ComputeAttributeChanges(sourceRecord, targetRecord, flags, worker.remoteAttributeOptions())
		if err != nil {
			worker.Error(ctx, remote1, remote2, err)

			return
		}
	}

	worker.remoteCopy(ctx, remote1, remote2, flags, attributes, time.Time{})
}

func (worker *Worker) remoteCopy(ctx context.Context, remote1, remote2 string, flags Flags, attributes AttributeChanges, modTime time.Time) {
	unlock, err := worker.lockStart(ctx)
	if err != nil {
		worker.Error(ctx, remote1, remote2, err)

		return
	}
	defer unlock()

	// Find out size and other metadata of the source file (remote1) before proceeding with the remote copy.
	r, err := apiWithReplicaNumber(worker.TransferPool, flags.ReplicaNumber).OpenDataObject(ctx, remote1, api.O_RDONLY)
	if err != nil {
		worker.Error(ctx, remote1, remote2, err)

		return
	}

	size, err := r.Size()
	if err != nil {
		defer r.Close()

		worker.Error(ctx, remote1, remote2, err)

		return
	}

	if worker.options.DryRun {
		defer r.Close()

		worker.transferProgress(ctx, ProgressLabel(ctx, remote1, remote2), size)

		return
	}

	worker.remoteCopyFrom(ctx, r, remote1, remote2, size, flags, attributes, modTime)
}

func (worker *Worker) remoteCopyFrom(ctx context.Context, r api.File, remote1, remote2 string, size int64, flags Flags, attributes AttributeChanges, modTime time.Time) {
	mode := api.O_CREAT | api.O_WRONLY | api.O_TRUNC

	if flags.Exclusive {
		mode |= api.O_EXCL
	}

	w, err := tryOpenDataObject(ctx, worker.RemoteTransferPool, remote2, mode, nil)
	if err != nil {
		worker.Error(ctx, remote1, remote2, errors.Join(err, r.Close()))

		return
	}

	pw := worker.transferProgress(ctx, ProgressLabel(ctx, remote1, remote2), size)

	rr := &ReopenRangeReader{
		ReadSeekCloser: r,
		Reopen: func() (io.ReadSeekCloser, error) {
			return r.Reopen(nil, api.O_RDONLY)
		},
	}

	ww := &ReopenRangeWriter{
		WriteSeekCloser: w,
		Reopen: func() (WriteSeekCloser, error) {
			return w.Reopen(nil, api.O_WRONLY)
		},
	}

	wg := worker.copyRanges(ww, rr, pw, size)

	worker.wg.Go(func() error {
		defer pw.Close()

		err := errors.Join(wg.Wait(), rr.Close(), ww.Close())
		if err != nil {
			pw.Fail()
		}

		// Retrieve the connection from the reader
		conn, closeErr := r.CloseReturnConnection()
		if err != nil || closeErr != nil {
			return worker.options.ErrorHandler(ctx, remote1, remote2,
				errors.Join(err, closeErr, conn.Close(), w.Close(), worker.RemoteIndexPool.DeleteDataObject(ctx, remote2, true)),
			)
		}

		// Recreate an API instance using the retrieved connection
		a := ConnectionAsAPI(worker.TransferPool, conn)

		defer a.Close()

		return worker.finishRemoteCopy(ctx, a.API, w, remote1, remote2, flags, attributes, modTime)
	})
}

func (worker *Worker) finishRemoteCopy(ctx context.Context, a *api.API, w api.File, remote1, remote2 string, flags Flags, attributes AttributeChanges, modTime time.Time) error {
	var err error

	if flags.SyncModTime {
		if modTime.IsZero() {
			var obj *api.DataObject

			if obj, err = a.GetDataObject(ctx, remote1); err == nil {
				modTime = obj.ModTime()
			}
		}

		if err == nil {
			err = w.Touch(modTime)
		}
	}

	conn, closeErr := w.CloseReturnConnection()
	if err != nil || closeErr != nil {
		return worker.options.ErrorHandler(ctx, remote1, remote2, errors.Join(err, closeErr, conn.Close()))
	}

	b := ConnectionAsAPI(worker.RemoteTransferPool, conn)

	defer b.Close()

	if flags.IntegrityChecksums {
		_, _, err = compareChecksums(ctx, func(ctx context.Context) ([]byte, error) {
			return apiWithReplicaNumber(a, flags.ReplicaNumber).Checksum(ctx, remote1, false)
		}, func(ctx context.Context) ([]byte, error) {
			return b.Checksum(ctx, remote2, false)
		})
	}

	if err == nil {
		err = attributes.Apply(ctx, b.API, remote2)
	}

	if err == nil {
		return nil
	}

	err = errors.Join(err, b.DeleteDataObject(ctx, remote2, true))

	return worker.options.ErrorHandler(ctx, remote1, remote2, err)
}

// UploadDir uploads a local directory to the iRODS server using parallel transfers.
// The local file refers to the local file system. The remote file refers to an iRODS path.
// The call blocks until the source directory has been completely scanned.
func (worker *Worker) UploadDir(ctx context.Context, local, remote string, flags Flags) {
	if !worker.options.DryRun {
		if err := worker.IndexPool.CreateCollectionAll(ctx, remote); err != nil {
			worker.Error(ctx, local, remote, err)

			return
		}
	}

	queue := make(chan Task, worker.options.MaxQueued)

	// Execute the uploads
	worker.wg.Go(func() error {
		for u := range queue {
			if ctx.Err() != nil {
				continue
			}

			switch u.Action {
			case ComputeChecksum: // This is a special case for the progress handler, it doesn't correspond to an actual task

			case SyncMetadata:

			case SetModificationTime:
				worker.action(ctx, u, func() error { return worker.TransferPool.ModifyModificationTime(ctx, u.Target, u.ModTime) })

			case TransferFile:
				worker.uploadAction(ctx, u, flags)

			case RemoveFile:
				worker.action(ctx, u, func() error { return worker.TransferPool.DeleteDataObject(ctx, u.Target, flags.SkipTrash) })

			case RemoveDirectory:
				worker.action(ctx, u, func() error { return worker.TransferPool.DeleteCollection(ctx, u.Target, flags.SkipTrash) })

			case RemoveDirectoryAll:
				worker.action(ctx, u, func() error {
					return worker.TransferPool.DeleteCollectionAll(ctx, u.Target, flags.SkipTrash)
				})

			case CreateDirectory:
				worker.action(ctx, u, func() error { return worker.TransferPool.CreateCollection(ctx, u.Target) })
			}
		}

		return ctx.Err()
	})

	if err := worker.ComputeUploadDir(ctx, local, remote, queue, flags); err != nil {
		worker.Error(ctx, local, remote, err)
	}
}

func (worker *Worker) uploadAction(ctx context.Context, u Task, flags Flags) {
	if worker.options.DryRun {
		worker.log(ctx, u)

		return
	}

	r, err := os.Open(u.Source)
	if err != nil {
		worker.Error(ctx, u.Source, u.Target, err)

		return
	}

	worker.FromReader(ctx, &taskReader{
		task: u,
		File: r,
	}, u.Target, flags)
}

type taskReader struct {
	task Task
	*os.File
}

func (tr *taskReader) Name() string {
	return tr.task.Source
}

func (tr *taskReader) Size() int64 {
	info, err := tr.File.Stat()
	if err == nil {
		return info.Size()
	}

	return tr.task.Size
}

func (tr *taskReader) ModTime() time.Time {
	return tr.task.ModTime
}

func (tr *taskReader) Checksum(ctx context.Context) ([]byte, error) {
	if len(tr.task.Checksum) > 0 {
		return tr.task.Checksum, nil
	}

	return Sha256Checksum(ctx, tr.task.Source)
}

// DownloadDir downloads a remote directory from the iRODS server using parallel transfers.
// The local file refers to the local file system. The remote file refers to an iRODS path.
// The call blocks until the source directory has been completely scanned.
func (worker *Worker) DownloadDir(ctx context.Context, local, remote string, flags Flags) {
	if !worker.options.DryRun {
		if err := os.MkdirAll(local, 0o755); err != nil {
			worker.Error(ctx, local, remote, err)

			return
		}
	}

	queue := make(chan Task, worker.options.MaxQueued)

	// Execute the uploads
	worker.wg.Go(func() error {
		for u := range queue {
			if ctx.Err() != nil {
				continue
			}

			switch u.Action {
			case ComputeChecksum: // This is a special case for the progress handler, it doesn't correspond to an actual task

			case SyncMetadata:

			case SetModificationTime:
				worker.action(ctx, u, func() error { return os.Chtimes(u.Target, time.Time{}, u.ModTime) })

			case TransferFile:
				worker.downloadAction(ctx, u, flags)

			case RemoveFile, RemoveDirectory:
				worker.action(ctx, u, func() error { return os.Remove(u.Target) })

			case RemoveDirectoryAll:
				worker.action(ctx, u, func() error { return os.RemoveAll(u.Target) })

			case CreateDirectory:
				worker.action(ctx, u, func() error { return os.Mkdir(u.Target, 0o755) })
			}
		}

		return ctx.Err()
	})

	if err := worker.ComputeDownloadDir(ctx, remote, local, queue, flags); err != nil {
		worker.Error(ctx, remote, local, err)
	}
}

func (worker *Worker) downloadAction(ctx context.Context, u Task, flags Flags) {
	if worker.options.DryRun {
		worker.log(ctx, u)

		return
	}

	worker.download(ctx, u.Target, u.Source, flags, u.ModTime)
}

// RemoveDir removes a directory from the iRODS server entirely,
// but instead of calling the recursive RemoveCollection API,
// it handles the recursion client side. This allows the caller
// to track the deletion progress better.
// The call blocks until the source directory has been completely scanned.
func (worker *Worker) RemoveDir(ctx context.Context, remote string, flags Flags) {
	queue := make(chan Task, worker.options.MaxQueued)
	queueIn := registerProgress(ctx, queue, worker.options.ProgressHandler)

	// Execute the deletions
	worker.wg.Go(func() error {
		for u := range queue {
			if ctx.Err() != nil {
				continue
			}

			switch u.Action { //nolint:exhaustive
			case RemoveFile:
				worker.action(ctx, u, func() error { return worker.TransferPool.DeleteDataObject(ctx, u.Target, flags.SkipTrash) })

			case RemoveDirectory:
				worker.action(ctx, u, func() error { return worker.TransferPool.DeleteCollection(ctx, u.Target, flags.SkipTrash) })

			case RemoveDirectoryAll:
				worker.action(ctx, u, func() error {
					return worker.TransferPool.DeleteCollectionAll(ctx, u.Target, flags.SkipTrash)
				})
			}
		}

		return ctx.Err()
	})

	ch := make(chan *object)

	// Walk the directory
	worker.wg.Go(func() error {
		defer close(ch)

		return worker.IndexPool.Walk(ctx, remote, func(irodsPath string, record api.Record, err error) error {
			if err != nil {
				return worker.options.ErrorHandler(ctx, "", irodsPath, err)
			}

			ch <- &object{
				target: irodsPath,
				info:   record,
			}

			return nil
		}, api.LexographicalOrder, api.NoSkip)
	})

	defer close(queueIn)

	// Process the objects
	obj, ok := <-ch

	for ok {
		obj, ok = removeAll(ch, obj, queueIn, SynchronizeOptions{
			RemovePerDirectory: flags.RemovePerDirectory,
		})
	}
}

// ComputeChecksums computes the checksums of all files in a directory on the iRODS server.
// It handles the recursion client side, but individual files are processed server-side only.
// The call blocks until the source directory has been completely scanned.
func (worker *Worker) ComputeChecksums(ctx context.Context, remote string, flags Flags) {
	queue := make(chan Task, worker.options.MaxQueued)
	queueIn := registerProgress(ctx, queue, worker.options.ProgressHandler)

	// Execute the tasks
	worker.wg.Go(func() error {
		for u := range queue {
			if ctx.Err() != nil {
				continue
			}

			switch u.Action { //nolint:exhaustive
			case ComputeChecksum:
				worker.deferredAction(ctx, u, func(a *api.API) error {
					_, err := apiWithReplicaNumber(a, u.ReplicaNumber).Checksum(ctx, u.Target, true)

					return err
				})

			case TransferFile: // Actually we do VerifyChecksums here, but we want to report the progress as a transfer
				worker.deferredAction(ctx, u, func(a *api.API) error {
					return apiWithReplicaNumber(a, u.ReplicaNumber).VerifyChecksum(ctx, u.Target)
				})
			}
		}

		return ctx.Err()
	})

	// Walk the directory
	defer close(queueIn)

	err := worker.IndexPool.Walk(ctx, remote, func(irodsPath string, record api.Record, err error) error {
		if err != nil {
			return worker.options.ErrorHandler(ctx, "", irodsPath, err)
		}

		worker.computeChecksum(irodsPath, record, queueIn, flags)

		return nil
	}, api.NoSkip)
	if err != nil {
		worker.wg.Go(func() error {
			return err
		})
	}
}

func (worker *Worker) computeChecksum(irodsPath string, record api.Record, queue chan<- Task, flags Flags) {
	if record.IsDir() {
		return
	}

	if flags.ReplicaNumber != nil {
		worker.computeReplicaChecksum(irodsPath, record, queue, flags, flags.ReplicaNumber)

		return
	}

	obj, ok := record.Sys().(*api.DataObject)
	if !ok {
		worker.computeReplicaChecksum(irodsPath, record, queue, flags, nil)

		return
	}

	for _, replica := range obj.Replicas {
		replicaNumber := replica.Number
		worker.computeReplicaChecksum(irodsPath, record, queue, flags, &replicaNumber)
	}
}

func (worker *Worker) computeReplicaChecksum(irodsPath string, record api.Record, queue chan<- Task, flags Flags, replicaNumber *int) {
	_, hasChecksum := parseChecksumForReplica(record, replicaNumber)
	if hasChecksum && flags.CompareChecksums {
		queue <- Task{
			Action:        TransferFile, // TransferFile = verify checksum
			Target:        irodsPath,
			Size:          record.Size(), // Include the size for progress tracking
			ReplicaNumber: replicaNumber,
		}

		return
	} else if hasChecksum || !flags.IntegrityChecksums {
		return
	}

	queue <- Task{
		Action:        ComputeChecksum,
		Target:        irodsPath,
		Size:          record.Size(), // Include the size for progress tracking
		ReplicaNumber: replicaNumber,
	}
}

// Copy schedules a server-side copy of a single data object on the same iRODS server.
// Existing targets are overwritten unless Exclusive is set. IntegrityChecksums
// verifies the source and target checksums after copying. SyncModTime preserves
// the source modification time.
func (worker *Worker) Copy(ctx context.Context, remote1, remote2 string, flags Flags) {
	if !flags.CopyACL && (!flags.CopyMetadata || !flags.Delete) {
		worker.copyWithoutACL(ctx, remote1, remote2, flags)

		return
	}

	recordOptions := copyAttributeWalkOptions(flags)

	sourceRecord, err := worker.TransferPool.GetRecord(ctx, remote1, recordOptions...)
	if err != nil {
		worker.Error(ctx, remote1, remote2, err)

		return
	}

	if sourceRecord.Type() != api.DataObjectType {
		worker.Error(ctx, remote1, remote2, api.ErrInvalidItemType)

		return
	}

	targetRecord, err := worker.TransferPool.GetRecord(ctx, remote2, recordOptions...)
	if err != nil && !errors.Is(err, api.ErrNoRowFound) {
		worker.Error(ctx, remote1, remote2, err)

		return
	}

	if targetRecord != nil && targetRecord.Type() != api.DataObjectType {
		targetRecord = nil
	}

	attributes, err := ComputeAttributeChanges(sourceRecord, targetRecord, flags, AttributeOptions{SameZone: true})
	if err != nil {
		worker.Error(ctx, remote1, remote2, err)

		return
	}

	worker.copyObject(ctx, Task{
		Action:     TransferFile,
		Source:     remote1,
		Target:     remote2,
		Size:       sourceRecord.Size(),
		ModTime:    sourceRecord.ModTime(),
		Attributes: attributes,
	}, flags)
}

func (worker *Worker) copyWithoutACL(ctx context.Context, remote1, remote2 string, flags Flags) {
	source, err := worker.TransferPool.GetDataObject(ctx, remote1)
	if err != nil {
		worker.Error(ctx, remote1, remote2, err)

		return
	}

	task := Task{
		Action:  TransferFile,
		Source:  remote1,
		Target:  remote2,
		Size:    source.Size(),
		ModTime: source.ModTime(),
	}
	if flags.CopyMetadata {
		task.Attributes = AttributeChanges{
			ItemType:           api.DataObjectType,
			MetadataToCopyFrom: remote1,
		}
	}

	worker.copyObject(ctx, task, flags)
}

type copyDirCallbacks struct {
	copyObject     func(context.Context, Task, Flags)
	syncMetadata   func(context.Context, Task, Flags)
	copyCollection func(context.Context, Task, Flags) error
	compute        func(context.Context, string, string, chan<- Task, Flags) error
}

// CopyDir copies one directory to another on the same iRODS server.
// It handles the recursion client side, but individual files are copied server-side only.
// The call blocks until the source directory has been completely scanned.
func (worker *Worker) CopyDir(ctx context.Context, remote1, remote2 string, flags Flags) {
	if !worker.options.DryRun {
		if err := worker.IndexPool.CreateCollectionAll(ctx, remote2); err != nil {
			worker.Error(ctx, remote1, remote2, err)

			return
		}
	}

	if err := worker.copyRootAttributes(ctx, worker.IndexPool, worker.IndexPool, remote1, remote2, flags, AttributeOptions{SameZone: true}); err != nil {
		worker.Error(ctx, remote1, remote2, err)

		return
	}

	worker.copyDir(ctx, remote1, remote2, worker.TransferPool, copyDirCallbacks{
		copyObject:     worker.copyObject,
		syncMetadata:   worker.copyObjectMetadata,
		copyCollection: worker.copyCollection,
		compute:        worker.ComputeCopyDir,
	}, flags)
}

func (worker *Worker) copyDir(
	ctx context.Context, remote1, remote2 string, target *api.API,
	callbacks copyDirCallbacks, flags Flags,
) {
	queue := make(chan Task, worker.options.MaxQueued)

	// Execute the copy tasks.
	worker.wg.Go(func() error {
		for u := range queue {
			if ctx.Err() != nil {
				continue
			}

			switch u.Action {
			case ComputeChecksum:
			case TransferFile:
				callbacks.copyObject(ctx, u, flags)
			case SyncMetadata:
				callbacks.syncMetadata(ctx, u, flags)
			case SetModificationTime:
				worker.action(ctx, u, func() error { return target.ModifyModificationTime(ctx, u.Target, u.ModTime) })
			case RemoveFile:
				worker.action(ctx, u, func() error { return target.DeleteDataObject(ctx, u.Target, flags.SkipTrash) })
			case RemoveDirectory:
				worker.action(ctx, u, func() error { return target.DeleteCollection(ctx, u.Target, flags.SkipTrash) })
			case RemoveDirectoryAll:
				worker.action(ctx, u, func() error { return target.DeleteCollectionAll(ctx, u.Target, flags.SkipTrash) })
			case CreateDirectory:
				worker.action(ctx, u, func() error {
					return callbacks.copyCollection(ctx, u, flags)
				})
			}
		}

		return ctx.Err()
	})

	if err := callbacks.compute(ctx, remote1, remote2, queue, flags); err != nil {
		worker.Error(ctx, remote1, remote2, err)
	}
}

func (worker *Worker) copyObject(ctx context.Context, u Task, flags Flags) {
	worker.deferredAction(ctx, u, func(a *api.API) error {
		return worker.copyDataObject(ctx, a, u, flags)
	})
}

func (worker *Worker) copyObjectMetadata(ctx context.Context, u Task, flags Flags) {
	worker.deferredAction(ctx, u, func(a *api.API) error {
		return u.Attributes.Apply(ctx, a, u.Target)
	})
}

func (worker *Worker) remoteCopyObjectMetadata(ctx context.Context, u Task, _ Flags) {
	worker.action(ctx, u, func() error {
		return u.Attributes.Apply(ctx, worker.RemoteTransferPool, u.Target)
	})
}

func (worker *Worker) copyDataObject(ctx context.Context, a *api.API, u Task, flags Flags) error {
	if err := apiWithReplicaNumber(a, flags.ReplicaNumber).CopyDataObject(ctx, u.Source, u.Target, !flags.Exclusive); err != nil {
		return err
	}

	// Verify and set the modification time before applying ACLs, which might revoke our own access.
	if flags.IntegrityChecksums {
		if _, _, err := VerifyRemoteToRemote(apiWithReplicaNumber(a, flags.ReplicaNumber), a, worker.options.ProgressHandler)(ctx, u.Source, u.Target, nil, nil); err != nil {
			return err
		}
	}

	if flags.SyncModTime {
		if err := a.ModifyModificationTime(ctx, u.Target, u.ModTime); err != nil {
			return err
		}
	}

	return u.Attributes.Apply(ctx, a, u.Target)
}

// remoteAttributeOptions returns the attribute options for copies between the
// source and the remote server.
func (worker *Worker) remoteAttributeOptions() AttributeOptions {
	var opts AttributeOptions

	if worker.IndexPool != nil {
		opts.SourceZone = worker.IndexPool.Zone
	}

	if worker.RemoteIndexPool != nil {
		opts.TargetZone = worker.RemoteIndexPool.Zone
	}

	return opts
}

// copyCollection creates the target collection and applies the precomputed
// metadata and ACL changes to it.
func (worker *Worker) copyCollection(ctx context.Context, u Task, _ Flags) error {
	if err := worker.TransferPool.CreateCollection(ctx, u.Target); err != nil {
		return err
	}

	return u.Attributes.Apply(ctx, worker.TransferPool, u.Target)
}

func (worker *Worker) copyRootAttributes(ctx context.Context, sourceAPI, targetAPI *api.API, source, target string, flags Flags, opts AttributeOptions) error {
	if worker.options.DryRun || (!flags.CopyMetadata && !flags.CopyACL) {
		return nil
	}

	options := copyAttributeWalkOptions(flags)

	sourceRecord, err := sourceAPI.GetRecord(ctx, source, options...)
	if err != nil {
		return err
	}

	if sourceRecord.Type() != api.CollectionType {
		return api.ErrInvalidItemType
	}

	targetRecord, err := targetAPI.GetRecord(ctx, target, options...)
	if err != nil && !errors.Is(err, api.ErrNoRowFound) {
		return err
	}

	if targetRecord != nil && targetRecord.Type() != api.CollectionType {
		return api.ErrInvalidItemType
	}

	changes, err := ComputeAttributeChanges(sourceRecord, targetRecord, flags, opts)
	if err != nil {
		return err
	}

	return changes.Apply(ctx, targetAPI, target)
}

// RemoteCopyDir copies one collection to another on a different iRODS server.
// The worker needs to have OtherIndexPool and OtherTransferPool set.
// It handles the recursion client side. Files are streamed through the local client.
// The call blocks until the source directory has been completely scanned.
func (worker *Worker) RemoteCopyDir(ctx context.Context, remote1, remote2 string, flags Flags) {
	if !worker.options.DryRun {
		if err := worker.RemoteIndexPool.CreateCollectionAll(ctx, remote2); err != nil {
			worker.Error(ctx, remote1, remote2, err)

			return
		}
	}

	if err := worker.copyRootAttributes(ctx, worker.IndexPool, worker.RemoteIndexPool, remote1, remote2, flags, worker.remoteAttributeOptions()); err != nil {
		worker.Error(ctx, remote1, remote2, err)

		return
	}

	worker.copyDir(ctx, remote1, remote2, worker.RemoteTransferPool, copyDirCallbacks{
		copyObject:     worker.remoteCopyObject,
		syncMetadata:   worker.remoteCopyObjectMetadata,
		copyCollection: worker.remoteCopyCollection,
		compute:        worker.ComputeRemoteCopyDir,
	}, flags)
}

func (worker *Worker) remoteCopyObject(ctx context.Context, u Task, flags Flags) {
	if worker.options.DryRun {
		worker.log(ctx, u)

		return
	}

	worker.remoteCopy(ctx, u.Source, u.Target, flags, u.Attributes, u.ModTime)
}

// remoteCopyCollection creates the target collection on the remote server and
// applies the precomputed metadata and ACL changes to it.
func (worker *Worker) remoteCopyCollection(ctx context.Context, u Task, _ Flags) error {
	if err := worker.RemoteTransferPool.CreateCollection(ctx, u.Target); err != nil {
		return err
	}

	return u.Attributes.Apply(ctx, worker.RemoteTransferPool, u.Target)
}

// log logs a task without performing it, for dry-run mode.
func (worker *Worker) log(ctx context.Context, u Task) {
	now := time.Now()
	worker.options.ProgressHandler(ctx, Progress{
		Action:        u.Action,
		Label:         ProgressLabel(ctx, u.Source, u.Target),
		ReplicaNumber: u.ReplicaNumber,
		Size:          u.Size,
		StartedAt:     now,
		FinishedAt:    now,
		DryRun:        true,
	})
}

// Action performs a synchronous action using this worker's dry-run and progress
// settings. It does not wait for earlier asynchronous work.
func (worker *Worker) Action(ctx context.Context, task Task, callback func() error) {
	if err := ctx.Err(); err != nil {
		worker.Error(ctx, task.Source, task.Target, err)

		return
	}

	worker.action(ctx, task, callback)
}

// action runs a simple action and schedules an error
func (worker *Worker) action(ctx context.Context, u Task, callback func() error) {
	if worker.options.DryRun {
		worker.log(ctx, u)

		return
	}

	startTime := time.Now()

	worker.options.ProgressHandler(ctx, Progress{
		Action:        u.Action,
		Label:         ProgressLabel(ctx, u.Source, u.Target),
		ReplicaNumber: u.ReplicaNumber,
		StartedAt:     startTime,
		Size:          u.Size,
	})

	if err := callback(); err != nil {
		worker.options.ProgressHandler(ctx, Progress{
			Action:        u.Action,
			Label:         ProgressLabel(ctx, u.Source, u.Target),
			ReplicaNumber: u.ReplicaNumber,
			StartedAt:     startTime,
			FinishedAt:    time.Now(),
			Size:          u.Size,
			Failed:        true,
		})

		worker.Error(ctx, u.Source, u.Target, err)

		return
	}

	worker.options.ProgressHandler(ctx, Progress{
		Action:        u.Action,
		Label:         ProgressLabel(ctx, u.Source, u.Target),
		ReplicaNumber: u.ReplicaNumber,
		StartedAt:     startTime,
		FinishedAt:    time.Now(),
		Size:          u.Size,
		Transferred:   u.Size,
		Increment:     u.Size,
	})
}

// deferredAction runs a simple action that requires a connection and schedules an error.
func (worker *Worker) deferredAction(ctx context.Context, u Task, callback func(*api.API) error) {
	if worker.options.DryRun {
		worker.log(ctx, u)

		return
	}

	conn, err := worker.TransferPool.Connect(ctx)
	if err != nil {
		worker.Error(ctx, u.Source, u.Target, err)

		return
	}

	startTime := time.Now()

	worker.options.ProgressHandler(ctx, Progress{
		Action:        u.Action,
		Label:         ProgressLabel(ctx, u.Source, u.Target),
		ReplicaNumber: u.ReplicaNumber,
		Size:          u.Size,
		StartedAt:     startTime,
	})

	worker.wg.Go(func() error {
		a := ConnectionAsAPI(worker.TransferPool, conn)

		defer a.Close()

		if err := callback(a.API); err != nil {
			worker.options.ProgressHandler(ctx, Progress{
				Action:        u.Action,
				Label:         ProgressLabel(ctx, u.Source, u.Target),
				ReplicaNumber: u.ReplicaNumber,
				Size:          u.Size,
				StartedAt:     startTime,
				FinishedAt:    time.Now(),
				Failed:        true,
			})

			return worker.options.ErrorHandler(ctx, u.Source, u.Target, err)
		}

		worker.options.ProgressHandler(ctx, Progress{
			Action:        u.Action,
			Label:         ProgressLabel(ctx, u.Source, u.Target),
			ReplicaNumber: u.ReplicaNumber,
			Size:          u.Size,
			Increment:     u.Size,
			Transferred:   u.Size,
			StartedAt:     startTime,
			FinishedAt:    time.Now(),
		})

		return nil
	})
}

// Error schedules an error
func (worker *Worker) Error(ctx context.Context, source, target string, err error) {
	worker.wg.Go(func() error {
		return worker.options.ErrorHandler(ctx, source, target, err)
	})
}

// Progress triggers the progress handler with the given progress.
func (worker *Worker) Progress(ctx context.Context, progress Progress) {
	if worker.options.ProgressHandler != nil {
		worker.options.ProgressHandler(ctx, progress)
	}
}
