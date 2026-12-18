package transfer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kuleuven/iron/api"
	"golang.org/x/sync/errgroup"
)

type Action int

const (
	CreateDirectory Action = iota // CreateDirectory creates a Target directory
	TransferFile                  // TransferFile transfers a file from Source to Target
	RemoveFile                    // RemoveFile removes the Target file
	RemoveDirectory               // RemoveDirectory removes the Target directory
	// RemoveDirectoryAll removes a collection and all its remaining contents (data objects
	// and subcollections) with a single recursive server-side operation. It is used instead
	// of RemoveDirectory when Flags.RemovePerDirectory is set.
	RemoveDirectoryAll  // RemoveDirectoryAll removes the Target directory and all its contents
	ComputeChecksum     // ComputeChecksum computes the checksum of the Target file
	SetModificationTime // SetModificationTime sets the modification time of the Target file
	SyncMetadata        // SyncMetadata copies AVU metadata and ACLs for an unchanged object
)

func (a Action) Format(label string) string {
	switch a {
	case ComputeChecksum:
		return fmt.Sprintf("\x1B[36mc %s\x1B[0m", label)

	case SetModificationTime:
		return fmt.Sprintf("\x1B[35mt %s\x1B[0m", label)

	case SyncMetadata:
		return fmt.Sprintf("\x1B[35ma %s\x1B[0m", label)

	case CreateDirectory:
		return fmt.Sprintf("\x1B[34m+ %s/\x1B[0m", label)

	case TransferFile:
		return fmt.Sprintf("+ %s", label)

	case RemoveFile:
		return fmt.Sprintf("\x1B[31m- %s\x1B[0m", label)

	case RemoveDirectory, RemoveDirectoryAll:
		return fmt.Sprintf("\x1B[33m- %s/\x1B[0m", label)

	default:
		return label
	}
}

type Task struct {
	Action         Action
	Source, Target string
	Size           int64
	Checksum       []byte
	ReplicaNumber  *int
	ModTime        time.Time
	Attributes     AttributeChanges
}

type object struct {
	source string
	target string
	info   os.FileInfo
}

// ComputeUploadDir schedules tasks to synchronize a local directory to a
// collection on the iRODS server. All individual actions are appended to the queue.
// The Direction dictates the order of deletes and transfers. The deleteFirst parameter
// indicates whether to delete files first before retransferring, or whether files might
// be updated in place.
// Local paths are cleaned to match the paths produced by filepath.Walk.
// The call blocks until the source directory has been completely scanned.
func (worker *Worker) ComputeUploadDir(ctx context.Context, local, remote string, queue chan<- Task, flags Flags) error { //nolint:dupl,funlen
	local = filepath.Clean(local)
	lch := make(chan *object)
	rch := make(chan *object)

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	wg, ctx := errgroup.WithContext(ctx)

	// Walk through the remote directory
	wg.Go(func() error {
		defer close(rch)

		err := worker.IndexPool.Walk(ctx, remote, func(irodsPath string, record api.Record, err error) error {
			path := toLocalPath(local, strings.TrimPrefix(irodsPath, remote))

			if err != nil {
				return worker.options.ErrorHandler(ctx, path, irodsPath, err)
			}

			return sendObject(ctx, rch, &object{path, irodsPath, record})
		}, api.LexographicalOrder, api.NoSkip)
		if err != nil {
			cancel(err)
		}

		return err
	})

	// Walk through the local directory
	wg.Go(func() error {
		defer close(lch)

		err := filepath.Walk(local, func(path string, info os.FileInfo, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			relpath, relErr := filepath.Rel(local, path)
			if relErr != nil {
				return relErr
			}

			irodsPath := toIrodsPath(remote, relpath)

			if err != nil {
				return worker.options.ErrorHandler(ctx, path, irodsPath, err)
			}

			return sendObject(ctx, lch, &object{path, irodsPath, info})
		})
		if err != nil {
			cancel(err)
		}

		return err
	})

	// Process the records
	wg.Go(func() error {
		opts := SynchronizeOptions{
			Exclusive:                        flags.Exclusive,
			OnlyIfNewer:                      flags.OnlyIfNewer,
			CompareChecksums:                 flags.CompareChecksums,
			Delete:                           flags.Delete,
			DisableUpdateInPlace:             flags.DisableUpdateInPlace,
			RemovePerDirectory:               flags.RemovePerDirectory,
			SyncModTimeForIdenticalChecksums: flags.SyncModTime,
			FilterPatterns:                   flags.FilterPatterns,
			IgnorePatterns:                   flags.IgnorePatterns,
			ChecksumVerify:                   VerifyLocalToRemote(worker.IndexPool, worker.options.ProgressHandler),
			ErrorHandler:                     worker.options.ErrorHandler,
		}

		return Synchronize(ctx, checkOrder(ctx, lch), checkOrder(ctx, rch), registerProgress(ctx, queue, worker.options.ProgressHandler), opts)
	})

	return wg.Wait()
}

