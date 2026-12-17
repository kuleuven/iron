package iron

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/kuleuven/iron/msg"
	"github.com/kuleuven/iron/transfer"
	"golang.org/x/sync/errgroup"
)

func TestClient(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	go func() {
		conn, err := listener.Accept()
		if err != nil {
			panic(err)
		}

		// Consume startup message
		msg.Read(conn, &msg.StartupPack{}, nil, msg.XML, "RODS_CONNECT")

		conn.Close()
	}()

	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("expected TCP address, got %T", listener.Addr())
	}

	env := Env{Host: testIP, Port: tcpAddr.Port}

	env.ApplyDefaults()

	client, err := New(t.Context(), env, Option{
		ClientName:                testStr,
		DeferConnectionToFirstUse: true,
		EnvCallback:               func() (Env, time.Time, error) { return env, time.Time{}, nil },
		DiscardConnectionAge:      time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}

	defer client.Close()

	if !reflect.DeepEqual(client.Env(), env) {
		t.Error("expected environment settings to match")
	}

	_, err = client.Connect(t.Context())
	if err != io.EOF {
		t.Fatalf("expected EOF, got %v", err)
	}
}

func TestClient1(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	go func() {
		conn, err := listener.Accept()
		if err != nil {
			panic(err)
		}

		// Consume startup message
		msg.Read(conn, &msg.StartupPack{}, nil, msg.XML, "RODS_CONNECT")

		conn.Close()
	}()

	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("expected TCP address, got %T", listener.Addr())
	}

	env := Env{Host: testIP, Port: tcpAddr.Port}

	env.ApplyDefaults()

	client, err := New(t.Context(), env, Option{
		ClientName:                testStr,
		DeferConnectionToFirstUse: true,
		EnvCallback:               func() (Env, time.Time, error) { return env, time.Time{}, nil },
		DiscardConnectionAge:      time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}

	defer client.Close()

	_, err = client.Connect(t.Context())
	if err != io.EOF {
		t.Fatalf("expected EOF, got %v", err)
	}
}

func TestClientNative(t *testing.T) {
	listener, port := newTestListener(t)

	var wg errgroup.Group

	wg.Go(func() error {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}

		wg.Go(func() error {
			return runDialog(conn, authDialog())
		})

		return nil
	})

	wg.Go(func() error {
		defer listener.Close()

		return runClientNative(t, &wg, port)
	})

	if err := wg.Wait(); err != nil {
		t.Fatal(err)
	}
}

func runClientNative(t *testing.T, wg *errgroup.Group, port int) error {
	t.Helper()

	env := Env{Host: testIP, Port: port, ClientServerNegotiation: testNoNegotiation, Password: testPassword}

	env.ApplyDefaults()

	client, err := New(t.Context(), env, Option{ClientName: testStr, MaxConns: 1})
	if err != nil {
		return err
	}

	defer client.Close()

	conns, err := client.ConnectAvailable(t.Context(), 1)
	if err != nil {
		return err
	}

	if len(conns) != 1 {
		return fmt.Errorf("expected 1 connection, got %d", len(conns))
	}

	conn := conns[0]

	conns, err = client.ConnectAvailable(t.Context(), 1)
	if err != nil {
		return err
	}

	if len(conns) != 0 {
		return fmt.Errorf("expected 0 connection, got %d", len(conns))
	}

	done := make(chan struct{})

	wg.Go(func() error {
		defer close(done)

		conn1, err := client.Connect(t.Context())
		if err != nil {
			return err
		}

		return conn1.Close()
	})

	time.Sleep(time.Second)

	conn.Close()

	<-done

	return client.Close()
}

func newTestListener(t *testing.T) (net.Listener, int) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("expected TCP address, got %T", listener.Addr())
	}

	return listener, tcpAddr.Port
}

func authDialog() []Dialog {
	return []Dialog{
		{
			msg.AUTH_REQUEST_AN,
			&msg.AuthRequest{},
			msg.AuthChallenge{
				Challenge: base64.StdEncoding.EncodeToString([]byte("testChallengetestChallengetestChallengetestChallengetestChallenge")),
			},
		},
		{
			msg.AUTH_RESPONSE_AN,
			&msg.AuthChallengeResponse{},
			msg.AuthResponse{},
		},
	}
}

func runDialog(conn net.Conn, dialog []Dialog) error {
	defer conn.Close()

	_, err := msg.Read(conn, &msg.StartupPack{}, nil, msg.XML, "RODS_CONNECT")
	if err != nil {
		return err
	}

	err = msg.Write(conn, msg.Version{
		ReleaseVersion: releaseVersion,
	}, nil, msg.XML, "RODS_VERSION", 0)
	if err != nil {
		return err
	}

	for _, d := range dialog {
		intInfo, err := msg.Read(conn, d.Request, nil, msg.XML, "RODS_API_REQ")
		if err != nil {
			return err
		}

		if intInfo != int32(d.APINumber) {
			return fmt.Errorf("unexpected API number: expected %d, got %d", d.APINumber, intInfo)
		}

		err = msg.Write(conn, d.Response, nil, msg.XML, "RODS_API_REPLY", 0)
		if err != nil {
			return err
		}
	}

	_, err = msg.Read(conn, &msg.EmptyResponse{}, nil, msg.XML, "RODS_DISCONNECT")

	return err
}

