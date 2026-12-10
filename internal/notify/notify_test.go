package notify

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"sda-filesystem/internal/logs"
)

func TestMain(m *testing.M) {
	logs.SetSignal(func(string, []string) {})
	os.Exit(m.Run())
}

// runtimeRoot is a temporary directory under which tests may create the runtime directory of the user
var runtimeRoot string

// userRuntime returns the path that XDG_RUNTIME_DIR points to in tests
func userRuntime() string {
	return filepath.Join(runtimeRoot, strconv.Itoa(os.Getuid()))
}

// setBackupDir points backupDir to a temporary directory for the duration of the test and returns the socket directory.
// XDG_RUNTIME_DIR is pointed to userRuntime(), which does not exist unless the test creates it, so backupDir is used.
func setBackupDir(t *testing.T) string {
	t.Helper()

	origBackup := backupDir
	backupDir, runtimeRoot = shortTempDir(t), shortTempDir(t)
	t.Cleanup(func() { backupDir = origBackup })
	t.Setenv("XDG_RUNTIME_DIR", userRuntime())

	return filepath.Join(backupDir, fmt.Sprintf("data-gateway-%d", os.Getuid()))
}

// shortTempDir is like t.TempDir(), but the directory is created directly under /tmp so that socket paths stay
// below their limit (104 bytes on macOS, 108 on Linux). t.TempDir() adds the test name to the path, and on macOS
// it is also under the long $TMPDIR, e.g. /var/folders/xx/.../T/.
func shortTempDir(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("/tmp", "dg")
	if err != nil {
		t.Fatalf("Failed to create temporary directory: %s", err.Error())
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	return dir
}

// receive returns the next request from `ch`, failing the test if none arrives in time
func receive(t *testing.T, ch <-chan Request) Request {
	t.Helper()

	select {
	case req := <-ch:
		return req
	case <-time.After(5 * time.Second):
		t.Fatal("Request was not handled")
	}

	return Request{}
}

// listenTest calls Listen() and returns a channel which receives the requests `handle` is called with
func listenTest(t *testing.T) (<-chan Request, func()) {
	t.Helper()

	ch := make(chan Request, 10)
	stop, err := Listen(func(req Request) { ch <- req })
	if err != nil {
		t.Fatalf("Listen() returned unexpected error: %s", err.Error())
	}
	t.Cleanup(stop)

	return ch, stop
}

// waitForAccepted sends a request and waits until it has been handled. Connections are accepted in order,
// so the handlers of all connections made before this have been started once it returns.
// Returns the other requests that were handled while waiting.
func waitForAccepted(t *testing.T, ch <-chan Request) []Request {
	t.Helper()

	if err := Send(Request{Bucket: "accepted", Objects: []string{"file"}}); err != nil {
		t.Fatalf("Send() returned unexpected error: %s", err.Error())
	}
	others := []Request{}
	for {
		req := receive(t, ch)
		if req.Bucket == "accepted" {
			return others
		}
		others = append(others, req)
	}
}

func TestDir_RuntimeDir(t *testing.T) {
	var tests = []struct {
		testname   string
		setup      func(t *testing.T, runtime string)
		useRuntime bool
	}{
		{
			"OK_RUNTIME", func(t *testing.T, runtime string) {
				t.Helper()
				if err := os.Mkdir(runtime, 0700); err != nil {
					t.Fatalf("Failed to create directory: %s", err.Error())
				}
			}, true,
		},
		{
			"OK_RUNTIME_EXISTS", func(t *testing.T, runtime string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(runtime, "data-gateway"), 0700); err != nil {
					t.Fatalf("Failed to create directory: %s", err.Error())
				}
				if err := os.Chmod(runtime, 0700); err != nil {
					t.Fatalf("Failed to change permissions: %s", err.Error())
				}
			}, true,
		},
		{
			"OK_NO_RUNTIME", func(*testing.T, string) {}, false,
		},
		{
			// Others can write to it, so it was not created by systemd-logind
			"OK_RUNTIME_NOT_PRIVATE", func(t *testing.T, runtime string) {
				t.Helper()
				if err := os.Mkdir(runtime, 0700); err != nil {
					t.Fatalf("Failed to create directory: %s", err.Error())
				}
				if err := os.Chmod(runtime, 0777); err != nil { // #nosec G302
					t.Fatalf("Failed to change permissions: %s", err.Error())
				}
			}, false,
		},
		{
			"OK_RUNTIME_SYMLINK", func(t *testing.T, runtime string) {
				t.Helper()
				target := t.TempDir()
				if err := os.Chmod(target, 0700); err != nil {
					t.Fatalf("Failed to change permissions: %s", err.Error())
				}
				if err := os.Symlink(target, runtime); err != nil {
					t.Fatalf("Failed to create symlink: %s", err.Error())
				}
			}, false,
		},
		{
			"OK_RUNTIME_FILE", func(t *testing.T, runtime string) {
				t.Helper()
				if err := os.WriteFile(runtime, nil, 0600); err != nil {
					t.Fatalf("Failed to create file: %s", err.Error())
				}
			}, false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			backupSockets := setBackupDir(t)
			tt.setup(t, userRuntime())

			expectedDir := backupSockets
			if tt.useRuntime {
				expectedDir = filepath.Join(userRuntime(), "data-gateway")
			}

			dir, err := Dir()
			if err != nil {
				t.Fatalf("Function returned unexpected error: %s", err.Error())
			}
			if dir != expectedDir {
				t.Errorf("Incorrect directory. Expected=%s, received=%s", expectedDir, dir)
			}

			info, err := os.Lstat(dir)
			if err != nil {
				t.Fatalf("Failed to inspect directory: %s", err.Error())
			}
			if !info.IsDir() || info.Mode().Perm() != 0700 {
				t.Errorf("%s should be a directory with permissions 0700, received mode %v", dir, info.Mode())
			}
		})
	}
}