// ComputeDownloadDir schedules tasks to synchronize a collection on the iRODS
// server to a local directory. All individual actions are appended to the queue.
// The Direction dictates the order of deletes and transfers. The deleteFirst parameter
// indicates whether to delete files first before retransferring, or whether files might
// be updated in place.
// Local paths are cleaned to match the paths produced by filepath.Walk.
// The call blocks until the source directory has been completely scanned.
func (worker *Worker) ComputeDownloadDir(ctx context.Context, remote, local string, queue chan<- Task, flags Flags) error { //nolint:dupl,funlen
	local = filepath.Clean(local)
	lch := make(chan *object)
	rch := make(chan *object)

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	wg, ctx := errgroup.WithContext(ctx)

	// Walk through the remote directory
	wg.Go(func() error {
		defer close(rch)

		err := worker.IndexPool.Walk(ctx, remote, func(irodsPath string, record api.Record, err error) error {
			path := toLocalPath(local, strings.TrimPrefix(irodsPath, remote))

			if err != nil {
				return worker.options.ErrorHandler(ctx, irodsPath, path, err)
			}

			return sendObject(ctx, rch, &object{irodsPath, path, record})
		}, api.LexographicalOrder, api.NoSkip)
		if err != nil {
			cancel(err)
		}

		return err
	})

	// Walk through the local directory
	wg.Go(func() error {
		defer close(lch)

		err := filepath.Walk(local, func(path string, info os.FileInfo, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			relpath, relErr := filepath.Rel(local, path)
			if relErr != nil {
				return relErr
			}

			irodsPath := toIrodsPath(remote, relpath)

			if err != nil {
				return worker.options.ErrorHandler(ctx, irodsPath, path, err)
			}

			return sendObject(ctx, lch, &object{irodsPath, path, info})
		})
		if err != nil {
			cancel(err)
		}

		return err
	})

	// Process the records
	wg.Go(func() error {
		opts := SynchronizeOptions{
			Exclusive:                        flags.Exclusive,
			OnlyIfNewer:                      flags.OnlyIfNewer,
			CompareChecksums:                 flags.CompareChecksums,
			Delete:                           flags.Delete,
			DisableUpdateInPlace:             flags.DisableUpdateInPlace,
			RemovePerDirectory:               flags.RemovePerDirectory,
			SyncModTimeForIdenticalChecksums: flags.SyncModTime,
			FilterPatterns:                   flags.FilterPatterns,
			IgnorePatterns:                   flags.IgnorePatterns,
			ChecksumVerify:                   VerifyRemoteToLocal(worker.IndexPool, worker.options.ProgressHandler),
			ErrorHandler:                     worker.options.ErrorHandler,
		}

		return Synchronize(ctx, checkOrder(ctx, rch), checkOrder(ctx, lch), registerProgress(ctx, queue, worker.options.ProgressHandler), opts)
	})

	return wg.Wait()
}

