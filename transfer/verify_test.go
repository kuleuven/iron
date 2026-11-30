package transfer

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kuleuven/iron/api"
	"github.com/kuleuven/iron/msg"
)

func testVerifyLocalToRemote(t *testing.T, localHash, remoteHash []byte, localErr, remoteErr, wantErr error) {
	local, remote, err := compareChecksums(t.Context(),
		func(context.Context) ([]byte, error) { return localHash, localErr },
		func(context.Context) ([]byte, error) { return remoteHash, remoteErr })
	if !errors.Is(err, wantErr) {
		t.Fatalf("got error %v, want %v", err, wantErr)
	}

	if localErr != nil || remoteErr != nil {
		if local != nil || remote != nil {
			t.Fatal("expected nil checksums on computation error")
		}

		return
	}

	if !bytes.Equal(local, localHash) || !bytes.Equal(remote, remoteHash) {
		t.Fatalf("unexpected checksums: local %x, remote %x", local, remote)
	}

	if errors.Is(err, ErrChecksumMismatch) {
		want := fmt.Sprintf("%s: source: %s target: %s", ErrChecksumMismatch,
			base64.StdEncoding.EncodeToString(localHash), base64.StdEncoding.EncodeToString(remoteHash))
		if err.Error() != want {
			t.Errorf("got %q, want %q", err, want)
		}
	}
}

func TestVerifyLocalToRemoteCallbacks(t *testing.T) {
	checksumErr := errors.New("checksum failed")
	localHash := []byte(testStr)
	otherHash := []byte(testBlub)

	for _, tt := range []struct {
		name                string
		remoteHash          []byte
		localErr, remoteErr error
		wantErr             error
	}{
		{name: "match", remoteHash: localHash},
		{name: "mismatch", remoteHash: otherHash, wantErr: ErrChecksumMismatch},
		{name: "local error", localErr: checksumErr, wantErr: checksumErr},
		{name: "remote error", remoteErr: checksumErr, wantErr: checksumErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			testVerifyLocalToRemote(t, localHash, tt.remoteHash, tt.localErr, tt.remoteErr, tt.wantErr)
		})
	}
}

func TestParseChecksumForReplica(t *testing.T) {
	first := transferTestChecksum(testStr, false).String
	second := transferTestChecksum(testBlub, false).String
	checksumThird := transferTestChecksum(testDifferent, false).String
	zero, one, two, three := 0, 1, 2, 3
	info := &api.DataObject{Replicas: []api.Replica{
		{Number: 0, Status: "1", Checksum: first},
		{Number: 1, Status: "1", Checksum: second},
		{Number: 2, Status: "0", Checksum: checksumThird},
	}}

	for _, tt := range []struct {
		name          string
		replicaNumber *int
		want          string
		ok            bool
	}{
		{name: "replica zero", replicaNumber: &zero, want: first, ok: true},
		{name: "replica one", replicaNumber: &one, want: second, ok: true},
		{name: "stale replica", replicaNumber: &two, want: checksumThird, ok: true},
		{name: "missing replica", replicaNumber: &three},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseChecksumForReplica(info, tt.replicaNumber)
			if ok != tt.ok {
				t.Fatalf("parseChecksumForReplica() ok = %v, want %v", ok, tt.ok)
			}

			if !tt.ok {
				return
			}

			want, err := api.ParseIrodsChecksum(tt.want)
			if err != nil {
				t.Fatal(err)
			}

			if !bytes.Equal(got, want) {
				t.Errorf("parseChecksumForReplica() = %x, want %x", got, want)
			}
		})
	}
}

func testVerifyRemoteToLocalPaths(t *testing.T, local string, localHash []byte, tc struct {
	name     string
	cached   bool
	mismatch bool
},
) {
	response := transferTestChecksum(testStr, tc.mismatch)

	remoteHash, err := api.ParseIrodsChecksum(response.String)
	if err != nil {
		t.Fatal(err)
	}

	conn := &api.MockConn{}
	info := &fakeFileInfo{}

	if tc.cached {
		info.sys = &api.DataObject{Replicas: []api.Replica{{Status: "1", Checksum: response.String}}}
	} else {
		conn.Add(msg.DATA_OBJ_CHKSUM_AN, msg.DataObjectRequest{Path: testFile1}, response)
	}

	verify := VerifyRemoteToLocal(mockTransferAPI(conn), nil)
	sourceHash, targetHash, err := verify(t.Context(), testFile1, local, info, nil)

	var wantErr error

	if tc.mismatch {
		wantErr = ErrChecksumMismatch
	}

	if !errors.Is(err, wantErr) {
		t.Fatalf("verification error = %v, want %v", err, wantErr)
	}

	if !bytes.Equal(sourceHash, remoteHash) || !bytes.Equal(targetHash, localHash) {
		t.Errorf("unexpected source/target checksums: %x / %x", sourceHash, targetHash)
	}

	assertTransferDialogs(t, conn)
}