// Another user creating the directory under backupDir should not matter if the runtime directory is used
func TestDir_RuntimeDirIgnoresBackupDir(t *testing.T) {
	backupSockets := setBackupDir(t)
	if err := os.WriteFile(backupSockets, nil, 0600); err != nil { // Fallback would fail
		t.Fatalf("Failed to create file: %s", err.Error())
	}
	if err := os.Mkdir(userRuntime(), 0700); err != nil {
		t.Fatalf("Failed to create directory: %s", err.Error())
	}

	if _, err := Dir(); err != nil {
		t.Errorf("Function returned unexpected error: %s", err.Error())
	}

	// Sending and listening should use the same directory
	ch, _ := listenTest(t)
	if err := Send(Request{Bucket: "bucket", Objects: []string{"file"}}); err != nil {
		t.Fatalf("Send() returned unexpected error: %s", err.Error())
	}
	receive(t, ch)
}

func TestDir(t *testing.T) {
	var tests = []struct {
		testname string
		setup    func(t *testing.T, dir string)
	}{
		{
			"OK_NEW", func(*testing.T, string) {},
		},
		{
			"OK_EXISTS", func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatalf("Failed to create directory: %s", err.Error())
				}
			},
		},
		{
			// User's own directory with wrong permissions should be fixed
			"OK_WRONG_PERMISSIONS", func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatalf("Failed to create directory: %s", err.Error())
				}
				if err := os.Chmod(dir, 0777); err != nil { // #nosec G302
					t.Fatalf("Failed to change permissions: %s", err.Error())
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			expectedDir := setBackupDir(t)
			tt.setup(t, expectedDir)

			dir, err := Dir()
			if err != nil {
				t.Fatalf("Function returned unexpected error: %s", err.Error())
			}
			if dir != expectedDir {
				t.Errorf("Incorrect directory. Expected=%s, received=%s", expectedDir, dir)
			}

			info, err := os.Lstat(dir)
			if err != nil {
				t.Fatalf("Failed to inspect directory: %s", err.Error())
			}
			if !info.IsDir() || info.Mode().Perm() != 0700 {
				t.Errorf("%s should be a directory with permissions 0700, received mode %v", dir, info.Mode())
			}
		})
	}
}

