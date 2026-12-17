# TODO

Known issues found during a code review, that have not been fixed yet.
Grouped by area, roughly in order of importance within each group.

## Concurrency and resources

- `api/handle.go`: the keepalive request uses `context.Background()` and can block
  `Close()`. `doTruncate`, `doTouch` and `getReplicaAccessInfo` use `object.ctx` and
  fail after cancellation; `doTouch` is skipped if `doTruncate` fails.
- `conn.go`: `startup()`'s `CloseOnCancel` races on `c.transport`.
- `transfer/helper.go` `ConnectionAsAPI`: ignores `ctx`, panics if closed while a
  connection is checked out, discards the `Close` error.

## Security and credentials

- `prompt.go` `prompt.Print`: opens server-supplied URLs without confirmation, and
  never reaps the child process.
- `conn.go`: `authenticateNativeDeprecated` logs the challenge response.
- `prompt.Ask` handles input byte by byte (corrupts non-ASCII, `\r\n`, partial EOF);
  `scramble.EncodeIrodsA` truncates runes to bytes.

## Data integrity (`transfer`)

- (Ignore) `Synchronize`: an invalid `FilterPatterns` / `IgnorePatterns` glob is silently
  swallowed (an invalid filter excludes everything).
- (Ignore)`ToWriter` and `finishRemoteCopy`: partial output is left behind when `Close`,
  `Touch` or `SyncModTime` fails.
- `ReplicaNumber` is ignored in `finishUpload` and `finishDownload`.
- `DryRun` is ignored by `FromStream` and `ToStream`; `transferProgress` never sets
  `Progress.DryRun`.
- `FromStream` and `ToStream` never call `pw.Close()`.
- `progressWriter.Close` reports `Failed` incorrectly for 0-byte files and for
  post-transfer errors.
- `source` and `target` are swapped in the error callbacks of `Download`, `ToWriter`
  and `finishDownload`.
- `CopyDir` / `RemoteCopyDir` apply ACLs before the collection is populated.
- `UploadDir` uses the file size from the directory walk, not from the open file.
- `RemoteCopy` does not validate the record types.
- `Sha256Checksum` / `findSize`: two extra `Seek` RPCs instead of `r.Size()`.
- `CircularReader` does not retry short reads; it now fails with
  `io.ErrUnexpectedEOF`.

## `api`

- `DeleteCollection` omits `ElevateRequest` (unlike `DeleteCollectionAll`).
- `Walk`: `SkipAll` only stops the current batch, `NoSkip` is not enforced for
  `SkipDir` / `SkipSubDirs`, `SkipAll` is returned to the caller as an error.
- `ListAccess` builds `in ()` for objects without ACLs, does not batch large lists
  and mishandles duplicate user IDs. `bulk.resolveUsers` does not deduplicate user IDs.
- `Result.cleanup` overwrites `r.err`; a cursor close error is lost.
- `SingleRowResult.Scan`, `Result.Columns()` and `parseValue` panic on too many
  destinations, a nil result or a non-pointer destination.
- `PreparedQuery.Where` / `With` mutate a shared map; several conditions on the same
  column are impossible.
- `handle.Size()` and `Seek(SeekEnd)` ignore a pending `Truncate`.
- `ListDataObjects` builds `//name` for the root collection.
- `DataObject.Size()` / `ModTime()` ignore replica status.
- `callBatches` / `walkBreadthFirst` can build an empty batch for very long paths.
- `error.go` `Is`: unreachable expression and a `code == 0` edge case.
- `Glob`: `globToLike` mishandles `[]a]`; `filepath.ErrBadPattern` is ignored.
- `bulk.go` has no unit tests.

## `msg`

- `Write` / `WriteContext` overwrite `Header.IntInfo` for int32 messages.
- `BinBytesBuf` is inconsistent under the Native protocol (length vs NUL handling),
  `DataObjectInfo.Next` has the wrong wire type.
- `DecodeC`: ignores trailing bytes, doesn't verify the NUL after `skipNull`,
  mutates the caller's backing array with `append(payload, 0)`, panics on named
  `int64` / string types and on nil or empty-struct inputs.
- Lengths above 4 GiB are silently truncated to `uint32` / `int32`.
- `PreprocessXML` / `PostprocessXML`: two unsized full passes per response;
  `EncodeC` / `DecodeC`: extra `bufio` buffers and reflection-based `binary.Read` /
  `binary.Write`; `Message.Write` makes several unbuffered writes.
