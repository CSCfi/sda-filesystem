package filesystem

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/sirupsen/logrus"

	"sda-filesystem/internal/api"
	"sda-filesystem/internal/logs"
	"sda-filesystem/internal/notify"
)

// stopMountedWork calls StopMountedWork() like s3_destroy() does
func stopMountedWork(t *testing.T) {
	t.Helper()

	t.Cleanup(func() {
		fi.guard.reset()
	})
	StopMountedWork()
}

func TestWaitForUpdate(t *testing.T) {
	// Catch the signal in the test as well so that the default action of SIGUSR2,
	// which terminates the process, cannot happen before WaitForUpdate() is ready
	caught := make(chan os.Signal, 1)
	signal.Notify(caught, syscall.SIGUSR2)
	defer signal.Stop(caught)

	// Do not create a real socket
	origListen := notify.Listen
	notify.Listen = func(func(notify.Request)) (func(), error) { return func() {}, nil }
	defer func() { notify.Listen = origListen }()

	notifyCh := make(chan struct{}, 1)
	returned := make(chan struct{})
	go func() {
		WaitForUpdate(notifyCh)
		close(returned)
	}()

	// Keep sending signals until WaitForUpdate() has registered for them
	timeout := time.After(5 * time.Second)
	for received := false; !received; {
		if err := syscall.Kill(os.Getpid(), syscall.SIGUSR2); err != nil {
			t.Fatalf("Failed to send signal: %s", err.Error())
		}

		select {
		case <-notifyCh:
			received = true
		case <-timeout:
			t.Fatal("Signal did not reach notify channel")
		// retry in next loop
		case <-time.After(10 * time.Millisecond):
		}
	}

	// Unmounting stops WaitForUpdate() without needing another signal
	stopMountedWork(t)
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("WaitForUpdate() did not return after unmount")
	}
	for range notifyCh { // Possible leftover values from the extra signals
	}
}

func TestWaitForUpdate_AlreadyStopped(t *testing.T) {
	origListen := notify.Listen
	notify.Listen = func(func(notify.Request)) (func(), error) {
		t.Error("Listener should not have been started")

		return func() {}, nil
	}
	defer func() { notify.Listen = origListen }()
	stopMountedWork(t)

	notifyCh := make(chan struct{}, 1)
	returned := make(chan struct{})
	go func() {
		WaitForUpdate(notifyCh)
		close(returned)
	}()

	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("WaitForUpdate() did not return")
	}
	if _, ok := <-notifyCh; ok {
		t.Error("notify channel should have been closed")
	}
}

// Goroutines of a previous mount must notice the unmount even if the next mount has already reset the updates
func TestWaitForUpdate_Remount(t *testing.T) {
	listening := make(chan struct{})
	listenerStopped := make(chan struct{})

	origListen := notify.Listen
	notify.Listen = func(func(notify.Request)) (func(), error) {
		close(listening)

		return func() { close(listenerStopped) }, nil
	}
	t.Cleanup(func() {
		notify.Listen = origListen
		stopMountedWork(t)
	})

	returned := make(chan struct{})
	go func() {
		WaitForUpdate(nil)
		close(returned)
	}()

	select {
	case <-listening:
	case <-time.After(5 * time.Second):
		t.Fatal("Listener was not started")
	}

	StopMountedWork()
	fi.guard.reset() // Like the next MountFilesystem()

	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("WaitForUpdate() did not return")
	}

	select {
	case <-listenerStopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Listener was not stopped")
	}
}

// No work may be running once StopMountedWork() has returned, even if whileMounted() is called concurrently
func TestWhileMounted_ConcurrentStop(t *testing.T) {
	var stopReturned atomic.Bool
	var late atomic.Int32
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			fi.guard.whileMounted(func() {
				if stopReturned.Load() {
					late.Add(1)
				}
			})
		})
	}

	stopMountedWork(t)
	stopReturned.Store(true)
	wg.Wait()

	if n := late.Load(); n > 0 {
		t.Errorf("%d call(s) ran after StopMountedWork() returned", n)
	}
	if fi.guard.whileMounted(func() { t.Error("Function should not run after StopMountedWork()") }) {
		t.Error("whileMounted() should return false after StopMountedWork()")
	}
}

func TestHandleUpdateSignals(t *testing.T) {
	var tests = []struct {
		testname         string
		notify           chan struct{}
		prefilled        bool
		expectedNotified int
		expectedUpdates  int32
	}{
		{
			// GUI
			"OK_NOTIFY", make(chan struct{}, 1), false, 1, 0,
		},
		{
			// CLI
			"OK_NIL_NOTIFY", nil, false, 0, 1,
		},
		{
			// Nobody is receiving from notify at the moment, GUI should still be the one to update
			"OK_NO_RECEIVER", make(chan struct{}), false, 0, 0,
		},
		{
			// GUI has not yet started the previous update
			"OK_NOTIFY_FULL", make(chan struct{}, 1), true, 1, 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			var updates atomic.Int32
			if tt.prefilled {
				// Fill up channel -> update should not happen
				tt.notify <- struct{}{}
			}

			s := make(chan os.Signal, 1)
			s <- syscall.SIGUSR2
			close(s)
			handleUpdateSignals(s, tt.notify, func() { updates.Add(1) })

			if len(tt.notify) != tt.expectedNotified {
				t.Errorf("Incorrect number of values in notify. Expected=%d, received=%d", tt.expectedNotified, len(tt.notify))
			}
			if updates.Load() != tt.expectedUpdates {
				t.Errorf("Incorrect number of updates. Expected=%d, received=%d", tt.expectedUpdates, updates.Load())
			}
		})
	}
}

func TestHandleUpdateSignals_Busy(t *testing.T) {
	var updates atomic.Int32
	started := make(chan struct{}, 10)
	release := make(chan struct{})
	update := func() {
		updates.Add(1)
		started <- struct{}{}
		<-release // Wait until release is read
	}

	s := make(chan os.Signal, 10)
	for range cap(s) {
		s <- syscall.SIGUSR2
	}
	close(s)

	done := make(chan struct{})
	go func() {
		handleUpdateSignals(s, nil, update)
		close(done)
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("Update did not start")
	}

	// Signals received while the update is in progress should be ignored
	timeout := time.After(5 * time.Second)
	for len(s) > 0 {
		select {
		case <-timeout:
			t.Fatal("Signals were not received")
		case <-time.After(time.Millisecond):
		}
	}
	// The last signal may still be in processing, so give it time to be ignored before releasing the update.
	// This also gives possible extra updates time to start before they are counted.
	time.Sleep(100 * time.Millisecond)
	close(release)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Function did not return")
	}

	if updates.Load() != 1 {
		t.Errorf("Signals received during an update should have been ignored. Expected 1 update, received %d", updates.Load())
	}
}

func TestHandleUpdateSignals_Again(t *testing.T) {
	var tests = []struct {
		testname string
		notify   chan struct{}
	}{
		{"OK_NOTIFY", make(chan struct{}, 2)},
		{"OK_NIL_NOTIFY", nil},
	}

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			var updates atomic.Int32
			s := make(chan os.Signal)
			done := make(chan struct{})
			go func() {
				handleUpdateSignals(s, tt.notify, func() { updates.Add(1) })
				close(done)
			}()

			// Once the previous update has finished, the next signal should cause a new update
			s <- syscall.SIGUSR2
			time.Sleep(100 * time.Millisecond) // Give the first update time to finish
			s <- syscall.SIGUSR2
			close(s)

			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("Function did not return")
			}

			// Signals are handled as updates in CLI and as values left in notify in GUI
			if handled := int(updates.Load()) + len(tt.notify); handled != 2 {
				t.Errorf("Incorrect number of handled signals. Expected=2, received=%d", handled)
			}
		})
	}
}

// Beginning of helper functions for TestUpdateFilesystem()