func TestDir_Error(t *testing.T) {
	var tests = []struct {
		testname string
		setup    func(t *testing.T, dir string)
	}{
		{
			"FAIL_SYMLINK", func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Symlink(t.TempDir(), dir); err != nil {
					t.Fatalf("Failed to create symlink: %s", err.Error())
				}
			},
		},
		{
			"FAIL_FILE", func(t *testing.T, dir string) {
				t.Helper()
				if err := os.WriteFile(dir, nil, 0600); err != nil {
					t.Fatalf("Failed to create file: %s", err.Error())
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			tt.setup(t, setBackupDir(t))

			if _, err := Dir(); err == nil {
				t.Error("Function should have returned an error")
			}
			if err := Send(Request{Bucket: "bucket", Objects: []string{"file"}}); err == nil {
				t.Error("Send() should have returned an error")
			}
			if _, err := Listen(func(Request) {}); err == nil {
				t.Error("Listen() should have returned an error")
			}
		})
	}
}

func TestSend(t *testing.T) {
	dir := setBackupDir(t)
	if _, err := Dir(); err != nil {
		t.Fatalf("Failed to create socket directory: %s", err.Error())
	}

	// Filesystem that is running
	l, err := net.Listen("unix", socketPath(dir, 1))
	if err != nil {
		t.Fatalf("Failed to listen to socket: %s", err.Error())
	}
	defer l.Close()

	received := make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		data, _ := io.ReadAll(conn)
		received <- string(data)
	}()

	// Filesystem that exited without removing its socket
	stalePath := socketPath(dir, 2)
	stale, err := net.Listen("unix", stalePath)
	if err != nil {
		t.Fatalf("Failed to listen to socket: %s", err.Error())
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	stale.Close()

	// Files that do not match the pattern should not be touched
	otherPath := filepath.Join(dir, "other.sock")
	if err = os.WriteFile(otherPath, nil, 0600); err != nil {
		t.Fatalf("Failed to create file: %s", err.Error())
	}

	objects := []string{"dir/file.c4gh", "file2.c4gh"}
	if err = Send(Request{Bucket: "bucket", Objects: objects}); err != nil {
		t.Fatalf("Function returned unexpected error: %s", err.Error())
	}

	select {
	case msg := <-received:
		expectedMsg := `{"bucket":"bucket","objects":["dir/file.c4gh","file2.c4gh"]}` + "\n"
		if msg != expectedMsg {
			t.Errorf("Listener received incorrect message. Expected=%q, received=%q", expectedMsg, msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Listener did not receive a message")
	}

	if _, err = os.Stat(stalePath); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stale socket %s should have been removed", stalePath)
	}
	if _, err = os.Stat(otherPath); err != nil {
		t.Errorf("File %s should not have been removed", otherPath)
	}
}

func TestSend_NoSockets(t *testing.T) {
	setBackupDir(t)

	if err := Send(Request{Bucket: "bucket", Objects: []string{"file"}}); err != nil {
		t.Errorf("Function returned unexpected error: %s", err.Error())
	}
}

func TestSendAndListen(t *testing.T) {
	setBackupDir(t)
	ch, _ := listenTest(t)

	req := Request{Bucket: "bucket", Objects: []string{"a.c4gh", "dir/b.c4gh"}}
	if err := Send(req); err != nil {
		t.Fatalf("Send() returned unexpected error: %s", err.Error())
	}

	received := receive(t, ch)
	if received.Bucket != req.Bucket || !slices.Equal(received.Objects, req.Objects) {
		t.Errorf("Incorrect request. Expected=%+v, received=%+v", req, received)
	}
}

// Only valid requests that fit in the limit are handled, and the listener keeps accepting connections
func TestListen_Requests(t *testing.T) {
	// Pads a request to `size` bytes with a field that is ignored when decoding
	padded := func(size int) []byte {
		prefix, suffix := `{"bucket":"bucket","objects":["file"],"padding":"`, `"}`

		return []byte(prefix + strings.Repeat("a", size-len(prefix)-len(suffix)) + suffix)
	}

	var tests = []struct {
		testname string
		data     []byte
		handled  bool
	}{
		{"OK_MAX_SIZE", padded(maxRequestSize), true},
		// The byte read to detect requests that are too large lets a complete request of one byte more through
		{"OK_MAX_SIZE_PLUS_ONE", padded(maxRequestSize + 1), true},
		// The client connected and closed the connection without writing anything
		{"OK_EMPTY", nil, false},
		{"FAIL_INVALID", []byte("bucket\n"), false},
		{"FAIL_TOO_LARGE", padded(maxRequestSize + 2), false},
	}

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			dir := setBackupDir(t)
			ch, stop := listenTest(t)

			conn, err := net.Dial("unix", socketPath(dir, os.Getpid()))
			if err != nil {
				t.Fatalf("Failed to connect to socket: %s", err.Error())
			}
			if _, err = conn.Write(tt.data); err != nil {
				t.Fatalf("Failed to write to socket: %s", err.Error())
			}
			conn.Close()

			// stop() waits for the handlers, so everything has been handled after it
			received := waitForAccepted(t, ch)
			stop()
			for len(ch) > 0 {
				received = append(received, <-ch)
			}

			if tt.handled {
				if len(received) != 1 || received[0].Bucket != "bucket" || !slices.Equal(received[0].Objects, []string{"file"}) {
					t.Errorf("Request should have been handled once, received %+v", received)
				}
			} else if len(received) > 0 {
				t.Errorf("Request should not have been handled, received %+v", received)
			}
		})
	}
}