// ComputeCopyDir schedules tasks to synchronize a collection to another
// collection on the same iRODS server. All individual actions are appended to the queue.
// The deleteFirst parameter indicates whether to delete files first before retransferring,
// or whether files might be updated in place.
// The call blocks until the source directory has been completely scanned.
func (worker *Worker) ComputeCopyDir(ctx context.Context, remote1, remote2 string, queue chan<- Task, flags Flags) error {
	r1ch, r2ch := make(chan *object), make(chan *object)
	walkOptions := copyWalkOptions(flags)

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	wg, ctx := errgroup.WithContext(ctx)

	// Walk through the source directory
	wg.Go(func() error {
		defer close(r1ch)

		err := worker.IndexPool.Walk(ctx, remote1, func(source string, record api.Record, err error) error {
			target := remote2 + strings.TrimPrefix(source, remote1)

			if err != nil {
				return worker.options.ErrorHandler(ctx, source, target, err)
			}

			return sendObject(ctx, r1ch, &object{source, target, record})
		}, walkOptions...)
		if err != nil {
			cancel(err)
		}

		return err
	})

	// Walk through the target directory
	wg.Go(func() error {
		defer close(r2ch)

		err := worker.IndexPool.Walk(ctx, remote2, func(target string, record api.Record, err error) error {
			source := remote1 + strings.TrimPrefix(target, remote2)

			if err != nil {
				return worker.options.ErrorHandler(ctx, source, target, err)
			}

			return sendObject(ctx, r2ch, &object{source, target, record})
		}, walkOptions...)
		if err != nil {
			cancel(err)
		}

		return err
	})

	// Process the records
	wg.Go(func() error {
		opts := worker.copySynchronizeOptions(flags, AttributeOptions{SameZone: true}, worker.IndexPool)
		opts.DisableUpdateInPlace = true

		return Synchronize(ctx, checkOrder(ctx, r1ch), checkOrder(ctx, r2ch), registerProgress(ctx, queue, worker.options.ProgressHandler), opts)
	})

	return wg.Wait()
}

// ComputeRemoteCopyDir schedules tasks to synchronize a collection to a
// collection on a different iRODS server. All individual actions are appended to the queue.
// The deleteFirst parameter indicates whether to delete files first before retransferring,
// or whether files might be updated in place.
// The call blocks until the source directory has been completely scanned.
func (worker *Worker) ComputeRemoteCopyDir(ctx context.Context, remote1, remote2 string, queue chan<- Task, flags Flags) error {
	r1ch, r2ch := make(chan *object), make(chan *object)
	walkOptions := copyWalkOptions(flags)

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	wg, ctx := errgroup.WithContext(ctx)

	// Walk through the source directory
	wg.Go(func() error {
		defer close(r1ch)

		err := worker.IndexPool.Walk(ctx, remote1, func(source string, record api.Record, err error) error {
			target := remote2 + strings.TrimPrefix(source, remote1)

			if err != nil {
				return worker.options.ErrorHandler(ctx, source, target, err)
			}

			return sendObject(ctx, r1ch, &object{source, target, record})
		}, walkOptions...)
		if err != nil {
			cancel(err)
		}

		return err
	})

	// Walk through the target directory
	wg.Go(func() error {
		defer close(r2ch)

		err := worker.RemoteIndexPool.Walk(ctx, remote2, func(target string, record api.Record, err error) error {
			source := remote1 + strings.TrimPrefix(target, remote2)

			if err != nil {
				return worker.options.ErrorHandler(ctx, source, target, err)
			}

			return sendObject(ctx, r2ch, &object{source, target, record})
		}, walkOptions...)
		if err != nil {
			cancel(err)
		}

		return err
	})

	// Process the records
	wg.Go(func() error {
		opts := worker.copySynchronizeOptions(flags, worker.remoteAttributeOptions(), worker.RemoteIndexPool)

		return Synchronize(ctx, checkOrder(ctx, r1ch), checkOrder(ctx, r2ch), registerProgress(ctx, queue, worker.options.ProgressHandler), opts)
	})

	return wg.Wait()
}

// copySynchronizeOptions returns the synchronization options for copying
// between iRODS collections on the index pool and the given target pool.
func (worker *Worker) copySynchronizeOptions(flags Flags, attributes AttributeOptions, target *api.API) SynchronizeOptions {
	return SynchronizeOptions{
		Exclusive:                        flags.Exclusive,
		OnlyIfNewer:                      flags.OnlyIfNewer,
		CompareChecksums:                 flags.CompareChecksums,
		ResyncMetadata:                   flags.CopyMetadata || flags.CopyACL,
		DeferDirectoryAttributes:         true,
		CopyMetadata:                     flags.CopyMetadata,
		CopyACL:                          flags.CopyACL,
		MapACLZone:                       flags.MapACLZone,
		Attributes:                       attributes,
		Delete:                           flags.Delete,
		DisableUpdateInPlace:             flags.DisableUpdateInPlace,
		RemovePerDirectory:               flags.RemovePerDirectory,
		SyncModTimeForIdenticalChecksums: flags.SyncModTime,
		FilterPatterns:                   flags.FilterPatterns,
		IgnorePatterns:                   flags.IgnorePatterns,
		ChecksumVerify:                   VerifyRemoteToRemote(worker.IndexPool, target, worker.options.ProgressHandler),
		ErrorHandler:                     worker.options.ErrorHandler,
	}
}

