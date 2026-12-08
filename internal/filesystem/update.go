package filesystem

/*
#include "helpers.h"
#include "enabled.h"
*/
import "C"

import (
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"sda-filesystem/internal/api"
	"sda-filesystem/internal/logs"
	"sda-filesystem/internal/notify"
)

// bucketsBridge receives the user's SD Connect buckets after every full update, when an export adds a new bucket,
// and when ReportBuckets() is called. See reportBuckets().
var bucketsBridge func(buckets []string)

// SetBucketsBridge sets the function that receives the user's SD Connect buckets whenever they may have changed,
// e.g. so that the GUI can refresh its list of buckets.
func SetBucketsBridge(fn func(buckets []string)) {
	bucketsBridge = fn
}

// ReportBuckets sends the user's current SD Connect buckets to the function set with SetBucketsBridge().
// Does nothing if the filesystem has been unmounted.
func ReportBuckets() {
	fi.guard.whileMounted(reportBuckets)
}

// reportBuckets sends the user's SD Connect buckets to bucketsBridge. Must be called within
// fi.guard.whileMounted(), since reading the buckets needs the lock.
func reportBuckets() {
	if bucketsBridge == nil {
		return
	}
	bucketsBridge(GetNodeChildren(api.SDConnect.ForPath() + "/" + api.GetProjectName()))
}

// WaitForUpdate updates the filesystem if it receives a SIGUSR2 signal,
// and adds exported objects to the filesystem when they are sent to this process with notify.Send().
// The function does not update the filesystem again if it receives a signal while
// an update is already in progress. In the GUI version, the `notify` channel is used
// to trigger the update process instead of calling UpdateFilesystem() directly.
// `notify` should be buffered so that signals are not lost while the GUI is busy.
// The function returns once the filesystem is unmounted, and then closes `notify` if it is not nil.
func WaitForUpdate(notify chan<- struct{}) {
	if notify != nil {
		defer close(notify)
	}

	stop := fi.guard.unmounted()
	select {
	case <-stop:
		return // Unmounted before this function started
	default:
	}

	s := make(chan os.Signal, 1)
	signal.Notify(s, syscall.SIGUSR2)

	fi.guard.onUnmount(func() {
		// signal.Stop() guarantees that nothing is sent to `s` after it returns, so `s` can then be closed
		signal.Stop(s)
		close(s)
	})

	if err := startExportListener(); err != nil {
		logs.Warningf("Data Gateway will not be updated automatically after exports: %w", err)
	}

	handleUpdateSignals(s, notify, UpdateFilesystem)
}

// handleUpdateSignals either sends a value to `notify`, or calls `update` if `notify` is nil, for each signal received from `s`.
// If `notify` already contains a value, the signal is ignored since the GUI has not yet started the previous update.
// The function returns once `s` is closed (WaitForUpdate() does this after StopMountedWork()), or a signal is received after
// the filesystem has been unmounted, and a possible update in progress has finished.
func handleUpdateSignals(s <-chan os.Signal, notify chan<- struct{}, update func()) {
	busy := make(chan struct{}, 1)
	for range s {
		if fi.guard.isUnmounted() {
			break
		}

		// notify is used in GUI
		if notify != nil {
			select {
			case notify <- struct{}{}:
			default:
			}

			continue
		}

		// Skip this if an update is still running
		select {
		case busy <- struct{}{}:
			go func() {
				defer func() { <-busy }()

				update()
			}()
		default:
		}
	}

	// Blocks until a possible update goroutine has released `busy`
	busy <- struct{}{}
}

// UpdateFilesystem updates the filesystem to reflect any changes
// that have occurred the S3 storage. Does not unmount fuse at any point.
// Does nothing if the filesystem has already been unmounted.
func UpdateFilesystem() {
	if !fi.guard.whileMounted(updateFilesystem) {
		logs.Debug("Not updating Data Gateway since it has been unmounted")
	}
}

// updateFilesystem does the work of UpdateFilesystem()
func updateFilesystem() {
	logs.Info("Updating Data Gateway")

	unlockFun := rwLockState()
	func() {
		// Recover here, not in updateFilesystem(), so that the lock is released even if the update panics
		defer checkPanic()

		buildGoTree()
		goNodesToC(fi.root, rootPath())
	}()
	notes := takeNotifications()
	unlockFun()

	logs.Info("Data Gateway filesystem updated")
	sendNotifications(notes)
	reportBuckets()
}

// startExportListener starts listening to update requests from exports. The objects of each request
// are added to the filesystem with updateObjects(). Requests without a bucket or objects are ignored,
// as are requests received after the filesystem has been unmounted. The listener is stopped in StopMountedWork().
func startExportListener() error {
	stop, err := notify.Listen(func(req notify.Request) {
		if req.Bucket == "" || len(req.Objects) == 0 {
			return
		}
		fi.guard.whileMounted(func() { updateObjects(req.Bucket, req.Objects) })
	})
	if err != nil {
		return err
	}

	fi.guard.onUnmount(stop)

	return nil
}

