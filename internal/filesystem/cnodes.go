package filesystem

/*
#include "helpers.h"
#include "enabled.h"

enum { ptr_size = sizeof(void*) };
*/
import "C"

import (
	"syscall"
	"unsafe"
)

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
// A node the kernel knows is kept in fi.forgotten until ForgetNode() is called for it.
// A node the kernel does not know is freed right away, since no FORGET will come for it.
// `prntPath` is the path to the node's parent.
// The write lock must be held: lookups increase `lookups` while holding only the read lock,
// so the write lock ensures that no lookup can make the kernel know a node after it has been freed here.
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

func updateParentSizes(node *C.node_t, oldSize C.off_t) {
	diff := node.stat.st_size - oldSize
	for prnt := node.parent; prnt != nil; prnt = prnt.parent {
		prnt.stat.st_size += diff
	}
}

// appendChild adds `child` to the children of `prnt` in C without visiting the other children
func appendChild(prnt, child *C.node_t) {
	count := prnt.chld_count + 1
	children := allocateNodeList(count)
	childSlice := unsafe.Slice(children, count)
	copy(childSlice, unsafe.Slice(prnt.children, prnt.chld_count))
	childSlice[count-1] = child

	C.free(unsafe.Pointer(prnt.children))
	prnt.children = children
	prnt.chld_count = count
	prnt.stat.st_nlink++
	child.parent = prnt

	// Making sure sorting and searching use the same comparison function (the one in C)
	C.sort_node_children(prnt)
}

// GetNodeChildren returns the children of node at the end of `path`.
func GetNodeChildren(path string) []string {
	// The tree may be modified concurrently by updateObjectsAfterExport() or UpdateFilesystem()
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