- Dead or duplicate code: `ErrTypeAssertion`, `UnregDataObjRequest`,
  `SpecialCollection` / `SpecialCollectionPtr`.
- `ErrExpectLen` message typos; `SSKeyVal.Add` and friends increment `Length`
  instead of setting it to `len`; Native error bodies are logged as raw bytes.
- Blanket `//nolint:staticcheck` in `error.go`, `columns.go`, `keywords.go`,
  `operation_type.go`, `api_number.go`; `ErrorCodes` / `NativeErrors` are mutable.

## Root package (`iron`)

- `Option.Time` is ignored in `Client.newConn`.
- `Client.newConn` clears `c.env.Password` on the PAM retry (should keep it).
- `Client.refreshEnv` skips `ApplyDefaults` (nil `PersistentState` panics);
  `Client.Env()` swallows refresh errors.
- `conn.ServerVersion()` and `Env.ApplyPersistentAuth()` can dereference nil.
-  (Ignore)`authfile_darwin.go` is an empty file
- `AtFirstUse` is not called in `waitForConnection`
- `conn.Close()` reports a timeout on a normal TLS close; `Prompt` methods take no `ctx`.
- `request.Response` can still be persisted into `PState` via `patchState`.

## CLI (`cmd/iron`)

- `iron shell`: `exit` calls `os.Exit(0)` and bypasses `app.Close()`;
  `touch` freezes the default timestamp at shell startup.
- `ls -r` does nothing without `-S` or `-t`; `compareFunc` overflows on 32-bit.
- (Ignore)`mv --preserve-mtime` is ignored for directory contents;
- `mv`: `dest + "/" + name` gives `//name` for `/`.
- (Ignore) `unlock` is hidden even with `--admin`
- `find` has dead `--acl` / `--meta` variables;
  `cp` lacks `--no-update-in-place` (present in `exec`); `meta ls` does not escape
  values.
- `escape.go`: trailing lone `\`, `\u` / `\U` validation, invalid UTF-8 handling;
  `App.Unescape` swallows errors.
- Completion: `LocalFile` / `completeLocalArgument` return the wrong directive and
  matches; no `-e` support and no `Bot` prompt outside the shell.
- `GetWorkdirFromFile` swallows the decode error; `ConfigurationTemplate` removes the runtime files of the
  wrong file.
- `--literal` produces `//`, and basenames of resolved sources are unescaped twice.
- Remote `cp` resolves relative targets against `/` if `irods_cwd` is unset.
  This should be the users' current working directory instead, and if missing, do the usual fallback.
- `PreRunShell` writes errors to stdout; `formatSize` wraps negative sizes and always
  emits ANSI codes; `TabWriter.Flush` is not idempotent; `StreamWriter.Flush` returns
  `io.EOF`; `escapeSpecialCharacters` mishandles `'` and `\t`.
- (Ignore) `IRODS_AUTHENTICATION_FILE=""` yields a `.json` state file
- `CheckUpdate` is synchronous without a timeout and does not recover from a corrupt cache.
- (Ignore) Status icon for replica status `3` (read-locked) is missing, and the constant names
  in `commands.go` don't match the wording in the `ls` help.
- `commands.go` (2.3k lines) should be split by domain; flag definitions are
  duplicated between `commands.go` and `exec.go`.

## Performance

- `transfer/copy.go` `copyBuffer` allocates `BufferSize` (8 MiB) per call: no pool,
  no cap at the file size.
- Extra per-file `GetDataObject` in `DownloadDir` / `RemoteCopyDir` with
  `SyncModTime`, although `Task.ModTime` is known.
- (Ignore) Checksum comparison in `Synchronize` is sequential.
- `PB` shows `NaN%` / `9.2 EB/s` when `bytesTotal` or `elapsed` is 0, and keys
  `pb.actual` by label only (double counting with `DisableUpdateInPlace` and
  multi-replica `ComputeChecksums`).
- `prompt.Ask` reads one byte at a time; `EncodeIrodsA` scans twice per byte;
  `Pool` slices keep stale elements.

## Maintainability

- `TestFromStream` (`transfer/worker_test.go`) is timing sensitive and sets global
  `BufferSize` / `CopyBufferDelay` without restoring them.