func copyWalkOptions(flags Flags) []api.WalkOption {
	return append([]api.WalkOption{api.LexographicalOrder, api.NoSkip}, copyAttributeWalkOptions(flags)...)
}

func copyAttributeWalkOptions(flags Flags) []api.WalkOption {
	var options []api.WalkOption

	if flags.CopyMetadata {
		options = append(options, api.FetchMetadata)
	}

	if flags.CopyACL {
		options = append(options, api.FetchAccess)
	}

	return options
}

func toIrodsPath(base, path string) string {
	if path == "" || path == "." {
		return base
	}

	return base + "/" + strings.Join(strings.Split(path, string(os.PathSeparator)), "/")
}

func toLocalPath(base, path string) string {
	return filepath.Join(base, filepath.FromSlash(path))
}

type SynchronizeOptions struct {
	// Exclusive indicates whether the synchronization should be exclusive.
	// If set, no file in the target will be overwritten.
	Exclusive bool

	// OnlyIfNewer indicates whether files should only be synchronized if the source file is newer than the target file.
	OnlyIfNewer bool

	// CompareChecksums indicates whether checksums should be compared to determine if files are identical.
	CompareChecksums bool

	// Delete indicates whether files should be deleted if they are not present in the source.
	Delete bool

	// DisableUpdateInPlace indicates whether files should be updated in place or not.
	// If set, a data object will be removed and a new data object will be created, instead of updating the original object.
	DisableUpdateInPlace bool

	// RemovePerDirectory indicates that, when removing a directory recursively (RemoveDir),
	// each collection should be removed with a single recursive server-side operation
	// (DeleteCollectionAll) instead of removing every data object individually. Data objects
	// are not removed individually in this mode, since they are removed along with their
	// parent collection.
	RemovePerDirectory bool

	// SyncModTimeForIdenticalChecksums indicates whether the modification time of files should be synchronized,
	// in case the source and target files are considered equal but differ in their modification times.
	// Only applies when CompareChecksums is enabled.
	SyncModTimeForIdenticalChecksums bool

	// ResyncMetadata indicates whether attributes should be synchronized for unchanged objects.
	ResyncMetadata bool

	// DeferDirectoryAttributes delays the attribute changes of collections until
	// all their contents have been handled, by scheduling them as a SyncMetadata task
	// at that point. Applying ACLs earlier could revoke the access that is needed to
	// populate the collection. Only has an effect if CopyMetadata or CopyACL is set.
	DeferDirectoryAttributes bool

	// CopyMetadata and CopyACL select which attributes to include when synchronizing.
	CopyMetadata bool
	CopyACL      bool

	// MapACLZone maps ACL principals of the source zone to the target zone.
	MapACLZone bool

	// Attributes describes the source and target zones for attribute synchronization.
	Attributes AttributeOptions

	// FilterPatterns indicates patterns to include.
	// The pattern syntax is the same as filepath.Match. The matching is done against the base name of the file, directories are always included.
	// If multiple patterns are specified, a file must match at least one of them to be included.
	FilterPatterns []string

	// IgnorePatterns indicates patterns to ignore.
	// The pattern syntax is the same as filepath.Match. The matching is done against the base name of the file or directory.
	// IgnorePatterns takes precedence over FilterPatterns. If a file or directory matches an ignore pattern, it will be excluded even if it matches an include pattern.
	IgnorePatterns []string

	// ChecksumVerify indicates the function used to verify checksums.
	// If set, it will be used to compare the checksums of the files to determine if they are identical.
	ChecksumVerify CompareFunc

	// ErrorHandler indicates the function used to handle errors that occur during synchronization.
	// If set, it will be called with the error and the corresponding object.
	ErrorHandler func(ctx context.Context, source, target string, err error) error
}

