package filesystem

/*
#include "helpers.h"
#include "enabled.h"
*/
import "C"

import (
	"syscall"
	"unsafe"

	"sda-filesystem/internal/api"
	"sda-filesystem/internal/logs"
)

// kernelNote is a notification telling the kernel that a node has changed (invalidation) or no longer exists (deletion).
// Notifications are queued in fi.notes while the write lock is held, and sent with sendNotifications() after it
// has been released, since the kernel may respond to them with requests that need the lock, e.g. FORGET.
// They contain no node pointers, since FORGET may free the node before they are sent.
type kernelNote struct {
	ino    C.ino_t
	parent C.ino_t // Only for deletions
	name   string  // Only for deletions
	path   string  // Only for logging
	delete bool
}

// knownToKernel returns true if the kernel may have cached `node`, i.e. it has looked up the node and not yet
// forgotten it. Nodes the kernel does not know need no notifications, since the kernel asks for their current
// state when it next needs them. The root is never looked up, but the kernel always knows it.
// The write lock must be held, since lookups increase `lookups` while holding only the read lock.
func knownToKernel(node *C.node_t) bool {
	return node.stat.st_ino == 1 || node.lookups > 0
}

// newKernelNote creates a notification about `node`, whose path is `path`, see kernelNote.
// If the node is an SD Connect file, its contents are also removed from our cache right away. Doing this while holding
// the lock ensures that no read sees the node's new size with old cached contents. The write lock must be held.
func newKernelNote(node *C.node_t, path nodePath, toDelete bool) kernelNote {
	if node.children == nil && api.Repo(path.origNames[1]) == api.SDConnect {
		api.DeleteFileFromCache(api.SDConnect, path.origNames, int64(node.stat.st_size))
	}

	note := kernelNote{ino: node.stat.st_ino, path: path.String(), delete: toDelete}
	if toDelete {
		note.parent = node.parent.stat.st_ino
		note.name = toGoStr(node.name)
	}

	return note
}

// takeNotifications empties the queue of notifications and returns its contents. The write lock must be held.
func takeNotifications() []kernelNote {
	notes := fi.notes
	fi.notes = nil

	return notes
}

// sendNotifications sends the notifications taken with takeNotifications() to the kernel.
// Must be called without the lock, but before the session is destroyed, i.e. within fi.guard.whileMounted().
// A node may have been freed after the notification was queued, in which case the kernel
// no longer knows its inode and ignores the notification.
func sendNotifications(notes []kernelNote) {
	for _, note := range notes {
		operation := "invalidate"
		if note.delete {
			operation = "delete"
		}
		switch errno := notifyKernel(note); errno {
		case 0:
		case syscall.ENOENT:
			// The kernel forgot the node after the notification was queued, so it has nothing cached to update
			logs.Debugf("Kernel did not need to %s node %s since it no longer knows it", operation, note.path)
		default:
			logs.Warningf("Kernel was not able to %s node %s: %v", operation, note.path, errno)
		}
	}
}

// notifyKernel sends `note` to the kernel. Returns the error from the kernel, or 0 on success.
var notifyKernel = func(note kernelNote) syscall.Errno {
	var ret C.int
	if note.delete {
		name := C.CString(note.name)
		ret = C.delete_entry(&fi.state, note.parent, note.ino, name) //nolint:gocritic,nlreturn
		C.free(unsafe.Pointer(name))
	} else {
		ret = C.invalidate_inode(&fi.state, note.ino) //nolint:gocritic,nlreturn
	}

	return syscall.Errno(-ret)
}