// collectSubtree collects the paths of `node` and all its descendants, as well as the expected
// calls to api.DeleteFileFromCache() for the SD Connect files among them
func collectSubtree(node *_Ctype_struct_Node, paths, cacheEntries *[]string) {
	path := getNodePath(node)
	*paths = append(*paths, path.String())

	if node.children == nil {
		if api.Repo(path.origNames[1]) == rep1 {
			*cacheEntries = append(*cacheEntries, cacheEntry(rep1, strings.Join(path.origNames, "/"), int64(node.stat.st_size)))
		}

		return
	}
	for _, child := range unsafe.Slice(node.children, node.chld_count) {
		collectSubtree(child, paths, cacheEntries)
	}
}

// removeTestNode removes `node` from its parent in a test filesystem and updates ancestor sizes and timestamps
func removeTestNode(node *_Ctype_struct_Node) {
	prnt := node.parent
	setTestNodeSize(node, 0)

	children := unsafe.Slice(prnt.children, prnt.chld_count)
	idx := slices.Index(children, node)
	copy(children[idx:], children[idx+1:])
	prnt.chld_count--

	setTestNodeModified(prnt, nil)

	freeNodes(node)
	freeCPtr(unsafe.Pointer(node))
}

// setTestNodeSize changes the size of a file in a test filesystem and updates ancestor sizes
func setTestNodeSize(node *_Ctype_struct_Node, size int64) {
	diff := _Ctype_off_t(size) - node.stat.st_size
	for p := node; p != nil; p = p.parent {
		p.stat.st_size += diff
	}
}

// setTestNodeModified changes the timestamp of a node in a test filesystem if `modified` is not nil.
// The timestamps of directories, starting from `node`, are set to the newest timestamp among their children,
// or 0 if they have no children.
func setTestNodeModified(node *_Ctype_struct_Node, modified *time.Time) {
	if modified != nil {
		node.last_modified.tv_sec = _Ctype_time_t(modified.Unix())
	}

	for p := node; p != nil; p = p.parent {
		if p.children == nil {
			continue // file
		}
		p.last_modified.tv_sec = 0
		for _, child := range unsafe.Slice(p.children, p.chld_count) {
			p.last_modified.tv_sec = max(p.last_modified.tv_sec, child.last_modified.tv_sec)
		}
	}
}

// addTestFile adds a new file under `prnt` in a test filesystem and updates ancestor sizes and timestamps
func addTestFile(prnt *_Ctype_struct_Node, name string, size int64, modified *time.Time) {
	node := allocateNodePointer()
	node.name = toCStr(name)
	node.orig_name = toCStr(name)
	node.stat.st_mode = syscall.S_IFREG | 0644
	node.stat.st_ino = _Ctype_ino_t(uintptr(unsafe.Pointer(node)))
	node.offset = -1
	node.parent = prnt

	children := allocateNodeList(prnt.chld_count + 1)
	newSlice := unsafe.Slice(children, prnt.chld_count+1)
	copy(newSlice, unsafe.Slice(prnt.children, prnt.chld_count))
	newSlice[prnt.chld_count] = node
	slices.SortFunc(newSlice, func(a, b *_Ctype_struct_Node) int {
		return strings.Compare(toGoStr(a.name), toGoStr(b.name))
	})
	freeCPtr(unsafe.Pointer(prnt.children))
	prnt.children = children
	prnt.chld_count++

	setTestNodeSize(node, size)
	setTestNodeModified(node, modified)
}

// setLookups marks `node` and all its descendants as looked up by the kernel, or not.
// Removed nodes that the kernel has looked up stay in fi.forgotten until FORGET, the others are freed right away.
func setLookups(node *_Ctype_struct_Node, lookedUp bool) {
	node.lookups = 0
	if lookedUp {
		node.lookups = 1
	}
	for _, child := range unsafe.Slice(node.children, node.chld_count) {
		setLookups(child, lookedUp)
	}
}

// getForgottenPaths returns the paths of the nodes in fi.forgotten and checks that their offset is -2
func getForgottenPaths(t *testing.T) []string {
	t.Helper()

	paths := []string{}
	for ino, node := range fi.forgotten {
		path := getNodePath(node)
		if uintptr(ino) != uintptr(unsafe.Pointer(node)) {
			t.Errorf("Forgotten node %s stored with incorrect ino %d", path, ino)
		}
		if node.offset != -2 {
			t.Errorf("Forgotten node %s should have offset -2, received %d", path, node.offset)
		}
		paths = append(paths, path.String())
	}
	slices.Sort(paths)

	return paths
}

// assertLockReleased makes sure the lock shared with the fuse operations is not held
func assertLockReleased(t *testing.T) {
	t.Helper()

	acquired := make(chan struct{})
	go func() {
		unlockFun := rwLockState()
		unlockFun()
		close(acquired)
	}()

	select {
	case <-acquired:
	case <-time.After(5 * time.Second):
		t.Fatal("Lock was not released")
	}
}

// setupUpdateFilesystem builds the filesystem and returns the mocked storage containing the next version of the filesystem
func setupUpdateFilesystem(t *testing.T) *testStorage {
	t.Helper()

	storage := getTestStorage(t)
	mockStorageCalls(t, storage)
	buildTestFilesystem(t)
	setLookups(fi.root.cNode, true) // As if the kernel had cached every node

	return storage
}

func TestUpdateFilesystem(t *testing.T) {
	storage := setupUpdateFilesystem(t)

	// Pretend CheckHeaderExistence() has been called for these files.
	file1 := findChildNode(t, fi.root.cNode, rep1.ForPath(), "project", "bucket_1", "kansio", "file_1")
	file1.stat.st_size = 18
	file1.offset = 5
	testi := findChildNode(t, fi.root.cNode, rep1.ForPath(), "project", "bucket_3", "testi")
	testi.stat.st_size = 120
	testi.offset = 0

	// Nodes that persist through the update should keep their memory address (and therefore ino)
	persistent := map[string]*_Ctype_struct_Node{}
	for _, path := range []string{
		rep1.ForPath() + "/project/bucket_1/kansio/file_1",
		rep1.ForPath() + "/project/bucket_1/kansio",
		rep1.ForPath() + "/project/bucket_3/testi",
		rep2.ForPath() + "/old-bucket/dir_2/logs",
		rep1.ForPath() + "/project/shared_bucket(58dca8)/shared-file-2.txt",
	} {
		persistent[path] = findChildNode(t, fi.root.cNode, strings.Split(path, "/")...)
	}

	// Modify storage. The new timestamp is later than any other in the filesystem,
	// so the timestamp of the root changes as well.
	newTime := parseTime(t, "2026-01-01T00:00:00Z")
	storage.objects[rep1]["bucket_1"] = slices.DeleteFunc(storage.objects[rep1]["bucket_1"], func(meta api.Metadata) bool {
		return meta.Name == "kansio/file_2"
	})
	storage.objects[rep1]["bucket_3"] = []api.Metadata{
		{Size: 200, Name: "testi", LastModified: newTime},
		{Size: 5, Name: "new_file", LastModified: newTime},
	}
	// Renamed bucket shared#bucket should keep its name even though its twin shared_bucket is removed
	storage.buckets[rep1] = slices.DeleteFunc(storage.buckets[rep1], func(meta api.Metadata) bool {
		return strings.HasPrefix(meta.Name, "bucket_2") || meta.Name == "shared_bucket"
	})
	storage.objects[rep2]["old-bucket"] = slices.DeleteFunc(storage.objects[rep2]["old-bucket"], func(meta api.Metadata) bool {
		return strings.HasPrefix(meta.Name, "dir4/")
	})
	storage.buckets[rep2] = slices.DeleteFunc(storage.buckets[rep2], func(meta api.Metadata) bool {
		return meta.Name == "https://my-example.com"
	})

	// Make the same changes to the expected filesystem.
	// my-example.com is the newest SD Apply dataset, so removing it moves the SD-Apply timestamp backwards.
	expectedFs := getTestFuse(t)
	expectedForgotten, expectedCache := []string{}, []string{}
	for _, path := range [][]string{
		{rep1.ForPath(), "project", "bucket_1", "kansio", "file_2"},
		{rep1.ForPath(), "project", "bucket_2"},
		{rep1.ForPath(), "project", "shared_bucket"},
		{rep2.ForPath(), "old-bucket", "dir4"},
		{rep2.ForPath(), "my-example.com"},
	} {
		node := findChildNode(t, expectedFs, path...)
		collectSubtree(node, &expectedForgotten, &expectedCache)
		removeTestNode(node)
	}

	expectedFile1 := findChildNode(t, expectedFs, rep1.ForPath(), "project", "bucket_1", "kansio", "file_1")
	setTestNodeSize(expectedFile1, 18)
	expectedFile1.offset = 5

	expectedTesti := findChildNode(t, expectedFs, rep1.ForPath(), "project", "bucket_3", "testi")
	setTestNodeSize(expectedTesti, 200)
	setTestNodeModified(expectedTesti, newTime)
	expectedCache = append(expectedCache, cacheEntry(rep1, "/"+rep1.ForPath()+"/project/bucket_3/testi", 200))

	addTestFile(findChildNode(t, expectedFs, rep1.ForPath(), "project", "bucket_3"), "new_file", 5, newTime)

	UpdateFilesystem()
	assertLockReleased(t)

	if err := isValidFuse(expectedFs, fi.root.cNode, nil, ""); err != nil {
		t.Errorf("Filesystem was not updated correctly: %s", err.Error())
	}
	for path, node := range persistent {
		if newNode := searchNode(path); newNode != node {
			t.Errorf("Node %s should have kept its address %p, received %p", path, node, newNode)
		}
	}

	slices.Sort(expectedForgotten)
	if forgotten := getForgottenPaths(t); !reflect.DeepEqual(forgotten, expectedForgotten) {
		t.Errorf("Incorrect forgotten nodes\nExpected=%v\nReceived=%v", expectedForgotten, forgotten)
	}

	// Removed SD Connect files are deleted from cache, as well as the modified file.
	// SD Apply files and directories should not be touched.
	slices.Sort(expectedCache)
	slices.Sort(storage.deletedFromCache)
	if !slices.Equal(storage.deletedFromCache, expectedCache) {
		t.Errorf("api.DeleteFileFromCache() called incorrectly\nExpected=%v\nReceived=%v", expectedCache, storage.deletedFromCache)
	}
}