func Synchronize(ctx context.Context, left, right <-chan *object, queue chan<- Task, opts SynchronizeOptions) error { //nolint:gocyclo,funlen // This merge loop intentionally handles all synchronization states.
	defer close(queue)

	leftObject, hasLeft := <-left
	rightObject, hasRight := <-right

	deferred := newDeferredDirs(opts.DeferDirectoryAttributes)

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		// Schedule the attributes of the collections that have been completely handled
		deferred.flush(nextTarget(leftObject, hasLeft, rightObject, hasRight), queue)

		switch {
		case !hasLeft && !hasRight:
			return nil

		case hasLeft && opts.shouldIgnore(leftObject):
			leftObject, hasLeft = skipAll(left, leftObject)

		case hasRight && opts.shouldIgnore(rightObject):
			rightObject, hasRight = skipAll(right, rightObject)

		case !hasLeft, hasRight && api.ComparePaths(leftObject.target, rightObject.target) > 0:
			rightObject, hasRight = removeOrSkipTarget(right, rightObject, queue, opts)

		case !hasRight, api.ComparePaths(leftObject.target, rightObject.target) < 0:
			if err := transferNewCollectionOrObject(leftObject, queue, opts, deferred); err != nil {
				return err
			}

			leftObject, hasLeft = <-left

		case leftObject.target != rightObject.target:
			panic(fmt.Errorf("expected same target: %s != %s", leftObject.target, rightObject.target))

		case leftObject.info.IsDir() && rightObject.info.IsDir():
			if err := queueMetadataSync(leftObject, rightObject, queue, opts, deferred); err != nil {
				return err
			}

			leftObject, hasLeft = <-left
			rightObject, hasRight = <-right

		case opts.Exclusive:
			leftObject, hasLeft = skipAll(left, leftObject)
			rightObject, hasRight = skipAll(right, rightObject)

		case !leftObject.info.IsDir() && !leftObject.info.Mode().IsRegular():
			leftObject, hasLeft = <-left

		case leftObject.info.Mode()&os.ModeType != rightObject.info.Mode()&os.ModeType:
			rightObject, hasRight = removeAll(right, rightObject, queue, opts)

		default:
			if err := compareAndTransferObject(ctx, leftObject, rightObject, queue, opts); err != nil {
				return err
			}

			leftObject, hasLeft = <-left
			rightObject, hasRight = <-right
		}
	}
}

func newDeferredDirs(enable bool) *deferredDirs {
	if !enable {
		return nil
	}

	return &deferredDirs{}
}

// deferredDirs keeps the attribute changes of the collections that are being
// processed. Collections are visited in lexicographical order, so the pending
// collections always form a chain of nested collections, innermost last.
type deferredDirs struct {
	stack []Task
}

func (d *deferredDirs) push(task Task) {
	d.stack = append(d.stack, task)
}

// flush schedules the attribute changes of all collections that do not contain next,
// innermost first. An empty next flushes everything. It is safe to call on a nil receiver.
func (d *deferredDirs) flush(next string, queue chan<- Task) {
	if d == nil {
		return
	}

	for len(d.stack) > 0 {
		task := d.stack[len(d.stack)-1]

		if next != "" && isUnder(next, task.Target) {
			return
		}

		d.stack = d.stack[:len(d.stack)-1]

		queue <- task
	}
}