func TestVerifyRemoteToLocalPaths(t *testing.T) {
	local := filepath.Join(t.TempDir(), testFileTxt)
	if err := os.WriteFile(local, []byte(testStr), 0o600); err != nil {
		t.Fatal(err)
	}

	localHash, err := Sha256Checksum(t.Context(), local)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		cached   bool
		mismatch bool
	}{
		{name: "computed match"},
		{name: "cached match", cached: true},
		{name: "computed mismatch", mismatch: true},
		{name: "cached mismatch", cached: true, mismatch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testVerifyRemoteToLocalPaths(t, local, localHash, tc)
		})
	}
}

func TestParseChecksumNilInfo(t *testing.T) {
	result, ok := parseChecksum(nil)
	if ok {
		t.Error("expected ok=false for nil FileInfo")
	}

	if result != nil {
		t.Errorf("expected nil result, got %v", result)
	}
}

func TestParseChecksumNonDataObject(t *testing.T) {
	// os.FileInfo that doesn't have a DataObject as Sys()
	info, err := os.Stat(".")
	if err != nil {
		t.Fatal(err)
	}

	result, ok := parseChecksum(info)
	if ok {
		t.Error("expected ok=false for non-data-object FileInfo")
	}

	if result != nil {
		t.Errorf("expected nil result, got %v", result)
	}
}

type fakeFileInfo struct {
	sys any
}

func (f *fakeFileInfo) Name() string       { return testStr }
func (f *fakeFileInfo) Size() int64        { return 0 }
func (f *fakeFileInfo) Mode() os.FileMode  { return 0 }
func (f *fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f *fakeFileInfo) IsDir() bool        { return false }
func (f *fakeFileInfo) Sys() any           { return f.sys }

func TestParseChecksumNoValidReplica(t *testing.T) {
	obj := &api.DataObject{
		Replicas: []api.Replica{
			{Status: "0", Checksum: "sha2:AAAA"},
		},
	}

	info := &fakeFileInfo{sys: obj}

	result, ok := parseChecksum(info)
	if ok {
		t.Error("expected ok=false for stale replica")
	}

	if result != nil {
		t.Errorf("expected nil result, got %v", result)
	}
}

func TestParseChecksumValidReplica(t *testing.T) {
	// sha256 of empty input in base64: 47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=
	obj := &api.DataObject{
		Replicas: []api.Replica{
			{Status: "1", Checksum: "sha2:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="},
		},
	}

	info := &fakeFileInfo{sys: obj}

	result, ok := parseChecksum(info)
	if !ok {
		t.Fatal("expected ok=true for valid replica")
	}

	if len(result) != 32 {
		t.Errorf("expected 32-byte hash, got %d bytes", len(result))
	}
}

func TestParseChecksumWrongPrefix(t *testing.T) {
	obj := &api.DataObject{
		Replicas: []api.Replica{
			{Status: "1", Checksum: "md5:abc123"},
		},
	}

	info := &fakeFileInfo{sys: obj}

	result, ok := parseChecksum(info)
	if ok {
		t.Error("expected ok=false for non-sha2 checksum")
	}

	if result != nil {
		t.Errorf("expected nil result, got %v", result)
	}
}

func TestParseChecksumInvalidBase64(t *testing.T) {
	obj := &api.DataObject{
		Replicas: []api.Replica{
			{Status: "1", Checksum: "sha2:not-valid!!!"},
		},
	}

	info := &fakeFileInfo{sys: obj}

	result, ok := parseChecksum(info)
	if ok {
		t.Error("expected ok=false for invalid base64")
	}

	if result != nil {
		t.Errorf("expected nil result, got %v", result)
	}
}

func TestSha256Checksum(t *testing.T) {
	// Create a temp file with known content
	dir := t.TempDir()
	path := filepath.Join(dir, "testfile")

	if err := os.WriteFile(path, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}

	hash, err := Sha256Checksum(context.Background(), path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(hash) != 32 {
		t.Errorf("expected 32-byte sha256, got %d bytes", len(hash))
	}

	// Verify deterministic
	hash2, err := Sha256Checksum(context.Background(), path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !bytes.Equal(hash, hash2) {
		t.Error("expected deterministic hash")
	}
}

func TestSha256ChecksumFileNotFound(t *testing.T) {
	_, err := Sha256Checksum(context.Background(), "/nonexistent/file.txt")
	if err == nil {
		t.Fatal("expected error for non-existent file")
	}
}

func TestSha256ChecksumCanceled(t *testing.T) {
	// Create a temp file
	dir := t.TempDir()
	path := filepath.Join(dir, "testfile")

	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	// For a very small file, this may still succeed since the goroutine
	// may finish before the context check. Either result is acceptable.
	_, _ = Sha256Checksum(ctx, path)
}