// updateObjects adds the objects `objects` uploaded to SD Connect bucket `bucket` into the filesystem,
// or updates them if they already exist. The rest of the filesystem is not touched. If the bucket is not
// yet in the filesystem, it is added. Does nothing if SD Connect is not part of the filesystem.
var updateObjects = func(bucket string, objects []string) {
	meta, err := getExportedObjects(bucket, objects)
	if err != nil {
		logs.Errorf("Cannot update filesystem with new exports: %w", err)

		return
	}
	if len(meta) > 0 && addObjects(bucket, meta) {
		reportBuckets()
	}
}

// getExportedObjects gets the metadata of `objects` in `bucket` from S3. The lock is only held while
// reading the filesystem, not while listing, so that the filesystem stays usable during the listing.
// Returns nothing if SD Connect is not part of the filesystem.
func getExportedObjects(bucket string, objects []string) ([]api.Metadata, error) {
	objects = slices.DeleteFunc(objects, func(obj string) bool {
		return obj == "" || strings.HasSuffix(obj, "/")
	})
	if len(objects) == 0 {
		return nil, nil
	}

	unlockFun := rLockState()
	projectNode, projectPath := findSDConnectProject()
	unlockFun()
	if projectNode == nil {
		return nil, nil
	}

	// Exported objects usually share a prefix, so only that part of the bucket needs to be listed
	all, err := api.GetObjects(api.SDConnect, bucket, projectPath+"/"+bucket, "", commonPrefix(objects))
	if err != nil {
		return nil, err
	}

	meta := make([]api.Metadata, 0, len(objects))
	for _, obj := range objects {
		idx, found := slices.BinarySearchFunc(all, obj, func(m api.Metadata, name string) int {
			return strings.Compare(m.Name, name)
		})
		if found {
			meta = append(meta, all[idx])
		}
	}

	return meta, nil
}

// commonPrefix returns the longest prefix shared by all of `names`
func commonPrefix(names []string) string {
	prefix := names[0]
	for _, name := range names[1:] {
		n := 0
		for n < len(prefix) && n < len(name) && prefix[n] == name[n] {
			n++
		}
		prefix = prefix[:n]
	}

	return prefix
}

// addObjects adds the objects described by `meta` to `bucket` while holding the lock, and notifies the kernel
// of the changes after releasing it. Returns true if the bucket was added.
func addObjects(bucket string, meta []api.Metadata) bool {
	unlockFun := rwLockState()
	newBucket := addObjectsLocked(bucket, meta)
	notes := takeNotifications()
	unlockFun()

	sendNotifications(notes)

	return newBucket
}

// addObjectsLocked does the work of addObjects() while the write lock is held
func addObjectsLocked(bucket string, meta []api.Metadata) bool {
	projectNode, projectPath := findSDConnectProject()
	if projectNode == nil {
		return false
	}

	bucketSafe := bucket
	bucketNode := projectNode.children[bucket]
	newBucket := bucketNode == nil
	if newBucket {
		// Bucket names are globally unique, so a bucket that is not in the filesystem
		// must have been created by the user during the export.
		logs.Debugf("Creating directory %s", filepath.FromSlash(projectPath+"/"+bucket))
		bucketSafe = makeNode(projectNode.children, api.Metadata{Name: bucket}, true, true, projectPath)
		bucketNode = projectNode.children[bucketSafe]
		bucketNode.cNode = allocateNodePointer()
	}
	bucketPath := projectPath + "/" + bucketSafe

	bucketC := bucketNode.cNode
	oldSize := bucketC.stat.st_size

	createLevel(bucketNode, meta, bucketPath) // recursively creates the Go nodes for objects

	projectNodePath := getNodePath(projectNode.cNode)
	goNodesToC(bucketNode, projectNodePath.child(bucketSafe, bucketNode.meta.Name))
	if newBucket {
		appendChild(projectNode.cNode, bucketC)
		// Project has a new entry, so the kernel's cached listing of the project is outdated.
		if knownToKernel(projectNode.cNode) {
			fi.notes = append(fi.notes, newKernelNote(projectNode.cNode, projectNodePath, false))
		}
	}

	// Update metadata of parents
	sizeDiff := bucketC.stat.st_size - oldSize
	for prnt := bucketC.parent; prnt != nil; prnt = prnt.parent {
		prnt.stat.st_size += sizeDiff
		prnt.last_modified.tv_sec = max(prnt.last_modified.tv_sec, bucketC.last_modified.tv_sec)
	}

	logs.Infof("Added %d exported object(s) to Data Gateway", len(meta))

	return newBucket
}

// findSDConnectProject returns the Go node of the user's SD Connect project and the path to it,
// or nil if SD Connect is not part of the filesystem. The lock must be held.
func findSDConnectProject() (*goNode, string) {
	if fi.root == nil {
		return nil, ""
	}
	repNode, ok := fi.root.children[api.SDConnect.ForPath()]
	if !ok {
		return nil, ""
	}
	project := api.GetProjectName()
	projectNode, ok := repNode.children[project]
	if !ok || projectNode.cNode == nil {
		return nil, ""
	}

	return projectNode, "/" + api.SDConnect.ForPath() + "/" + project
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