// A client that connects and sends nothing must not keep stop() waiting
func TestListen_ReadTimeout(t *testing.T) {
	dir := setBackupDir(t)
	ch, stop := listenTest(t)

	start := time.Now() // Before connecting, so the read deadline of the silent client is set after this
	conn, err := net.Dial("unix", socketPath(dir, os.Getpid()))
	if err != nil {
		t.Fatalf("Failed to connect to socket: %s", err.Error())
	}
	defer conn.Close()
	waitForAccepted(t, ch)

	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	// Takes readTimeout, so the limit leaves room for it
	select {
	case <-stopped:
	case <-time.After(readTimeout + 5*time.Second):
		t.Fatal("stop() did not return although reading from the silent client should have timed out")
	}

	// stop() must have waited for the handler of the silent client, otherwise the test passes without testing the timeout
	if elapsed := time.Since(start); elapsed < readTimeout {
		t.Errorf("stop() returned after %s, it should have waited for the read timeout", elapsed)
	}
}

// fakeListener returns the results in `results` from Accept() in order, and then net.ErrClosed
type fakeListener struct {
	results []acceptResult
}

type acceptResult struct {
	conn net.Conn
	err  error
}

func (l *fakeListener) Accept() (net.Conn, error) {
	if len(l.results) == 0 {
		return nil, net.ErrClosed
	}
	r := l.results[0]
	l.results = l.results[1:]

	return r.conn, r.err
}

func (l *fakeListener) Close() error   { return nil }
func (l *fakeListener) Addr() net.Addr { return &net.UnixAddr{Name: "fake", Net: "unix"} }

// Errors from Accept() are retried until the listener is closed
func TestAccept_Errors(t *testing.T) {
	client, server := net.Pipe()
	go func() {
		_, _ = client.Write([]byte(`{"bucket":"bucket","objects":["file"]}`))
		client.Close()
	}()

	// Two series of failures, separated by a successful connection
	lst := &fakeListener{results: []acceptResult{
		{err: errExpected}, {err: errExpected}, {err: errExpected},
		{conn: server},
		{err: errExpected},
	}}

	var handled []Request
	var mu sync.Mutex
	var handlers sync.WaitGroup
	done := make(chan struct{})
	go func() {
		accept(lst, func(req Request) {
			mu.Lock()
			defer mu.Unlock()
			handled = append(handled, req)
		}, &handlers)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("accept() did not return after the listener was closed")
	}
	handlers.Wait()

	if len(handled) != 1 || handled[0].Bucket != "bucket" {
		t.Errorf("Only the request from the successful connection should have been handled, received %+v", handled)
	}
}