type Dialog struct {
	msg.APINumber
	Request, Response any
}

func TestClientUpload(t *testing.T) { //nolint:funlen
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("expected TCP address, got %T", listener.Addr())
	}

	var wg errgroup.Group

	wg.Go(func() error {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}

		wg.Go(func() error {
			return runDialog(conn, []Dialog{
				{
					msg.AUTH_REQUEST_AN,
					&msg.AuthRequest{},
					msg.AuthChallenge{
						Challenge: base64.StdEncoding.EncodeToString([]byte("testChallengetestChallengetestChallengetestChallengetestChallenge")),
					},
				},
				{
					msg.AUTH_RESPONSE_AN,
					&msg.AuthChallengeResponse{},
					msg.AuthResponse{},
				},
				{
					msg.DATA_OBJ_OPEN_AN,
					&msg.DataObjectRequest{},
					msg.FileDescriptor(1),
				},
				{
					msg.GET_FILE_DESCRIPTOR_INFO_APN,
					&msg.GetDescriptorInfoRequest{},
					msg.GetDescriptorInfoResponse{
						DataObjectInfo: map[string]any{
							"replica_number":     1,
							"resource_hierarchy": "blub",
						},
					},
				},
				{
					msg.DATA_OBJ_WRITE_AN,
					&msg.OpenedDataObjectRequest{},
					msg.EmptyResponse{},
				},
				{
					msg.DATA_OBJ_WRITE_AN,
					&msg.OpenedDataObjectRequest{},
					msg.EmptyResponse{},
				},
				{
					msg.DATA_OBJ_CLOSE_AN,
					&msg.OpenedDataObjectRequest{},
					msg.EmptyResponse{},
				},
			})
		})

		conn2, err := listener.Accept()
		if err != nil {
			return err
		}

		wg.Go(func() error {
			return runDialog(conn2, []Dialog{
				{
					msg.AUTH_REQUEST_AN,
					&msg.AuthRequest{},
					msg.AuthChallenge{
						Challenge: base64.StdEncoding.EncodeToString([]byte("testChallengetestChallengetestChallengetestChallengetestChallenge")),
					},
				},
				{
					msg.AUTH_RESPONSE_AN,
					&msg.AuthChallengeResponse{},
					msg.AuthResponse{},
				},
				{
					msg.DATA_OBJ_OPEN_AN,
					&msg.DataObjectRequest{},
					msg.FileDescriptor(1),
				},
				{
					msg.DATA_OBJ_LSEEK_AN,
					&msg.OpenedDataObjectRequest{},
					msg.SeekResponse{Offset: 200},
				},
				{
					msg.DATA_OBJ_WRITE_AN,
					&msg.OpenedDataObjectRequest{},
					msg.EmptyResponse{},
				},
				{
					msg.DATA_OBJ_WRITE_AN,
					&msg.OpenedDataObjectRequest{},
					msg.EmptyResponse{},
				},
				{
					msg.REPLICA_CLOSE_APN,
					&msg.CloseDataObjectReplicaRequest{},
					msg.EmptyResponse{},
				},
			})
		})

		return nil
	})

	wg.Go(func() error {
		defer listener.Close()

		env := Env{Host: testIP, Port: tcpAddr.Port, ClientServerNegotiation: testNoNegotiation, Password: testStr}

		env.ApplyDefaults()

		client, err := New(t.Context(), env, Option{ClientName: testStr, MaxConns: 2})
		if err != nil {
			return err
		}

		defer client.Close()

		f, err := os.CreateTemp(t.TempDir(), testStr)
		if err != nil {
			return err
		}

		defer os.Remove(f.Name())

		_, err = f.Write(bytes.Repeat([]byte(testStr), 100))
		if err != nil {
			return err
		}

		if err = f.Close(); err != nil {
			return err
		}

		setTransferGlobals(t, 100, 200, 5*time.Second)

		return client.RunWorker(transfer.Options{
			MaxThreads: 2,
		}, func(worker *transfer.Worker) {
			worker.Upload(t.Context(), f.Name(), testStr, transfer.Flags{})
		})
	})

	if err := wg.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestClientDownload(t *testing.T) { //nolint:funlen
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("expected TCP address, got %T", listener.Addr())
	}

	var wg errgroup.Group

	wg.Go(func() error {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}

		wg.Go(func() error {
			return runDialog(conn, []Dialog{
				{
					msg.AUTH_REQUEST_AN,
					&msg.AuthRequest{},
					msg.AuthChallenge{
						Challenge: base64.StdEncoding.EncodeToString([]byte("testChallengetestChallengetestChallengetestChallengetestChallenge")),
					},
				},
				{
					msg.AUTH_RESPONSE_AN,
					&msg.AuthChallengeResponse{},
					msg.AuthResponse{},
				},
				{
					msg.DATA_OBJ_OPEN_AN,
					&msg.DataObjectRequest{},
					msg.FileDescriptor(1),
				},
				{
					msg.DATA_OBJ_LSEEK_AN,
					&msg.OpenedDataObjectRequest{},
					msg.SeekResponse{},
				},
				{
					msg.DATA_OBJ_CLOSE_AN,
					&msg.OpenedDataObjectRequest{},
					msg.EmptyResponse{},
				},
			})
		})

		return nil
	})

	wg.Go(func() error {
		defer listener.Close()

		env := Env{Host: testIP, Port: tcpAddr.Port, ClientServerNegotiation: testNoNegotiation, Password: testStr}

		env.ApplyDefaults()

		client, err := New(t.Context(), env, Option{ClientName: testStr, MaxConns: 1})
		if err != nil {
			return err
		}

		defer client.Close()

		f, err := os.CreateTemp(t.TempDir(), testStr)
		if err != nil {
			return err
		}

		defer os.Remove(f.Name())

		if err = f.Close(); err != nil {
			return err
		}

		setTransferGlobals(t, 100, 200, 0)

		return client.RunWorker(transfer.Options{
			MaxThreads: 1,
		}, func(worker *transfer.Worker) {
			worker.Download(t.Context(), f.Name(), testStr, transfer.Flags{})
		})
	})

	if err := wg.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestClientVerify(t *testing.T) { //nolint:funlen
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("expected TCP address, got %T", listener.Addr())
	}

	var wg errgroup.Group

	wg.Go(func() error {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}

		wg.Go(func() error {
			return runDialog(conn, []Dialog{
				{
					msg.AUTH_REQUEST_AN,
					&msg.AuthRequest{},
					msg.AuthChallenge{
						Challenge: base64.StdEncoding.EncodeToString([]byte("testChallengetestChallengetestChallengetestChallengetestChallenge")),
					},
				},
				{
					msg.AUTH_RESPONSE_AN,
					&msg.AuthChallengeResponse{},
					msg.AuthResponse{},
				},
				{
					msg.DATA_OBJ_CHKSUM_AN,
					&msg.DataObjectRequest{},
					&msg.String{
						String: "sha2:jMuGXraweIxVs1RAFTHRM8Nbk/mrfSZwERQ3YzMHvy8=",
					},
				},
			})
		})

		return nil
	})

	wg.Go(func() error {
		defer listener.Close()

		env := Env{Host: testIP, Port: tcpAddr.Port, ClientServerNegotiation: testNoNegotiation, Password: "testverify"}

		env.ApplyDefaults()

		client, err := New(t.Context(), env, Option{ClientName: testStr, MaxConns: 2})
		if err != nil {
			return err
		}

		defer client.Close()

		f, err := os.CreateTemp(t.TempDir(), testStr)
		if err != nil {
			return err
		}

		defer os.Remove(f.Name())

		_, err = f.Write(bytes.Repeat([]byte(testStr), 100))
		if err != nil {
			return err
		}

		if err = f.Close(); err != nil {
			return err
		}

		_, _, err = transfer.VerifyLocalToRemote(client.API, nil)(t.Context(), f.Name(), testStr, nil, nil)

		return err
	})

	if err := wg.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestNativePasswordTTL(t *testing.T) {
	tests := map[time.Duration]time.Duration{
		0:             defaultMinimumTTL,
		time.Minute:   defaultMinimumTTL,
		time.Hour:     time.Hour,
		3 * time.Hour: 3 * time.Hour,
	}

	for timeout, want := range tests {
		if got := nativePasswordTTL(timeout); got != want {
			t.Errorf("nativePasswordTTL(%v) = %v, want %v", timeout, got, want)
		}
	}
}

// setTransferGlobals overrides the tuning variables of the transfer package for
// the duration of a test. Non-positive values leave the variable untouched.
func setTransferGlobals(t *testing.T, bufferSize, minimumRangeSize int64, copyDelay time.Duration) {
	t.Helper()

	oldBuffer, oldRange, oldDelay := transfer.BufferSize, transfer.MinimumRangeSize, transfer.CopyBufferDelay

	t.Cleanup(func() {
		transfer.BufferSize, transfer.MinimumRangeSize, transfer.CopyBufferDelay = oldBuffer, oldRange, oldDelay
	})

	if bufferSize > 0 {
		transfer.BufferSize = bufferSize
	}

	if minimumRangeSize > 0 {
		transfer.MinimumRangeSize = minimumRangeSize
	}

	if copyDelay > 0 {
		transfer.CopyBufferDelay = copyDelay
	}
}