// Removed nodes that the kernel does not know are freed right away, since no FORGET will come for them.
// Their files are still removed from the cache.
func TestUpdateFilesystem_FreesNodesUnknownToKernel(t *testing.T) {
	storage := setupUpdateFilesystem(t)

	bucket2 := findChildNode(t, fi.root.cNode, rep1.ForPath(), "project", "bucket_2")
	setLookups(bucket2, false)
	removed, expectedCache := []string{}, []string{}
	collectSubtree(bucket2, &removed, &expectedCache)
	if len(expectedCache) == 0 {
		t.Fatal("Test needs files in bucket_2")
	}

	expectedHeaders := maps.Clone(fi.headers)
	var dropHeaders func(node *_Ctype_struct_Node)
	dropHeaders = func(node *_Ctype_struct_Node) {
		delete(expectedHeaders, node.stat.st_ino)
		for _, child := range unsafe.Slice(node.children, node.chld_count) {
			dropHeaders(child)
		}
	}
	dropHeaders(bucket2)

	storage.buckets[rep1] = slices.DeleteFunc(storage.buckets[rep1], func(meta api.Metadata) bool {
		return strings.HasPrefix(meta.Name, "bucket_2")
	})

	UpdateFilesystem()
	assertLockReleased(t)

	if searchNode(rep1.ForPath()+"/project/bucket_2") != nil {
		t.Error("bucket_2 should have been removed")
	}
	if forgotten := getForgottenPaths(t); len(forgotten) > 0 {
		t.Errorf("Nodes unknown to the kernel should have been freed, received %v", forgotten)
	}
	if !reflect.DeepEqual(fi.headers, expectedHeaders) {
		t.Errorf("Headers of the freed files should have been removed\nExpected=%v\nReceived=%v", expectedHeaders, fi.headers)
	}
	slices.Sort(expectedCache)
	slices.Sort(storage.deletedFromCache)
	if !slices.Equal(storage.deletedFromCache, expectedCache) {
		t.Errorf("api.DeleteFileFromCache() called incorrectly\nExpected=%v\nReceived=%v", expectedCache, storage.deletedFromCache)
	}
}

func TestUpdateFilesystem_NoChanges(t *testing.T) {
	storage := setupUpdateFilesystem(t)

	// Every node should keep its memory address (and therefore ino)
	paths := []string{}
	collectSubtree(fi.root.cNode, &paths, &[]string{})
	nodes := map[string]*_Ctype_struct_Node{}
	for _, path := range paths {
		nodes[path] = searchNode(path)
	}
	expectedHeaders := maps.Clone(fi.headers)

	UpdateFilesystem()
	assertLockReleased(t)

	if err := isValidFuse(getTestFuse(t), fi.root.cNode, nil, ""); err != nil {
		t.Errorf("Filesystem should not have changed: %s", err.Error())
	}
	for _, path := range paths {
		if node := searchNode(path); node != nodes[path] {
			t.Errorf("Node %s should have kept its address %p, received %p", path, nodes[path], node)
		}
	}
	if !reflect.DeepEqual(fi.headers, expectedHeaders) {
		t.Errorf("Headers should not have changed\nExpected=%v\nReceived=%v", expectedHeaders, fi.headers)
	}
	if forgotten := getForgottenPaths(t); len(forgotten) > 0 {
		t.Errorf("No nodes should have been forgotten, received %v", forgotten)
	}
	if len(storage.deletedFromCache) > 0 {
		t.Errorf("api.DeleteFileFromCache() should not have been called, received %v", storage.deletedFromCache)
	}
}

// statusError mocks an S3 error that has an HTTP status code
type statusError int

func (se statusError) Error() string {
	return fmt.Sprintf("status code %d", int(se))
}

func (se statusError) HTTPStatusCode() int {
	return int(se)
}

