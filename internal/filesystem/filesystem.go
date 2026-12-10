package filesystem

/*
#cgo CFLAGS: -DGO_CGO_BUILD -D_FILE_OFFSET_BITS=64 -DFUSE_DARWIN_ENABLE_EXTENSIONS=0 -g -Wall -Wextra -Wno-unused-parameter
#cgo pkg-config: fuse3
#cgo nocallback search_node
#cgo nocallback sort_node_children
#cgo nocallback free_nodes
#include <stdio.h>
#include "helpers.h"
#include "enabled.h"

static node_t fuse_root = {0};

static inline node_t *get_root() {
	fuse_root.stat.st_ino = 1; // FUSE_ROOT_ID

	return &fuse_root;
}
*/
import "C"

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"syscall"
	"unsafe"

	"sda-filesystem/internal/api"
	"sda-filesystem/internal/logs"
	"sda-filesystem/internal/mountpoint"

	"github.com/sirupsen/logrus"
)

var panicBridge func()

var fi = fuseInfo{
	headers:   make(map[C.ino_t]header),
	forgotten: make(map[C.ino_t]*C.node_t),
	guard:     mountGuard{stop: make(chan struct{})},
}

// fuseInfo stores variables relevant to the filesystem
type fuseInfo struct {
	mount     string
	root      *goNode
	state     C.fs_state_t // Only needed for lock and session
	headers   map[C.ino_t]header
	forgotten map[C.ino_t]*C.node_t
	ready     chan<- struct{}
	notes     []kernelNote
	guard     mountGuard
	guiFun    func(api.Repo, string, int)
}

type header struct {
	value  string
	owner  string
	fileID string
}

// goNode is a representation of a file/directory in Go
type goNode struct {
	meta     api.Metadata
	children map[string]*goNode
	cNode    *C.node_t // Helps keep track of pointers in C during filesystem updates
	rootPtr  *goNode   // So that we can keep track which nodes are persistent across updates.
	modified bool      // Set by reuseNode() when a file has changed in storage, cleared in goNodesToC()
}

// SetPanicBridge initializes the signal which informs Wails that program has paniced
func SetPanicBridge(fn func()) {
	panicBridge = fn
}

// checkPanic recovers from panic if one occured. Used for GUI
var checkPanic = func() {
	if panicBridge != nil {
		if err := recover(); err != nil {
			logs.Errorf("Something went wrong when creating Data Gateway: %w",
				fmt.Errorf("%v\n\n%s", err, string(debug.Stack())))
			// Send alert
			panicBridge()
		}
	}
}

// MountFilesystem mounts filesystem to directory `mount`
func MountFilesystem(mount string, fun func(api.Repo, string, int), ready chan struct{}) int {
	fi.mount = mount
	fi.ready = ready
	fi.guiFun = fun
	fi.state.root = C.get_root() // C pointer to root node is constant
	fi.guard.reset()

	func() {
		defer checkPanic()

		logs.Info("Initializing in-memory Data Gateway filesystem")
		buildGoTree()
	}()

	m := C.CString(mount)
	defer C.free(unsafe.Pointer(m)) //nolint:nlreturn
	defer C.fflush(nil)

	var fuseDebug C.int
	if logs.GetLevel() == logrus.TraceLevel {
		fuseDebug = 1
	}

	logs.Infof("Mounting Data Gateway at %s", mount)
	// mount_filesystem() hangs until unmount
	ret := int(C.mount_filesystem(&fi.state, m, fuseDebug)) //nolint:gocritic,nlreturn

	fi.root = nil
	fi.state.se = nil // Session was destroyed in mount_filesystem()

	if ret < 0 {
		logs.Errorf("FUSE session loop error: %v", syscall.Errno(-ret))

		return 1
	}

	return 0
}

// UnmountFilesystem unmounts fuse, causing the memory in C to be freed in DestroyFilesystem()
func UnmountFilesystem() error {
	unlockFun := rwLockState()
	api.DeleteWhitelistedKeys()
	unlockFun()

	return mountpoint.Unmount(fi.mount)
}

// rootCNode returns the C root node which other files cannot reference directly
func rootCNode() *C.node_t {
	return C.get_root()
}

// rwLockState is used to hold a lock that the fuse operations in C also share
func rwLockState() func() {
	return lockState(true)
}

// rLockState is like rwLockState() but only for reading
func rLockState() func() {
	return lockState(false)
}

// lockState acquires the lock shared with the fuse operations for writing or reading, and returns the unlock function
func lockState(write bool) func() {
	runtime.LockOSThread()
	if write {
		C.pthread_rwlock_wrlock(&fi.state.lock)
	} else {
		C.pthread_rwlock_rdlock(&fi.state.lock)
	}

	return func() {
		C.pthread_rwlock_unlock(&fi.state.lock)
		runtime.UnlockOSThread()
	}
}