func TestListen_Stop(t *testing.T) {
	dir := setBackupDir(t)
	_, stop := listenTest(t)

	sockPath := socketPath(dir, os.Getpid())
	if _, err := os.Stat(sockPath); err != nil {
		t.Fatalf("Socket %s was not created: %s", sockPath, err.Error())
	}

	stop()
	if _, err := os.Stat(sockPath); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Socket %s should have been removed when stopping", sockPath)
	}
	if _, err := net.Dial("unix", sockPath); err == nil {
		t.Error("Connecting should fail after stopping")
	}
}

func TestListen_Leftover(t *testing.T) {
	dir := setBackupDir(t)
	if _, err := Dir(); err != nil {
		t.Fatalf("Failed to create socket directory: %s", err.Error())
	}

	// Socket left behind by a previous process with the same pid
	if err := os.WriteFile(socketPath(dir, os.Getpid()), nil, 0600); err != nil {
		t.Fatalf("Failed to create file: %s", err.Error())
	}

	ch, _ := listenTest(t)
	if err := Send(Request{Bucket: "bucket", Objects: []string{"file"}}); err != nil {
		t.Fatalf("Send() returned unexpected error: %s", err.Error())
	}
	receive(t, ch)
}

// stop() should not return while a request is still being handled
func TestListen_StopWaitsForHandlers(t *testing.T) {
	setBackupDir(t)

	started := make(chan struct{})
	var finished atomic.Bool
	stop, err := Listen(func(Request) {
		close(started)
		time.Sleep(100 * time.Millisecond)
		finished.Store(true)
	})
	if err != nil {
		t.Fatalf("Listen() returned unexpected error: %s", err.Error())
	}
	t.Cleanup(stop)

	if err := Send(Request{Bucket: "bucket", Objects: []string{"file"}}); err != nil {
		t.Fatalf("Send() returned unexpected error: %s", err.Error())
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("Request was not handled")
	}

	stop()
	if !finished.Load() {
		t.Error("stop() returned before the handler finished")
	}
	stop() // Should be safe to call multiple times
}

// A socket that cannot be written to should be reported, but should neither be removed
// nor prevent the other filesystems from being notified
func TestSend_SocketError(t *testing.T) {
	dir := setBackupDir(t)
	ch, _ := listenTest(t)

	// Socket of another filesystem that cannot be connected to (permission denied)
	failingPath := socketPath(dir, 1)
	failing, err := net.Listen("unix", failingPath)
	if err != nil {
		t.Fatalf("Failed to create socket: %s", err.Error())
	}
	defer failing.Close()
	if err = os.Chmod(failingPath, 0); err != nil {
		t.Fatalf("Failed to change socket permissions: %s", err.Error())
	}

	err = Send(Request{Bucket: "bucket", Objects: []string{"file"}})
	switch {
	case err == nil:
		t.Error("Send() should have returned an error")
	case !errors.Is(err, syscall.EACCES):
		t.Errorf("Incorrect error. Expected permission denied, received: %s", err.Error())
	case !strings.Contains(err.Error(), failingPath):
		t.Errorf("Error should contain the socket path %s, received: %s", failingPath, err.Error())
	}

	if req := receive(t, ch); req.Bucket != "bucket" {
		t.Errorf("Incorrect request. Expected bucket=bucket, received %+v", req)
	}
	if _, err = os.Lstat(failingPath); err != nil {
		t.Errorf("Socket %s should not have been removed", failingPath)
	}
}