func TestUpdateFilesystem_APIError(t *testing.T) {
	var tests = []struct {
		testname   string
		bucketsErr map[api.Repo]error
		objectsErr map[string]error
		emptied    [][]string // directories that lose all their children in the update
	}{
		{
			// Temporary errors keep the contents from the previous update
			"OK_BUCKETS_SD_CONNECT", map[api.Repo]error{rep1: errExpected}, nil, nil,
		},
		{
			// Expired token is not a reason to remove contents either
			"OK_BUCKETS_SD_APPLY_UNAUTHORIZED", map[api.Repo]error{rep2: statusError(http.StatusUnauthorized)}, nil, nil,
		},
		{
			"OK_OBJECTS", nil,
			map[string]error{"bucket_2": errExpected, "old-bucket": statusError(http.StatusInternalServerError)}, nil,
		},
		{
			// Revoked access means the repository appears empty after the update
			"FAIL_BUCKETS_SD_CONNECT_FORBIDDEN", map[api.Repo]error{rep1: statusError(http.StatusForbidden)}, nil,
			[][]string{{rep1.ForPath()}},
		},
		{
			// SD Apply files are never deleted from cache
			"FAIL_BUCKETS_SD_APPLY_NOT_FOUND", map[api.Repo]error{rep2: statusError(http.StatusNotFound)}, nil,
			[][]string{{rep2.ForPath()}},
		},
		{
			// Revoked access or removed bucket means the bucket appears empty after the update
			"FAIL_OBJECTS", nil,
			map[string]error{"bucket_2": statusError(http.StatusForbidden), "old-bucket": statusError(http.StatusNotFound)},
			[][]string{{rep1.ForPath(), "project", "bucket_2"}, {rep2.ForPath(), "old-bucket"}},
		},
		{
			// Only the bucket with revoked access is emptied
			"FAIL_OBJECTS_MIXED", nil,
			map[string]error{"bucket_2": statusError(http.StatusForbidden), "old-bucket": errExpected},
			[][]string{{rep1.ForPath(), "project", "bucket_2"}},
		},
		{
			// Repository without any buckets appears empty after the update
			"FAIL_BUCKETS_NO_BUCKETS", map[api.Repo]error{rep2: fmt.Errorf("%w for %s", api.ErrNoBuckets, rep2)}, nil,
			[][]string{{rep2.ForPath()}},
		},
		{
			"FAIL_OBJECTS_INVALID_BUCKET_NAME", nil,
			map[string]error{"bucket_2": fmt.Errorf("failed to list objects for bucket_2: %w", api.ErrInvalidBucketName)},
			[][]string{{rep1.ForPath(), "project", "bucket_2"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			storage := setupUpdateFilesystem(t)
			if tt.bucketsErr != nil {
				storage.bucketsErr = tt.bucketsErr
			}
			if tt.objectsErr != nil {
				storage.objectsErr = tt.objectsErr
			}

			expectedFs := getTestFuse(t)
			expectedForgotten, expectedCache := []string{}, []string{}
			for _, path := range tt.emptied {
				node := findChildNode(t, expectedFs, path...)
				for _, child := range slices.Clone(unsafe.Slice(node.children, node.chld_count)) {
					collectSubtree(child, &expectedForgotten, &expectedCache)
					removeTestNode(child)
				}
			}

			UpdateFilesystem()
			assertLockReleased(t)

			if err := isValidFuse(expectedFs, fi.root.cNode, nil, ""); err != nil {
				t.Errorf("Filesystem was not updated correctly: %s", err.Error())
			}

			slices.Sort(expectedForgotten)
			if forgotten := getForgottenPaths(t); !reflect.DeepEqual(forgotten, expectedForgotten) {
				t.Errorf("Incorrect forgotten nodes\nExpected=%v\nReceived=%v", expectedForgotten, forgotten)
			}
			slices.Sort(expectedCache)
			slices.Sort(storage.deletedFromCache)
			if !slices.Equal(storage.deletedFromCache, expectedCache) {
				t.Errorf("api.DeleteFileFromCache() called incorrectly\nExpected=%v\nReceived=%v", expectedCache, storage.deletedFromCache)
			}
		})
	}
}

func TestUpdateFilesystem_Panic(t *testing.T) {
	storage := setupUpdateFilesystem(t)

	called := false
	SetPanicBridge(func() { called = true })
	t.Cleanup(func() { SetPanicBridge(nil) })

	storage.panicMsg = "Muahahahaa"
	UpdateFilesystem()
	assertLockReleased(t)

	if !called {
		t.Errorf("signalBridge() not called even though update paniced")
	}
	if err := isValidFuse(getTestFuse(t), fi.root.cNode, nil, ""); err != nil {
		t.Errorf("Filesystem should not have changed: %s", err.Error())
	}
	if forgotten := getForgottenPaths(t); len(forgotten) > 0 {
		t.Errorf("No nodes should have been forgotten, received %v", forgotten)
	}
	if len(storage.deletedFromCache) > 0 {
		t.Errorf("api.DeleteFileFromCache() should not have been called, received %v", storage.deletedFromCache)
	}
}

// forbidStorageCalls makes the test fail if storage is contacted
func forbidStorageCalls(t *testing.T) {
	t.Helper()

	origGetObjects := api.GetObjects
	origGetSegmentedObjects := api.GetSegmentedObjects
	t.Cleanup(func() {
		api.GetObjects = origGetObjects
		api.GetSegmentedObjects = origGetSegmentedObjects
	})

	api.GetObjects = func(_ api.Repo, bucket, _, _, _ string) ([]api.Metadata, error) {
		t.Errorf("api.GetObjects() should not be called, called for bucket %s", bucket)

		return nil, errExpected
	}
	api.GetSegmentedObjects = func(_ api.Repo, bucket string) ([]api.Metadata, error) {
		t.Errorf("api.GetSegmentedObjects() should not be called, called for bucket %s", bucket)

		return nil, errExpected
	}
}

// bucketReports records the calls to the function set with SetBucketsBridge()
type bucketReports struct {
	calls int
	last  []string
}

// countBucketsAdded replaces the function set with SetBucketsBridge() and returns the calls to it
func countBucketsAdded(t *testing.T) *bucketReports {
	t.Helper()

	orig := bucketsBridge
	t.Cleanup(func() { bucketsBridge = orig })

	reports := &bucketReports{}
	SetBucketsBridge(func(buckets []string) {
		reports.calls++
		reports.last = buckets
	})

	return reports
}

func TestUpdateObjects(t *testing.T) {
	storage := setupUpdateFilesystem(t)
	forbidStorageCalls(t)
	added := countBucketsAdded(t)

	bucketPath := []string{rep1.ForPath(), "project", "bucket_3"}
	testi := findChildNode(t, fi.root.cNode, append(bucketPath, "testi")...)
	bucket := findChildNode(t, fi.root.cNode, bucketPath...)

	newTime := parseTime(t, "2026-01-01T00:00:00Z")
	expectedFs := getTestFuse(t)
	expectedTesti := findChildNode(t, expectedFs, append(bucketPath, "testi")...)
	setTestNodeSize(expectedTesti, 200)
	setTestNodeModified(expectedTesti, newTime)
	addTestFile(findChildNode(t, expectedFs, bucketPath...), "new_file", 5, newTime)
	expectedNewFile := findChildNode(t, expectedFs, append(bucketPath, "new_file")...)
	freeCPtr(unsafe.Pointer(expectedNewFile.orig_name))
	expectedNewFile.orig_name = toCStr("new_file.c4gh")

	// Overwrite an existing file and add a new one
	objects := []api.Metadata{
		{Name: "testi", Size: 200, LastModified: newTime},
		{Name: "new_file.c4gh", Size: 5, LastModified: newTime},
	}
	addObjects("bucket_3", objects)
	assertLockReleased(t)

	if err := isValidFuse(expectedFs, fi.root.cNode, nil, ""); err != nil {
		t.Errorf("Filesystem was not updated correctly: %s", err.Error())
	}
	if node := searchNode(rep1.ForPath() + "/project/bucket_3/testi"); node != testi {
		t.Errorf("Existing file should have kept its address %p, received %p", testi, node)
	}
	if node := searchNode(rep1.ForPath() + "/project/bucket_3"); node != bucket {
		t.Errorf("Bucket should have kept its address %p, received %p", bucket, node)
	}
	if len(fi.forgotten) > 0 {
		t.Errorf("No nodes should have been forgotten, received %v", getForgottenPaths(t))
	}

	if added.calls != 0 {
		t.Errorf("Handler for added buckets should not have been called, called %d times", added.calls)
	}

	// The overwritten file has to be removed from the cache
	expectedCache := []string{cacheEntry(rep1, "/"+rep1.ForPath()+"/project/bucket_3/testi", 200)}
	if !slices.Equal(storage.deletedFromCache, expectedCache) {
		t.Errorf("api.DeleteFileFromCache() called incorrectly\nExpected=%v\nReceived=%v", expectedCache, storage.deletedFromCache)
	}
}

// recordNotifications replaces the function that sends notifications to the kernel, and returns the paths of the sent notifications
func recordNotifications(t *testing.T) *[]string {
	t.Helper()

	orig := notifyKernel
	t.Cleanup(func() { notifyKernel = orig })

	paths := []string{}
	notifyKernel = func(note kernelNote) syscall.Errno {
		paths = append(paths, note.path)

		return 0
	}

	return &paths
}

// Only nodes the kernel knows are notified, but changed files are removed from the cache whether the kernel knows them or not
func TestUpdateObjects_NotifiesKnownNodes(t *testing.T) {
	storage := setupUpdateFilesystem(t)
	forbidStorageCalls(t)
	sent := recordNotifications(t)

	bucketPath := rep1.ForPath() + "/project/bucket_3"
	findChildNode(t, fi.root.cNode, strings.Split(bucketPath+"/testi", "/")...).lookups = 0

	// The new file changes the entries of the bucket
	newTime := parseTime(t, "2026-01-01T00:00:00Z")
	addObjects("bucket_3", []api.Metadata{
		{Name: "testi", Size: 200, LastModified: newTime},
		{Name: "new_file", Size: 5, LastModified: newTime},
	})
	assertLockReleased(t)

	if expected := []string{bucketPath}; !slices.Equal(*sent, expected) {
		t.Errorf("Incorrect notifications\nExpected=%v\nReceived=%v", expected, *sent)
	}
	expectedCache := []string{cacheEntry(rep1, "/"+bucketPath+"/testi", 200)}
	if !slices.Equal(storage.deletedFromCache, expectedCache) {
		t.Errorf("api.DeleteFileFromCache() called incorrectly\nExpected=%v\nReceived=%v", expectedCache, storage.deletedFromCache)
	}
}

func TestUpdateObjects_SameSecondOverwrite(t *testing.T) {
	bucketPath := rep1.ForPath() + "/project/bucket_3"
	var tests = []struct {
		testname         string
		sizeDiff         int64
		oldETag, newETag string
		changed          bool
	}{
		{"OK_ETAG_CHANGED", 0, `"old"`, `"new"`, true},
		{"OK_SIZE_CHANGED_NO_ETAG", 10, "", "", true},
		{"OK_SIZE_CHANGED_SAME_ETAG", 10, `"manifest"`, `"manifest"`, true},
		{"OK_UNCHANGED", 0, `"same"`, `"same"`, false},
		{"OK_UNCHANGED_NO_ETAG", 0, "", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			storage := setupUpdateFilesystem(t)
			forbidStorageCalls(t)
			sent := recordNotifications(t)

			testiGo := fi.root.children[rep1.ForPath()].children["project"].children["bucket_3"].children["testi"]
			testi := testiGo.cNode
			modified := time.Unix(int64(testi.last_modified.tv_sec), 0)
			newSize := testiGo.meta.Size + tt.sizeDiff
			testiGo.meta.ETag = tt.oldETag

			// Pretend CheckHeaderExistence() has been called, so the node has the decrypted size
			testi.stat.st_size = 100
			testi.offset = 5

			addObjects("bucket_3", []api.Metadata{{Name: "testi", Size: newSize, LastModified: &modified, ETag: tt.newETag}})
			assertLockReleased(t)

			if !tt.changed {
				if testi.stat.st_size != 100 || testi.offset != 5 {
					t.Errorf("Unchanged file should keep its decrypted size and offset, received size=%d, offset=%d", testi.stat.st_size, testi.offset)
				}
				if len(*sent) > 0 || len(storage.deletedFromCache) > 0 {
					t.Errorf("Unchanged file should not cause notifications or cache removals, received %v and %v", *sent, storage.deletedFromCache)
				}

				return
			}

			if testi.stat.st_size != _Ctype_off_t(newSize) || testi.offset != -1 {
				t.Errorf("File should have size %d and offset -1, received size=%d, offset=%d", newSize, testi.stat.st_size, testi.offset)
			}
			if testiGo.modified {
				t.Error("Flag for modified file should have been cleared")
			}
			if expected := []string{bucketPath + "/testi"}; !slices.Equal(*sent, expected) {
				t.Errorf("Incorrect notifications\nExpected=%v\nReceived=%v", expected, *sent)
			}
			expectedCache := []string{cacheEntry(rep1, "/"+bucketPath+"/testi", newSize)}
			if !slices.Equal(storage.deletedFromCache, expectedCache) {
				t.Errorf("api.DeleteFileFromCache() called incorrectly\nExpected=%v\nReceived=%v", expectedCache, storage.deletedFromCache)
			}
		})
	}
}

