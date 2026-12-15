package notify

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"sda-filesystem/internal/logs"
)

// socketPattern matches the sockets that filesystems listen to
const socketPattern = "update-*.sock"

// maxRequestSize limits how much is read from a single connection
// A complete request may be one byte longer, since that byte is read to tell a request that is too large
// from one that has been cut off.
const maxRequestSize = 16 << 20

// backupDir is used for the socket directory if the user has no runtime directory
var backupDir = "/tmp"

// runtimeBase contains the runtime directories of the users, which systemd-logind creates at login
var runtimeBase = "/run/user"

const readTimeout = 5 * time.Second
const sendTimeout = 5 * time.Second

// Request informs the filesystems that `Objects` have been uploaded to SD Connect bucket `Bucket`
type Request struct {
	Bucket  string   `json:"bucket"`
	Objects []string `json:"objects"`
}

// Dir returns the directory containing the sockets of the current user, creating it if necessary.
// All Data Gateways of the user share this directory, each with their own socket. The directory is private
// to the user so that other users on the same machine cannot plant sockets in it or listen to notifications.
//
// The directory is preferably under the user's runtime directory, which only the user can write to.
// Otherwise it is under /tmp, where it is possible that another user creates the directory first.
// This cannot be used to intercept notifications since the directory's ownership is verified, but
// it would prevent notifications from working. Fortunately, this latter case is not applicable to SD Desktop VMs.
func Dir() (string, error) {
	dir := filepath.Join(backupDir, fmt.Sprintf("data-gateway-%d", os.Getuid()))
	if runtime, ok := userRuntimeDir(); ok {
		dir = filepath.Join(runtime, "data-gateway")
	}
	if err := createPrivateDir(dir); err != nil {
		return "", err
	}

	return dir, nil
}

// userRuntimeDir returns the runtime directory of the current user if it exists and is private to the user.
func userRuntimeDir() (string, bool) {
	dir := filepath.Join(runtimeBase, strconv.Itoa(os.Getuid()))

	if info, err := ownedDir(dir); err != nil || info.Mode().Perm()&0077 != 0 {
		logs.Debugf("Not using %s for update sockets since it is not a directory private to the current user", dir)

		return "", false
	}

	return dir, true
}

// createPrivateDir creates `dir` if necessary, and verifies that it is a directory owned by the current user
// with permissions 0700
func createPrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create directory %s: %w", dir, err)
	}
	if _, err := ownedDir(dir); err != nil {
		return err
	}
	// The directory is ours, so it is safe to modify its permissions.
	// Other users cannot replace the directory in between since /tmp has the sticky bit
	// and the runtime directory is private.
	if err := os.Chmod(dir, 0700); err != nil {
		return fmt.Errorf("failed to change permissions of %s: %w", dir, err)
	}

	return nil
}

// ownedDir verifies, without following symlinks, that dir is a directory owned by the current user
func ownedDir(dir string) (fs.FileInfo, error) {
	info, err := os.Lstat(dir) // #nosec G703
	if err != nil {
		return nil, fmt.Errorf("failed to inspect directory %s: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || int(stat.Uid) != os.Getuid() {
		return nil, fmt.Errorf("%s is not owned by the current user", dir)
	}

	return info, nil
}

// socketPath returns the path of the socket for the process `pid`
func socketPath(dir string, pid int) string {
	return filepath.Join(dir, fmt.Sprintf("update-%d.sock", pid))
}

// Send writes `req` to the sockets of all the filesystems mounted by the current user.
// Sockets left behind by processes that did not exit cleanly are removed.
// A failure to write to one socket does not prevent writing to the others.
var Send = func(req Request) error {
	dir, err := Dir()
	if err != nil {
		return fmt.Errorf("failed to get sockets directory: %w", err)
	}

	// There may be multiple filesystems running (unlikely, but still...)
	matches, err := filepath.Glob(filepath.Join(dir, socketPattern))
	if err != nil {
		return fmt.Errorf("failed to find sockets under %s: %w", dir, err)
	}

	payload, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("failed to encode request: %w", err)
	}
	payload = append(payload, '\n')

	var errs []error
	for _, sockPath := range matches {
		err := sendToSocket(sockPath, payload)
		switch {
		case err == nil:
		case errors.Is(err, fs.ErrNotExist):
		case errors.Is(err, syscall.ECONNREFUSED):
			// Listener probably exited without cleaning up its socket.
			logs.Debugf("Removing stale socket %s", sockPath)
			_ = os.Remove(sockPath)
		default:
			errs = append(errs, fmt.Errorf("failed to notify Data Gateway: %w", err))
		}
	}

	return errors.Join(errs...)
}

// sendToSocket writes `payload` to the socket at `sockPath`, giving up after sendTimeout
func sendToSocket(sockPath string, payload []byte) error {
	deadline := time.Now().Add(sendTimeout)
	conn, err := net.DialTimeout("unix", sockPath, sendTimeout)
	if err != nil {
		return err
	}
	defer conn.Close()

	if err := conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	_, err = conn.Write(payload)

	return err
}

// Listen creates a socket specific to this process and calls `handle` in a new goroutine for each request
// written to it. Requests that cannot be decoded (e.g. a plain string instead of JSON) are logged and
// not passed to `handle`. Listening continues until `stop` is called, which also removes the socket.
// `stop` returns once all calls to `handle` have returned, so it must not be called while holding
// a lock that `handle` needs.
var Listen = func(handle func(Request)) (stop func(), err error) {
	dir, err := Dir()
	if err != nil {
		return nil, fmt.Errorf("failed to get sockets directory: %w", err)
	}

	sockPath := socketPath(dir, os.Getpid())
	_ = os.Remove(sockPath) // If leftover from a previous process with the same pid

	lst, err := net.ListenUnix("unix", &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("failed to listen to %s: %w", sockPath, err)
	}

	logs.Debugf("Listening for update requests at %s", sockPath)

	// accept() is tracked by the same WaitGroup as the handlers, so Wait() also waits for accept() to return,
	// after which no new handlers can be started
	var handlers sync.WaitGroup
	handlers.Go(func() { accept(lst, handle, &handlers) })

	return func() {
		_ = lst.Close() // Close() also removes the socket
		handlers.Wait()
	}, nil
}

// accept accepts connections from `lst` until it is closed. Each connection is handled
// in a goroutine tracked by `handlers`.
func accept(lst net.Listener, handle func(Request), handlers *sync.WaitGroup) {
	delay := time.Duration(0)
	for {
		conn, err := lst.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			if delay == 0 {
				logs.Warningf("Failed to accept update request: %w", err)
				delay = 5 * time.Millisecond
			} else {
				delay = min(2*delay, time.Second)
			}
			time.Sleep(delay)

			continue
		}
		delay = 0

		handlers.Go(func() {
			_ = conn.SetReadDeadline(time.Now().Add(readTimeout))

			// One byte past the limit distinguishes "too large" from "truncated"
			lr := &io.LimitedReader{R: conn, N: maxRequestSize + 1}
			var req Request
			err := json.NewDecoder(lr).Decode(&req)
			conn.Close()

			switch {
			case err == nil:
				handle(req)
			case errors.Is(err, io.EOF):
				// The client connected and sent nothing
			case lr.N == 0:
				// The request was cut off by the limit
				logs.Warningf("Request from socket exceeds %d bytes", maxRequestSize)
			default:
				logs.Warningf("Failed to decode request received from socket: %v", err)
			}
		})
	}
}
