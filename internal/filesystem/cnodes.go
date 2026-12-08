package filesystem

/*
#include "helpers.h"
#include "enabled.h"

enum { ptr_size = sizeof(void*) };
*/
import "C"

import (
	"path/filepath"
	"slices"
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

// nodePath is the path to a node as the names and the original names of the nodes from the root to it,
// with the root's empty name first. It is extended with child() while walking down the tree. Children share
// the arrays of their parent's path, so a nodePath must not be kept after the walk has moved on to a sibling.
type nodePath struct {
	names     []string
	origNames []string
}

// rootPath returns the path to the root node
func rootPath() nodePath {
	return nodePath{names: []string{""}, origNames: []string{""}}
}

// child returns the path to the child of this path's node with the name `name` and the original name `origName`.
// Siblings overwrite each other's names in the shared arrays, see nodePath.
func (p nodePath) child(name, origName string) nodePath {
	return nodePath{names: append(p.names, name), origNames: append(p.origNames, origName)}
}

// String returns the path joined with the OS path separator, as used in logs
func (p nodePath) String() string {
	return filepath.Join(p.names...)
}

// pathOf returns the path to `node` by walking up the tree
func getNodePath(node *C.node_t) nodePath {
	p := nodePath{}
	for prnt := node; prnt != nil; prnt = prnt.parent {
		p.names = append(p.names, toGoStr(prnt.name))
		p.origNames = append(p.origNames, toGoStr(prnt.orig_name))
	}
	slices.Reverse(p.names)
	slices.Reverse(p.origNames)

	return p
}

// goNodesToC sets up the field `cNode` under `node`. The fuse operations
// have a C pointer to the root so when we initialize the `cNode` field here,
// the changes will be visible in C. `cNode` fields may already be set if
// goNodesToC is called during a filesystem update. The function also fills in
// the array of children for `cNode`, recursively initializing the children as well.
// `path` is the path to `node`, ending in its name, which is carried along so that
// kernel notifications do not have to walk up the tree with getNodePath().
func goNodesToC(node *goNode, path nodePath) {
	cNode := node.cNode
	name := path.names[len(path.names)-1]
	// node has been in the filesystem before if its inode has been set
	existing := cNode.stat.st_ino != 0
	// ino will later give us the pointer to the node directly.
	// The root keeps FUSE_ROOT_ID (1), set in get_root(), since that is the inode the kernel uses for it.
	ino := cNode.stat.st_ino
	if ino != 1 {
		ino = C.ino_t(uintptr(unsafe.Pointer(cNode)))
		cNode.stat.st_ino = ino
	}

	if cNode.name == nil {
		cNode.name = C.CString(name)
	}
	if cNode.orig_name == nil {
		cNode.orig_name = C.CString(node.meta.Name)
	}

	// The kernel never caches the attributes of directories (see attr_timeout() in enabled.c), only their listings,
	// so a directory needs a notification only when its entries change. A file needs one when its contents change.
	changed := false

	// Prune old nodes that no longer exist in storage
	for name, child := range node.children {
		if child.rootPtr != fi.root {
			collectForgotten(child.cNode, path)
			delete(node.children, name)
			changed = true
		}
	}

	if node.children == nil {
		// File node
		cNode.stat.st_mode = syscall.S_IFREG | 0644
		cNode.stat.st_nlink = 1

		// reuseNode() detects changes from the metadata in S3. The size of the C node cannot be used for this, since S3
		// has the encrypted size and the node may have the decrypted size from CheckHeaderExistence().
		changed = !existing || node.modified
		node.modified = false
		if changed {
			cNode.last_modified.tv_sec = C.time_t(node.meta.LastModified.Unix())
			cNode.stat.st_size = C.off_t(node.meta.Size)
			cNode.offset = -1
		}

		oldHeader := fi.headers[ino]
		if oldHeader.owner != node.meta.Owner || oldHeader.fileID != node.meta.ID {
			fi.headers[ino] = header{owner: node.meta.Owner, fileID: node.meta.ID}
		}
	} else {
		// Directory node
		childCount := C.size_t(len(node.children))
		cNode.stat.st_mode = syscall.S_IFDIR | 0744
		cNode.stat.st_nlink = C.nlink_t(2 + childCount)
		cNode.stat.st_size = 0
		// Timestamp is recalculated from the children so that it can also move backwards
		// if the newest child has been removed.
		cNode.last_modified.tv_sec = 0

		C.free(unsafe.Pointer(cNode.children))
		cNode.children = allocateNodeList(childCount)
		cNode.chld_count = childCount
		nodeSlice := unsafe.Slice(cNode.children, childCount)

		i := 0
		for name, child := range node.children {
			if child.cNode == nil {
				child.cNode = allocateNodePointer()
				changed = true
			}
			goNodesToC(child, path.child(name, child.meta.Name))
			child.cNode.parent = cNode
			nodeSlice[i] = child.cNode

			// Now we update the parent node's timestamp and size
			cNode.stat.st_size += nodeSlice[i].stat.st_size
			cNode.last_modified.tv_sec = max(cNode.last_modified.tv_sec, nodeSlice[i].last_modified.tv_sec)

			i++
		}
	}

	if existing && changed {
		// Created even if the kernel does not know the node, since it also removes changed files from our cache
		note := newKernelNote(cNode, path, false)
		if knownToKernel(cNode) {
			fi.notes = append(fi.notes, note)
		}
	}

	// Making sure sorting and searching use the same comparison function (the one in C)
	C.sort_node_children(cNode)
}

// collectForgotten is called when a node and all its children need to be removed from kernel cache.
// It assigns offset as -2 so that any possible lookup() calls dismiss these nodes outright.
// A node the kernel knows is kept in fi.forgotten until the kernel forgets it, see ForgetNode().
// A node the kernel does not know is freed right away, since no FORGET will come for it.
// `prntPath` is the path to the node's parent.
// The write lock must be held, so that lookups cannot change while this runs.
func collectForgotten(node *C.node_t, prntPath nodePath) {
	path := prntPath.child(toGoStr(node.name), toGoStr(node.orig_name))

	// Children first, since their notifications read this node's inode, and ForgetNode() may free it
	for _, child := range unsafe.Slice(node.children, node.chld_count) {
		collectForgotten(child, path)
	}

	node.offset = -2
	note := newKernelNote(node, path, true)
	ino := node.stat.st_ino
	fi.forgotten[ino] = node
	if node.lookups <= 0 {
		// The kernel does not know the node, so there is nothing to notify, and no FORGET will come for it.
		// newKernelNote() has already removed it from our cache.
		ForgetNode(ino)

		return
	}
	fi.notes = append(fi.notes, note)
}

// freeNodes calls C function free_nodes()
// This is a separate Go function so it can be used in tests
func freeNodes(root *C.node_t) {
	C.free_nodes(root)
}

// toGoStr coverts C string to Go string
// This is a separate Go function so it can be used in tests
func toGoStr(str *C.char) string {
	return C.GoString(str)
}

// toCStr coverts Go string to C string
// This is a separate Go function so it can be used in tests
func toCStr(str string) *C.char {
	return C.CString(str)
}

// freeCPtr frees memory allocated in C
// This is a separate Go function so it can be used in tests
func freeCPtr(ptr unsafe.Pointer) {
	C.free(ptr)
}

// allocateNodeList reserves memory for an array of node pointers in C.
// This is a separate Go function so it can be used in tests
func allocateNodeList(length C.size_t) **C.node_t {
	return (**C.node_t)(C.malloc(C.ptr_size * length))
}

// allocateNodePointer reserves memory for a single node pointer in C
// and initializes the memory with zeroes.
// This is a separate Go function so it can be used in tests
func allocateNodePointer() *C.node_t {
	return (*C.node_t)(C.calloc(1, C.sizeof_struct_Node))
}

func searchNode(path string) *C.node_t {
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath)) //nolint:nlreturn

	if fi.root == nil || fi.root.cNode == nil {
		return nil
	}

	return C.search_node(fi.root.cNode, cpath) //nolint:nlreturn
}

// knownToKernel returns true if the kernel may have cached `node`, i.e. it has looked up the node and not yet
// forgotten it. Nodes the kernel does not know need no notifications, since the kernel asks for their current
// state when it next needs them. The root is never looked up, but the kernel always knows it.
// The write lock must be held, since lookups change while only the read lock is held.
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

func updateParentSizes(node *C.node_t, oldSize C.off_t) {
	diff := node.stat.st_size - oldSize
	for prnt := node.parent; prnt != nil; prnt = prnt.parent {
		prnt.stat.st_size += diff
	}
}

// GetNodeChildren returns the children of node at the end of `path`.
func GetNodeChildren(path string) []string {
	// The tree may be modified concurrently by updateObjects() or UpdateFilesystem()
	defer rLockState()()

	node := searchNode(path)
	if node == nil {
		return nil
	}

	goNodes := unsafe.Slice(node.children, node.chld_count)
	children := make([]string, node.chld_count)

	for i := range int(node.chld_count) {
		children[i] = C.GoString(goNodes[i].orig_name)
	}

	return children
}