// The project is notified of a new bucket only if the kernel knows the project
func TestUpdateObjects_NewBucket_Notifications(t *testing.T) {
	projectPath := rep1.ForPath() + "/project"
	var tests = []struct {
		testname string
		lookedUp bool
		expected []string
	}{
		{"OK_KNOWN", true, []string{projectPath}},
		{"OK_UNKNOWN", false, []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			setupUpdateFilesystem(t)
			forbidStorageCalls(t)
			countBucketsAdded(t)
			sent := recordNotifications(t)
			setLookups(fi.root.cNode, tt.lookedUp)

			newTime := parseTime(t, "2026-01-01T00:00:00Z")
			addObjects("aaa-bucket", []api.Metadata{{Name: "file.c4gh", Size: 7, LastModified: newTime}})
			assertLockReleased(t)

			if !slices.Equal(*sent, tt.expected) {
				t.Errorf("Incorrect notifications\nExpected=%v\nReceived=%v", tt.expected, *sent)
			}
		})
	}
}

func TestKnownToKernel(t *testing.T) {
	setupUpdateFilesystem(t)
	setLookups(fi.root.cNode, false)

	if !knownToKernel(fi.root.cNode) {
		t.Error("Root should always be known to the kernel")
	}
	bucket := findChildNode(t, fi.root.cNode, rep1.ForPath(), "project", "bucket_3")
	if knownToKernel(bucket) {
		t.Error("Node that has not been looked up should not be known to the kernel")
	}
	bucket.lookups = 1
	if !knownToKernel(bucket) {
		t.Error("Node that has been looked up should be known to the kernel")
	}
}

func TestUpdateFilesystem_Notifications(t *testing.T) {
	storage := setupUpdateFilesystem(t)
	sent := recordNotifications(t)

	// testi is replaced by a file with the same timestamp. The kernel has only seen testi in the listing of the bucket.
	bucketPath := rep1.ForPath() + "/project/bucket_3"
	findChildNode(t, fi.root.cNode, strings.Split(bucketPath+"/testi", "/")...).lookups = 0
	storage.objects[rep1]["bucket_3"] = []api.Metadata{{Size: 151, Name: "renamed", LastModified: parseTime(t, "2000-02-22T05:33:05Z")}}

	// file_1 is overwritten with a newer version, which changes the timestamps of all its parents
	newTime := parseTime(t, "2026-01-01T00:00:00Z")
	for i, meta := range storage.objects[rep1]["bucket_1"] {
		if meta.Name == "kansio/file_1" {
			storage.objects[rep1]["bucket_1"][i] = api.Metadata{Size: meta.Size + 1, Name: meta.Name, LastModified: newTime}
		}
	}

	UpdateFilesystem()
	assertLockReleased(t)

	expected := []string{bucketPath, rep1.ForPath() + "/project/bucket_1/kansio/file_1"}
	slices.Sort(expected)
	slices.Sort(*sent)
	if !slices.Equal(*sent, expected) {
		t.Errorf("Incorrect notifications\nExpected=%v\nReceived=%v", expected, *sent)
	}
}

func TestSendNotifications(t *testing.T) {
	orig := notifyKernel
	t.Cleanup(func() { notifyKernel = orig })
	errnos := map[string]syscall.Errno{"ok": 0, "forgotten": syscall.ENOENT, "failed": syscall.EIO}
	notifyKernel = func(note kernelNote) syscall.Errno {
		return errnos[note.path]
	}

	warnings := []string{}
	logs.SetSignal(func(level string, msg []string) {
		if level == logrus.WarnLevel.String() {
			warnings = append(warnings, strings.Join(msg, " "))
		}
	})
	t.Cleanup(func() { logs.SetSignal(func(string, []string) {}) })

	sendNotifications([]kernelNote{{path: "ok"}, {path: "forgotten"}, {path: "failed", delete: true}})

	// A node the kernel has forgotten has nothing to update, so it is not a reason to warn
	expected := []string{"Kernel was not able to delete node failed: " + syscall.EIO.Error()}
	if !slices.Equal(warnings, expected) {
		t.Errorf("Incorrect warnings\nExpected=%v\nReceived=%v", expected, warnings)
	}
}

