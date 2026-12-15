package filesystem

/*
#include <errno.h>
#include "helpers.h"
*/
import "C"

import (
	"encoding/base64"
	"math"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"unsafe"

	"sda-filesystem/internal/api"
	"sda-filesystem/internal/logs"
)

// Crypt4GH constants
const BlockSize int64 = 65536
const MacSize int64 = 28
const CipherBlockSize = BlockSize + MacSize

// InitFilesystem is called during the init operation once the kernel has connected
// to the filesystem. It creates the C tree from the Go tree built in MountFilesystem(), so that C memory
// exists only between the init and destroy operations.
//
//export InitFilesystem
func InitFilesystem() {
	defer checkPanic()
	goNodesToC(fi.root, rootPath())
	fi.notes = nil
	logs.Info("Data Gateway filesystem completed")

	select {
	case fi.ready <- struct{}{}:
	default:
	}
}

// StopMountedWork is called at the start of the destroy operation, without holding the lock.
// It stops listening to export requests and waits for work started with fi.guard.whileMounted(), e.g. updates,
// since it needs the lock and the session, which are destroyed after the destroy operation. No such work starts after this.
//
//export StopMountedWork
func StopMountedWork() {
	fi.guard.shutdown()
	fi.guard.running.Wait()
}

// DestroyFilesystem is called during the destroy operation to free the filesystem
//
//export DestroyFilesystem
func DestroyFilesystem() {
	for ino := range fi.forgotten {
		ForgetNode(ino)
	}

	if fi.root != nil && fi.root.cNode != nil {
		root := fi.root.cNode
		freeNodes(root)
		*root = C.node_t{} // reset fuse_root
	}
	fi.root = nil
	fi.notes = nil
	clear(fi.headers)
}

// IsValidOpen is only applicable when running on macOS
//
//export IsValidOpen
func IsValidOpen(pid C.int) bool {
	for _, process := range []string{"Finder", "QuickLook"} {
		grep := exec.Command("pgrep", "-f", process)
		if res, err := grep.Output(); err == nil {
			pids := strings.Split(string(res), "\n")

			for i := range pids {
				pidInt, err := strconv.Atoi(pids[i])
				if err == nil && pidInt == int(pid) {
					logs.Debugf("%s trying to preview files", process)

					return false
				}
			}
		}
	}

	return true
}

// ForgetNode frees the memory of a single node
//
//export ForgetNode
func ForgetNode(ino C.ino_t) {
	node, ok := fi.forgotten[ino]
	if !ok {
		return
	}

	delete(fi.headers, ino)
	delete(fi.forgotten, ino)
	C.free(unsafe.Pointer(node.name))
	C.free(unsafe.Pointer(node.orig_name))
	C.free(unsafe.Pointer(node.children))
	C.free(unsafe.Pointer(node))
}

// CheckHeaderExistence tries to confirm the existence of a header for object represented by `node`.
// If the header is not found in the collection of headers retrieved from Vault, the header is
// still a part of the file in object storage.
// The object's size is also updated from encrypted size to decrypted size.
// Succesful header retrieval returns node offset, failure returns -1.
//
//export CheckHeaderExistence
func CheckHeaderExistence(node *C.node_t) int64 {
	path := getNodePath(node)
	logs.Debugf("Checking existence of header for object %s", path)

	rep := api.Repo(path.origNames[1])
	if (rep == api.SDApply && len(path.origNames) < 4) ||
		(rep == api.SDConnect && len(path.origNames) < 5) {
		logs.Errorf("Path %s is too short for an object", path)

		return -1
	}

	var bucket, object string
	if rep == api.SDConnect {
		bucket = path.origNames[3]
		object = strings.Join(path.origNames[4:], "/")
	} else {
		bucket = base64.RawURLEncoding.EncodeToString([]byte(path.origNames[2]))
		object = strings.Join(path.origNames[3:], "/")
	}

	hdr := fi.headers[node.stat.st_ino]
	hdrValue, err := api.GetFileHeader(rep, bucket, object, hdr.owner, hdr.fileID)
	if err != nil {
		logs.Errorf("Failed to retrieve header from Vault for object %s: %w", path, err)

		return -1
	}

	var offset int64
	switch {
	case hdrValue != "":
		hdr.value = hdrValue
		fi.headers[node.stat.st_ino] = hdr
		logs.Debugf("Header found for object %s", path)
	case rep != api.SDConnect:
		logs.Errorf("Object %s has no header", path)

		return -1
	default:
		hdrValue, offset, err = api.GetReencryptedHeader(bucket, object)
		if err != nil {
			logs.Errorf("Failed to retrieve header from Allas for object %s: %w", path, err)

			return -1
		}

		logs.Debugf("Re-encrypted header found for object %s", path)
		hdr.value = hdrValue
		fi.headers[node.stat.st_ino] = hdr
	}

	bodySize := node.stat.st_size - C.int64_t(offset)
	if bodySize < 0 {
		logs.Errorf("File %s is too small (%d bytes) for its header size (%d bytes)", path, bodySize, len(hdr.value))
		delete(fi.headers, node.stat.st_ino)

		return -1
	}

	oldSize := node.stat.st_size
	node.stat.st_size = calculateDecryptedSize(bodySize)
	updateParentSizes(node, oldSize)

	return offset
}

// calculateDecryptedSize calculates the decrypted size of an headerless encrypted file
var calculateDecryptedSize = func(bodySize C.off_t) C.off_t {
	nBlocks := C.off_t(math.Ceil(float64(bodySize) / float64(CipherBlockSize)))

	return bodySize - nBlocks*C.off_t(MacSize)
}

// DownloadData uses S3 to download a maximum of `size` bytes to the fuse layer. It returns a C buffer
// containing the requested data. The actual length of the buffer must be conveyed to C with `nBytes`.
// If no header is found for node (even an empty one), the file is not encrypted and, therefore, cannot be read.
//
//nolint:nlreturn
//export DownloadData
func DownloadData(node *C.node_t, size C.size_t, offset C.off_t, errNo *C.int, nBytes *C.size_t) *C.char {
	path := getNodePath(node)

	rep := api.Repo(path.origNames[1])
	if (rep == api.SDApply && len(path.origNames) < 4) ||
		(rep == api.SDConnect && len(path.origNames) < 5) {
		logs.Errorf("Path %s is too short for an object", path)
		*errNo = C.EFAULT

		return nil
	}

	header := fi.headers[node.stat.st_ino]
	if header.value == "" {
		logs.Errorf("You do not have permission to access file %s: %s", path,
			http.StatusText(http.StatusUnavailableForLegalReasons))
		*errNo = C.EACCES

		return nil
	}

	if offset >= node.stat.st_size {
		return nil
	}

	// Better for api to not to have to know how filesystem is constructed
	pathNames := path.origNames[2:]
	if rep == api.SDConnect {
		pathNames = path.origNames[3:]
	}

	data, err := api.DownloadData(rep, pathNames, path.String(), header.owner, header.fileID, header.value,
		int64(offset), int64(offset)+int64(size), int64(node.offset), int64(node.stat.st_size))
	if err != nil {
		logs.Errorf("Retrieving data failed for %s: %w", path, err)
		*errNo = C.EIO

		return nil
	}
	*nBytes = C.size_t(len(data))

	return (*C.char)(C.CBytes(data))
}