// isUnder returns whether path is located inside the collection dir.
func isUnder(path, dir string) bool {
	return strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// nextTarget returns the path of the object that will be processed next, or an empty string if there are none.
func nextTarget(left *object, hasLeft bool, right *object, hasRight bool) string {
	switch {
	case hasLeft && hasRight:
		if api.ComparePaths(left.target, right.target) <= 0 {
			return left.target
		}

		return right.target
	case hasLeft:
		return left.target
	case hasRight:
		return right.target
	default:
		return ""
	}
}

// queueMetadataSync schedules the attribute changes of an existing object.
// If deferred is not nil, the changes of a collection are registered there instead.
func queueMetadataSync(source, target *object, queue chan<- Task, opts SynchronizeOptions, deferred *deferredDirs) error {
	if !opts.ResyncMetadata || (!opts.CopyMetadata && !opts.CopyACL) {
		return nil
	}

	sourceRecord, targetRecord := recordFrom(source.info), recordFrom(target.info)
	if sourceRecord == nil || targetRecord == nil {
		return fmt.Errorf("metadata synchronization requires source and target records for %q", source.target)
	}

	attributes, err := opts.computeAttributeChanges(sourceRecord, targetRecord)
	if err != nil {
		return err
	}

	if !attributes.HasChanges() {
		return nil
	}

	task := Task{
		Action:     SyncMetadata,
		Source:     source.source,
		Target:     source.target,
		Attributes: attributes,
	}

	if deferred != nil && source.info.IsDir() {
		deferred.push(task)

		return nil
	}

	queue <- task

	return nil
}

func (opts SynchronizeOptions) computeAttributeChanges(source, target api.Record) (AttributeChanges, error) {
	return ComputeAttributeChanges(source, target, Flags{
		CopyMetadata: opts.CopyMetadata,
		CopyACL:      opts.CopyACL,
		MapACLZone:   opts.MapACLZone,
		Delete:       opts.Delete,
	}, opts.Attributes)
}

func removeOrSkipTarget(right <-chan *object, obj *object, queue chan<- Task, opts SynchronizeOptions) (*object, bool) {
	if opts.Delete {
		return removeAll(right, obj, queue, opts)
	}

	return skipAll(right, obj)
}

func (opts SynchronizeOptions) shouldIgnore(obj *object) bool {
	// Ignore files from ignore globs
	for _, pattern := range opts.IgnorePatterns {
		if matched, matchErr := filepath.Match(pattern, obj.info.Name()); matchErr != nil {
			continue
		} else if matched {
			return true
		}
	}

	// FilterPatterns never applies to directories.
	if obj.info.IsDir() {
		return false
	}

	var hasFilterPatterns bool

	// Filter files based on filter globs
	// But skip empty patterns
	for _, pattern := range opts.FilterPatterns {
		if pattern == "" {
			continue
		}

		hasFilterPatterns = true

		if matched, matchErr := filepath.Match(pattern, obj.info.Name()); matchErr != nil {
			continue
		} else if matched {
			return false
		}
	}

	// If no filter patterns are specified, do not filter any files
	return hasFilterPatterns
}

func compareAndTransferObject(ctx context.Context, left, right *object, queue chan<- Task, opts SynchronizeOptions) error { //nolint:funlen
	var checksum []byte

	modTimeCompare := left.info.ModTime().Truncate(time.Second).Compare(right.info.ModTime().Truncate(time.Second))

	switch {
	case left.info.IsDir(), !left.info.Mode().IsRegular():
		return nil

	case opts.OnlyIfNewer && modTimeCompare < 0:
		return nil

	case left.info.Size() != right.info.Size():
		// Retransfer

	case opts.CompareChecksums:
		var err error

		checksum, _, err = opts.ChecksumVerify(ctx, left.source, left.target, left.info, right.info)
		if err == nil {
			if err := queueMetadataSync(left, right, queue, opts, nil); err != nil {
				return err
			}

			if !opts.SyncModTimeForIdenticalChecksums || modTimeCompare == 0 {
				return nil
			}

			// Still set metadata in sync
			queue <- Task{
				Action:  SetModificationTime,
				Source:  left.source,
				Target:  left.target,
				ModTime: left.info.ModTime(),
			}

			return nil
		}

		if errors.Is(err, ErrChecksumMismatch) {
			break
		}

		err = opts.ErrorHandler(ctx, left.source, left.target, err)
		if err == nil {
			break
		}

		return err

	case modTimeCompare == 0:
		if err := queueMetadataSync(left, right, queue, opts, nil); err != nil {
			return err
		}

		return nil
	}

	if opts.DisableUpdateInPlace {
		queue <- Task{
			Action: RemoveFile,
			Source: left.source,
			Target: left.target,
		}
	}

	targetRecord := recordFrom(right.info)
	if opts.DisableUpdateInPlace {
		targetRecord = nil
	}

	attributes, err := opts.computeAttributeChanges(recordFrom(left.info), targetRecord)
	if err != nil {
		return err
	}

	queue <- Task{
		Action:     TransferFile,
		Source:     left.source,
		Target:     left.target,
		Size:       left.info.Size(),
		ModTime:    left.info.ModTime(),
		Checksum:   checksum,
		Attributes: attributes,
	}

	return nil
}

// removeAll recursively queues removal tasks for obj and, if obj is a directory, its
// descendants. If Flags.RemovePerDirectory is set, a directory is removed together with
// its descendants using a single recursive server-side operation (see RemoveDir), so
// individual data objects directly inside a directory do not need their own RemoveFile
// task. Since that recursive operation may not scale to an unbounded number of objects,
// only the first maxPerDirectorySkip data objects encountered directly inside a given
// directory are skipped this way; any further data objects in that directory are still
// queued for individual removal. The count resets for each directory.
func removeAll(ch <-chan *object, obj *object, queue chan<- Task, opts SynchronizeOptions) (*object, bool) {
	if obj.info.IsDir() {
		next, ok := <-ch

		skipped := 0

		for ok && strings.HasPrefix(next.target, obj.target+"/") {
			if opts.RemovePerDirectory && !next.info.IsDir() && skipped < maxPerDirectorySkip {
				skipped++

				next, ok = <-ch

				continue
			}

			next, ok = removeAll(ch, next, queue, opts)
		}

		action := RemoveDirectory
		if opts.RemovePerDirectory && skipped > 0 {
			action = RemoveDirectoryAll
		}

		queue <- Task{
			Action: action,
			Source: obj.source,
			Target: obj.target,
		}

		return next, ok
	}

	queue <- Task{
		Action: RemoveFile,
		Source: obj.source,
		Target: obj.target,
	}

	obj, ok := <-ch

	return obj, ok
}

func skipAll(ch <-chan *object, obj *object) (*object, bool) {
	slog.Debug("skipping", "target", obj.target, "info", fmt.Sprint(obj.info))

	next, ok := <-ch

	if obj.info.IsDir() {
		for ok && strings.HasPrefix(next.target, obj.target+"/") {
			slog.Debug("skipping", "target", next.target, "info", fmt.Sprint(next.info))

			next, ok = <-ch
		}
	}

	return next, ok
}

func transferNewCollectionOrObject(obj *object, queue chan<- Task, opts SynchronizeOptions, deferred *deferredDirs) error {
	if obj.info.IsDir() {
		attributes, err := opts.computeAttributeChanges(recordFrom(obj.info), nil)
		if err != nil {
			return err
		}

		if deferred != nil && attributes.HasChanges() {
			queue <- Task{Action: CreateDirectory, Source: obj.source, Target: obj.target}

			deferred.push(Task{Action: SyncMetadata, Source: obj.source, Target: obj.target, Attributes: attributes})

			return nil
		}

		queue <- Task{
			Action:     CreateDirectory,
			Source:     obj.source,
			Target:     obj.target,
			Attributes: attributes,
		}

		return nil
	}

	// Ignore non-regular files
	if !obj.info.Mode().IsRegular() {
		return nil
	}

	attributes, err := opts.computeAttributeChanges(recordFrom(obj.info), nil)
	if err != nil {
		return err
	}

	queue <- Task{
		Action:     TransferFile,
		Source:     obj.source,
		Target:     obj.target,
		Size:       obj.info.Size(),
		ModTime:    obj.info.ModTime(),
		Attributes: attributes,
	}

	return nil
}

func recordFrom(info os.FileInfo) api.Record {
	record, _ := info.(api.Record)

	return record
}

func sendObject(ctx context.Context, ch chan<- *object, obj *object) error {
	select {
	case ch <- obj:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func checkOrder(ctx context.Context, ch <-chan *object) <-chan *object {
	out := make(chan *object)

	go func() {
		defer close(out)

		var prev *object

		for {
			select {
			case <-ctx.Done():
				return
			case obj, ok := <-ch:
				if !ok {
					return
				}

				if prev != nil && api.ComparePaths(prev.target, obj.target) >= 0 {
					slog.Error("expected lexicographical order", "prev", prev.target, "curr", obj.target)
				}

				prev = obj

				select {
				case out <- obj:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	return out
}

func registerProgress(ctx context.Context, queue chan<- Task, progressHandler func(context.Context, Progress)) chan<- Task {
	if progressHandler == nil {
		return queue
	}

	out := make(chan Task)

	go func() {
		defer close(queue)

		for task := range out {
			progressHandler(ctx, Progress{
				Action:        task.Action,
				Label:         ProgressLabel(ctx, task.Source, task.Target),
				Size:          task.Size,
				ReplicaNumber: task.ReplicaNumber,
			})

			queue <- task
		}
	}()

	return out
}