// Objects can also be added to buckets shared from other projects
func TestUpdateObjects_SharedBucket(t *testing.T) {
	setupUpdateFilesystem(t)
	forbidStorageCalls(t)
	added := countBucketsAdded(t)

	bucketPath := []string{rep1.ForPath(), "project", "shared_bucket"}
	bucket := findChildNode(t, fi.root.cNode, bucketPath...)

	newTime := parseTime(t, "2026-01-01T00:00:00Z")
	expectedFs := getTestFuse(t)
	addTestFile(findChildNode(t, expectedFs, bucketPath...), "new_file", 5, newTime)

	addObjects("shared_bucket", []api.Metadata{{Name: "new_file", Size: 5, LastModified: newTime}})
	assertLockReleased(t)

	if err := isValidFuse(expectedFs, fi.root.cNode, nil, ""); err != nil {
		t.Errorf("Filesystem was not updated correctly: %s", err.Error())
	}
	if node := searchNode(rep1.ForPath() + "/project/shared_bucket"); node != bucket {
		t.Errorf("Bucket should have kept its address %p, received %p", bucket, node)
	}
	if added.calls != 0 {
		t.Errorf("Handler for added buckets should not have been called, called %d times", added.calls)
	}
}

func TestUpdateObjects_NewDirectories(t *testing.T) {
	setupUpdateFilesystem(t)
	forbidStorageCalls(t)

	newTime := parseTime(t, "2026-01-01T00:00:00Z")
	oldSizes := map[string]_Ctype_off_t{}
	for _, path := range []string{"", rep1.ForPath(), rep1.ForPath() + "/project", rep1.ForPath() + "/project/bucket_3"} {
		oldSizes[path] = searchNode(path).stat.st_size
	}

	objects := []api.Metadata{
		{Name: "uusi/kansio/file.c4gh", Size: 7, LastModified: newTime},
		{Name: "uusi/other.c4gh", Size: 3, LastModified: newTime},
	}
	addObjects("bucket_3", objects)

	file := searchNode(rep1.ForPath() + "/project/bucket_3/uusi/kansio/file")
	if file == nil {
		t.Fatal("New file in new directories was not added")
	}
	if file.stat.st_size != 7 || file.last_modified.tv_sec != _Ctype_time_t(newTime.Unix()) {
		t.Errorf("New file has incorrect size %d or timestamp %d", file.stat.st_size, file.last_modified.tv_sec)
	}
	if searchNode(rep1.ForPath()+"/project/bucket_3/uusi/other") == nil {
		t.Error("New file in new directory was not added")
	}

	// Sizes and timestamps of all ancestors, including those above the bucket, should be updated
	for path, oldSize := range oldSizes {
		node := searchNode(path)
		if node.stat.st_size != oldSize+10 {
			t.Errorf("Size of %q not updated. Expected=%d, received=%d", path, oldSize+10, node.stat.st_size)
		}
		if node.last_modified.tv_sec != _Ctype_time_t(newTime.Unix()) {
			t.Errorf("Timestamp of %q not updated. Expected=%d, received=%d", path, newTime.Unix(), node.last_modified.tv_sec)
		}
	}
	for _, path := range []string{"/uusi", "/uusi/kansio"} {
		dir := searchNode(rep1.ForPath() + "/project/bucket_3" + path)
		if dir == nil || dir.parent == nil || dir.stat.st_mode&syscall.S_IFDIR == 0 {
			t.Errorf("Directory %s not created correctly", path)
		}
	}
}

func TestUpdateObjects_NoChanges(t *testing.T) {
	var tests = []struct {
		testname string
		buckets  []string // Default is an existing and a new bucket
		objects  []string
		setup    func(t *testing.T)
	}{
		{
			// SD Connect is not part of the filesystem
			"OK_NO_PROJECT", nil, nil, func(t *testing.T) {
				t.Helper()
				origGetProjectName := api.GetProjectName
				api.GetProjectName = func() string { return "another-project" }
				t.Cleanup(func() { api.GetProjectName = origGetProjectName })
			},
		},
		{
			"OK_NO_VALID_OBJECTS", nil, []string{"dir/", ""}, func(*testing.T) {},
		},
	}

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			setupUpdateFilesystem(t)
			forbidStorageCalls(t)
			tt.setup(t)

			objects := tt.objects
			if objects == nil {
				objects = []string{"new_file"}
			}

			buckets := tt.buckets
			if buckets == nil {
				buckets = []string{"bucket_3", "bucket_4"}
			}
			for _, bucket := range buckets {
				updateObjects(bucket, objects)
			}
			assertLockReleased(t)

			if err := isValidFuse(getTestFuse(t), fi.root.cNode, nil, ""); err != nil {
				t.Errorf("Filesystem should not have changed: %s", err.Error())
			}
		})
	}
}

func TestUpdateObjects_NewBucket(t *testing.T) {
	setupUpdateFilesystem(t)
	forbidStorageCalls(t)

	projectPath := rep1.ForPath() + "/project"
	project := searchNode(projectPath)
	oldChildCount := project.chld_count
	oldNlink := project.stat.st_nlink

	// Existing buckets should not be touched
	existing := map[string]*_Ctype_struct_Node{}
	for _, name := range GetNodeChildren(projectPath) {
		existing[name] = searchNode(projectPath + "/" + name)
	}

	oldSizes := map[string]_Ctype_off_t{}
	for _, path := range []string{"", rep1.ForPath(), projectPath} {
		oldSizes[path] = searchNode(path).stat.st_size
	}

	// Name sorts before the existing buckets, so the children of the project have to be sorted again
	newTime := parseTime(t, "2026-01-01T00:00:00Z")
	added := addObjects("aaa-bucket", []api.Metadata{
		{Name: "dir/file.c4gh", Size: 7, LastModified: newTime},
		{Name: "top.c4gh", Size: 3, LastModified: newTime},
	})
	assertLockReleased(t)

	if !added {
		t.Error("addObjects() should have reported that the bucket was added")
	}

	bucket := searchNode(projectPath + "/aaa-bucket")
	if bucket == nil {
		t.Fatal("New bucket was not added")
	}
	if bucket.parent != project || bucket.stat.st_mode&syscall.S_IFDIR == 0 || bucket.stat.st_size != 10 {
		t.Errorf("New bucket not created correctly: parent=%p, mode=%o, size=%d", bucket.parent, bucket.stat.st_mode, bucket.stat.st_size)
	}
	if uintptr(bucket.stat.st_ino) != uintptr(unsafe.Pointer(bucket)) {
		t.Errorf("New bucket has incorrect ino %d", bucket.stat.st_ino)
	}
	for path, size := range map[string]int64{"dir/file": 7, "top": 3} {
		node := searchNode(projectPath + "/aaa-bucket/" + path)
		if node == nil {
			t.Errorf("Object %s was not added", path)
		} else if node.stat.st_size != _Ctype_off_t(size) || node.last_modified.tv_sec != _Ctype_time_t(newTime.Unix()) {
			t.Errorf("Object %s has incorrect size %d or timestamp %d", path, node.stat.st_size, node.last_modified.tv_sec)
		}
	}

	if project.chld_count != oldChildCount+1 || project.stat.st_nlink != oldNlink+1 {
		t.Errorf("Project should have one more child. Children %d -> %d, nlink %d -> %d",
			oldChildCount, project.chld_count, oldNlink, project.stat.st_nlink)
	}
	for name, node := range existing {
		if found := searchNode(projectPath + "/" + name); found != node {
			t.Errorf("Existing bucket %s should have kept its address %p, received %p", name, node, found)
		}
	}
	for path, oldSize := range oldSizes {
		node := searchNode(path)
		if node.stat.st_size != oldSize+10 {
			t.Errorf("Size of %q not updated. Expected=%d, received=%d", path, oldSize+10, node.stat.st_size)
		}
		if node.last_modified.tv_sec != _Ctype_time_t(newTime.Unix()) {
			t.Errorf("Timestamp of %q not updated. Expected=%d, received=%d", path, newTime.Unix(), node.last_modified.tv_sec)
		}
	}

	// Adding more objects to the new bucket should not add it again
	added = addObjects("aaa-bucket", []api.Metadata{{Name: "another.c4gh", Size: 1, LastModified: newTime}})
	if added || project.chld_count != oldChildCount+1 {
		t.Errorf("Bucket should only be added once. Reported added=%t, project has %d children", added, project.chld_count)
	}
	if searchNode(projectPath+"/aaa-bucket/another") == nil {
		t.Error("Object was not added to the new bucket")
	}
}

func TestUpdateObjects_NewBucket_FullUpdate(t *testing.T) {
	var tests = []struct {
		testname  string
		inStorage bool
	}{
		// Next full update should reuse the nodes created by addObjects()
		{"OK_KEPT", true},
		// e.g. bucket was deleted after the export
		{"OK_REMOVED", false},
	}

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			storage := setupUpdateFilesystem(t)
			countBucketsAdded(t)

			newTime := parseTime(t, "2026-01-01T00:00:00Z")
			addObjects("aaa-bucket", []api.Metadata{{Name: "dir/file.c4gh", Size: 7, LastModified: newTime}})

			bucketPath := rep1.ForPath() + "/project/aaa-bucket"
			bucket := searchNode(bucketPath)
			file := searchNode(bucketPath + "/dir/file")
			if bucket == nil || file == nil {
				t.Fatal("New bucket was not added")
			}

			// The kernel has looked up the directories but not the file
			bucket.lookups = 1
			searchNode(bucketPath + "/dir").lookups = 1

			if tt.inStorage {
				storage.buckets[rep1] = append(storage.buckets[rep1], api.Metadata{Name: "aaa-bucket"})
				storage.objects[rep1]["aaa-bucket"] = []api.Metadata{{Name: "dir/file.c4gh", Size: 7, LastModified: newTime}}
			}

			UpdateFilesystem()
			assertLockReleased(t)

			if !tt.inStorage {
				if searchNode(bucketPath) != nil {
					t.Error("Bucket should have been removed")
				}
				// The file is freed right away since the kernel does not know it
				expected := []string{bucketPath, bucketPath + "/dir"}
				if forgotten := getForgottenPaths(t); !slices.Equal(forgotten, expected) {
					t.Errorf("Incorrect forgotten nodes\nExpected=%v\nReceived=%v", expected, forgotten)
				}
				expectedCache := []string{cacheEntry(rep1, "/"+bucketPath+"/dir/file.c4gh", 7)}
				if !slices.Equal(storage.deletedFromCache, expectedCache) {
					t.Errorf("api.DeleteFileFromCache() called incorrectly\nExpected=%v\nReceived=%v", expectedCache, storage.deletedFromCache)
				}

				return
			}

			if node := searchNode(bucketPath); node != bucket {
				t.Errorf("Bucket should have kept its address %p, received %p", bucket, node)
			}
			if node := searchNode(bucketPath + "/dir/file"); node != file {
				t.Errorf("File should have kept its address %p, received %p", file, node)
			}
			if len(fi.forgotten) > 0 {
				t.Errorf("No nodes should have been forgotten, received %v", getForgottenPaths(t))
			}
			// Timestamp matched storage, so the file is not considered modified
			if len(storage.deletedFromCache) > 0 {
				t.Errorf("api.DeleteFileFromCache() should not have been called, received %v", storage.deletedFromCache)
			}
		})
	}
}

// mockListenForUpdates replaces notify.Listen(). The returned slice records the order in which
// listeners were started ("listen N") and stopped ("stop N").
func mockListenForUpdates(t *testing.T, err error) (*[]string, *func(notify.Request)) {
	t.Helper()

	origListen := notify.Listen
	t.Cleanup(func() {
		stopMountedWork(t)
		notify.Listen = origListen
	})

	var mu sync.Mutex
	events := []string{}
	var handle func(notify.Request)
	count := 0
	notify.Listen = func(h func(notify.Request)) (func(), error) {
		if err != nil {
			return nil, err
		}
		count++
		n := count
		events = append(events, "listen "+strconv.Itoa(n))
		handle = h

		return func() {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, "stop "+strconv.Itoa(n))
		}, nil
	}

	return &events, &handle
}

// mockUpdateObjects replaces updateObjects() and returns the requests it received as "bucket/object"
func mockUpdateObjects(t *testing.T) *[]string {
	t.Helper()

	origUpdateObjects := updateObjects
	t.Cleanup(func() { updateObjects = origUpdateObjects })

	var updated []string
	updateObjects = func(bucket string, objects []string) {
		updated = append(updated, bucket+"/"+objects[0])
	}

	return &updated
}

func TestStartExportListener(t *testing.T) {
	events, handle := mockListenForUpdates(t, nil)
	updated := mockUpdateObjects(t)

	if err := startExportListener(); err != nil {
		t.Fatalf("Function returned unexpected error: %s", err.Error())
	}

	// Requests without a bucket or objects are ignored
	(*handle)(notify.Request{})
	(*handle)(notify.Request{Bucket: "bucket"})
	(*handle)(notify.Request{Objects: []string{"file"}})
	if len(*updated) != 0 {
		t.Errorf("Invalid requests should have been ignored, received updates=%q", *updated)
	}

	// Valid requests are passed to updateObjects()
	(*handle)(notify.Request{Bucket: "bucket", Objects: []string{"file"}})
	if !slices.Equal(*updated, []string{"bucket/file"}) {
		t.Errorf("Request should have been passed to updateObjects(), received updates=%q", *updated)
	}

	// Unmounting stops the listener, and requests that still arrive are ignored
	StopMountedWork()
	StopMountedWork() // Should be safe to call multiple times
	(*handle)(notify.Request{Bucket: "bucket", Objects: []string{"late"}})
	if !slices.Equal(*updated, []string{"bucket/file"}) {
		t.Errorf("Request after unmount should have been ignored, received updates=%q", *updated)
	}

	// Listener started after unmount is stopped immediately
	if err := startExportListener(); err != nil {
		t.Fatalf("Function returned unexpected error: %s", err.Error())
	}

	expected := []string{"listen 1", "stop 1", "listen 2", "stop 2"}
	if !slices.Equal(*events, expected) {
		t.Errorf("Incorrect order of events. Expected=%q, received=%q", expected, *events)
	}
}

func TestStartExportListener_Error(t *testing.T) {
	mockListenForUpdates(t, errExpected)

	if err := startExportListener(); !errors.Is(err, errExpected) {
		t.Errorf("Incorrect error. Expected=%v, received=%v", errExpected, err)
	}
}

// StopMountedWork() must not return while a request is being handled, since the lock and the session are destroyed after it
func TestStopMountedWork_WaitsForRequest(t *testing.T) {
	_, handle := mockListenForUpdates(t, nil)

	origUpdateObjects := updateObjects
	t.Cleanup(func() { updateObjects = origUpdateObjects })
	started, release := make(chan struct{}), make(chan struct{})
	updateObjects = func(string, []string) {
		close(started)
		<-release
	}

	if err := startExportListener(); err != nil {
		t.Fatalf("Function returned unexpected error: %s", err.Error())
	}
	go (*handle)(notify.Request{Bucket: "bucket", Objects: []string{"file"}})
	<-started

	stopped := make(chan struct{})
	go func() {
		StopMountedWork()
		close(stopped)
	}()

	select {
	case <-stopped:
		t.Fatal("StopMountedWork() returned while a request was being handled")
	case <-time.After(100 * time.Millisecond):
	}

	close(release)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("StopMountedWork() did not return after the request was handled")
	}
}

func TestUpdateFilesystem_Unmounted(t *testing.T) {
	setupUpdateFilesystem(t)
	forbidStorageCalls(t)
	stopMountedWork(t)

	UpdateFilesystem()

	if err := isValidFuse(getTestFuse(t), fi.root.cNode, nil, ""); err != nil {
		t.Errorf("Filesystem should not have changed: %s", err.Error())
	}
}

func TestHandleUpdateSignals_Unmounted(t *testing.T) {
	stopMountedWork(t)

	var updates atomic.Int32
	s := make(chan os.Signal, 1)
	s <- syscall.SIGUSR2 // s is not closed, so only the unmount can make the function return

	done := make(chan struct{})
	go func() {
		handleUpdateSignals(s, nil, func() { updates.Add(1) })
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Function did not return after unmount")
	}
	if updates.Load() != 0 {
		t.Errorf("No updates should happen after unmount, received %d", updates.Load())
	}
}

func TestGetExportedObjects(t *testing.T) {
	newTime := parseTime(t, "2026-01-01T00:00:00Z")
	listing := []api.Metadata{
		{Name: "a.c4gh", Size: 1, LastModified: newTime},
		{Name: "dir/b.c4gh", Size: 2, LastModified: newTime},
		{Name: "dir/c.c4gh", Size: 3, LastModified: newTime},
		{Name: "z.c4gh", Size: 4, LastModified: newTime},
	}

	var tests = []struct {
		testname   string
		objects    []string
		listErr    error
		expected   []string
		expectList bool
	}{
		{
			"OK", []string{"z.c4gh", "dir/b.c4gh", "a.c4gh"}, nil, []string{"z.c4gh", "dir/b.c4gh", "a.c4gh"}, true,
		},
		{
			// e.g. object was deleted right after the export
			"OK_NOT_LISTED", []string{"dir/c.c4gh", "missing.c4gh"}, nil, []string{"dir/c.c4gh"}, true,
		},
		{
			"OK_NO_VALID_OBJECTS", []string{"dir/", ""}, nil, nil, false,
		},
		{
			"FAIL_LIST", []string{"a.c4gh"}, errExpected, nil, true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			setupUpdateFilesystem(t)

			origGetObjects := api.GetObjects
			t.Cleanup(func() { api.GetObjects = origGetObjects })
			listed := false
			api.GetObjects = func(rep api.Repo, bucket, path, _, _ string) ([]api.Metadata, error) {
				listed = true
				expectedPath := "/" + rep1.ForPath() + "/project/bucket_3"
				if rep != api.SDConnect || bucket != "bucket_3" || path != expectedPath {
					t.Errorf("api.GetObjects() called with rep=%s, bucket=%s, path=%s", rep, bucket, path)
				}
				assertLockReleased(t) // Listing must not block the filesystem

				return listing, tt.listErr
			}

			meta, err := getExportedObjects("bucket_3", tt.objects)
			assertLockReleased(t)

			if listed != tt.expectList {
				t.Errorf("api.GetObjects() called=%t, expected=%t", listed, tt.expectList)
			}
			if !errors.Is(err, tt.listErr) {
				t.Fatalf("Incorrect error. Expected=%v, received=%v", tt.listErr, err)
			}
			names := []string{}
			for i := range meta {
				names = append(names, meta[i].Name)
			}
			if len(names) != len(tt.expected) || (len(names) > 0 && !slices.Equal(names, tt.expected)) {
				t.Errorf("Incorrect objects. Expected=%q, received=%q", tt.expected, names)
			}
		})
	}
}

// Objects are listed from S3 and added with the metadata from the listing
func TestUpdateObjects_FromListing(t *testing.T) {
	setupUpdateFilesystem(t)
	added := countBucketsAdded(t)

	newTime := parseTime(t, "2026-01-01T00:00:00Z")
	origGetObjects := api.GetObjects
	t.Cleanup(func() { api.GetObjects = origGetObjects })
	api.GetObjects = func(api.Repo, string, string, string, string) ([]api.Metadata, error) {
		return []api.Metadata{{Name: "dir/file.c4gh", Size: 7, LastModified: newTime}}, nil
	}

	updateObjects("aaa-bucket", []string{"dir/file.c4gh"})
	assertLockReleased(t)

	file := searchNode(rep1.ForPath() + "/project/aaa-bucket/dir/file")
	if file == nil {
		t.Fatal("Listed object was not added")
	}
	if file.stat.st_size != 7 || file.last_modified.tv_sec != _Ctype_time_t(newTime.Unix()) {
		t.Errorf("Object has incorrect size %d or timestamp %d", file.stat.st_size, file.last_modified.tv_sec)
	}
	if added.calls != 1 {
		t.Errorf("Handler for added buckets should have been called once, called %d times", added.calls)
	}
	if !slices.Contains(added.last, "aaa-bucket") {
		t.Errorf("Reported buckets %q do not contain the new bucket", added.last)
	}
}

// Full updates report the buckets to the GUI, but only while updates are allowed, since the lock
// that reading the buckets needs is destroyed after unmount
func TestUpdateFilesystem_ReportsBuckets(t *testing.T) {
	setupUpdateFilesystem(t)
	reports := countBucketsAdded(t)

	UpdateFilesystem()
	assertLockReleased(t)

	expected := GetNodeChildren(rep1.ForPath() + "/project")
	if len(expected) == 0 {
		t.Fatal("Test filesystem should have SD Connect buckets")
	}
	if reports.calls != 1 {
		t.Fatalf("Buckets should have been reported once, reported %d times", reports.calls)
	}
	if !slices.Equal(reports.last, expected) {
		t.Errorf("Incorrect buckets reported\nExpected=%q\nReceived=%q", expected, reports.last)
	}

	ReportBuckets()
	if reports.calls != 2 {
		t.Errorf("ReportBuckets() should have reported the buckets, total reports %d", reports.calls)
	}

	stopMountedWork(t)
	UpdateFilesystem()
	ReportBuckets()
	if reports.calls != 2 {
		t.Errorf("Buckets should not be reported after unmount, total reports %d", reports.calls)
	}
}

func TestUpdateObjects_ListError(t *testing.T) {
	setupUpdateFilesystem(t)
	added := countBucketsAdded(t)

	origGetObjects := api.GetObjects
	t.Cleanup(func() { api.GetObjects = origGetObjects })
	api.GetObjects = func(api.Repo, string, string, string, string) ([]api.Metadata, error) {
		return nil, errExpected
	}

	updateObjects("aaa-bucket", []string{"file.c4gh"})
	assertLockReleased(t)

	if err := isValidFuse(getTestFuse(t), fi.root.cNode, nil, ""); err != nil {
		t.Errorf("Filesystem should not have changed: %s", err.Error())
	}
	if added.calls != 0 {
		t.Errorf("Handler for added buckets should not have been called, called %d times", added.calls)
	}
}

func TestCommonPrefix(t *testing.T) {
	var tests = []struct {
		names    []string
		expected string
	}{
		{[]string{"dir/a.c4gh"}, "dir/a.c4gh"},
		{[]string{"dir/a.c4gh", "dir/b.c4gh"}, "dir/"},
		{[]string{"dir/sub/a.c4gh", "dir/b.c4gh", "dir/sub/c.c4gh"}, "dir/"},
		{[]string{"a.c4gh", "b.c4gh"}, ""},
		{[]string{"dir/a", "dir"}, "dir"},
	}

	for _, tt := range tests {
		if prefix := commonPrefix(tt.names); prefix != tt.expected {
			t.Errorf("commonPrefix(%q) returned %q, expected %q", tt.names, prefix, tt.expected)
		}
	}
}
