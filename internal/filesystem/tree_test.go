package filesystem

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"sda-filesystem/internal/api"
)

// testStorage mocks the contents of S3 storage. Modify the fields
// in order to change what the mocked api functions return.
type testStorage struct {
	buckets          map[api.Repo][]api.Metadata
	objects          map[api.Repo]map[string][]api.Metadata
	segments         map[api.Repo]map[string][]api.Metadata
	bucketsErr       map[api.Repo]error
	objectsErr       map[string]error
	panicMsg         string
	deletedFromCache []string // calls to api.DeleteFileFromCache()
}

func parseTime(t *testing.T, value string) *time.Time {
	t.Helper()

	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatalf("Failed to parse time %s: %s", value, err.Error())
	}

	return &parsed
}

// getTestStorage returns storage from which buildGoTree() creates the filesystem
func getTestStorage(t *testing.T) *testStorage {
	t.Helper()

	return &testStorage{
		buckets: map[api.Repo][]api.Metadata{
			rep1: {
				{Name: "bucket_1_segments"},
				{Name: "bucket_1"},
				{Name: "bucket_2_segments"},
				{Name: "bucket_2"},
				{Name: "bucket_3"},
				{Name: "shared#bucket", Owner: "sharing-project-1"},
				{Name: "shared_bucket", Owner: "sharing-project-2"},
			},
			rep2: {
				{Name: "https://my-example.com", Owner: "muumi"},
				{Name: "bad-bucket"},
				{Name: "bad-bucket_segments"},
				{Name: "old-bucket"},
				{Name: "old-bucket_segments"},
			},
			"Substandard-Repo": nil,
		},
		objects: map[api.Repo]map[string][]api.Metadata{
			rep1: {
				"bucket_1": {
					{Size: 10, Name: "kansio/file@3", LastModified: parseTime(t, "2020-12-30T10:00:00Z")},
					{Size: 10, Name: "kansio/file_3", LastModified: parseTime(t, "2010-01-24T18:34:05Z")},
					{Size: 45, Name: "kansio/file_2", LastModified: parseTime(t, "2016-11-02T15:04:05Z")},
					{Size: 23, Name: "kansio/file_1", LastModified: parseTime(t, "2006-01-02T15:04:05Z")},
					{Size: 0, Name: "dir+/another_file", LastModified: parseTime(t, "2006-01-02T15:04:05Z")},
				},
				"bucket_2": {
					{Size: 62, Name: "?folder/test", LastModified: parseTime(t, "2000-02-22T05:33:05Z")},
					{Size: 3, Name: "?folder/file_1", LastModified: parseTime(t, "2011-01-02T10:45:55Z")},
				},
				"bucket_3": {
					{Size: 151, Name: "testi", LastModified: parseTime(t, "2000-02-22T05:33:05Z")},
				},
				"shared_bucket": {
					{Size: 42, Name: "shared-file.txt", LastModified: parseTime(t, "1999-09-12T06:30:00Z")},
				},
				"shared#bucket": {
					{Size: 0, Name: "shared-file-2.txt", LastModified: parseTime(t, "2000-01-15T19:00:00Z")},
				},
			},
			rep2: {
				"https://my-example.com": {
					{
						Size: 5, Name: "tiedosto", LastModified: parseTime(t, "2025-07-31T23:00:05Z"),
						ID: "e72b6f25-62df-4a03-bf07-1f0b35a9684e",
					},
				},
				"old-bucket": {
					{Size: 0, Name: "dir+2/dir3.2.1/file.c4gh", LastModified: parseTime(t, "2020-02-13T12:00:00Z")},
					{Size: 1, Name: "dir+2/dir3.2.1/file/h%e%ll+o", LastModified: parseTime(t, "2020-02-13T12:00:00Z")},
					{Size: 1, Name: "dir5/", LastModified: parseTime(t, "2020-02-13T12:00:00Z")},
					{Size: 6, Name: "dir+2/dir3.2.1", LastModified: parseTime(t, "2020-02-13T12:00:00Z")},
					{Size: 0, Name: "dir+2/logs", LastModified: parseTime(t, "2020-02-13T12:00:00Z")},
					{Size: 0, Name: "dir4/another_file", LastModified: parseTime(t, "2020-02-13T12:00:00Z")},
					{Size: 0, Name: "dir4/another_file.c4gh", LastModified: parseTime(t, "2020-02-13T12:00:00Z")},
					{Size: 27, Name: "dir4/another+file.c4gh", LastModified: parseTime(t, "2020-02-13T12:00:00Z")},
				},
			},
		},
		segments: map[api.Repo]map[string][]api.Metadata{
			rep1: {
				"bucket_1_segments": {
					{Size: 112, Name: "dir+/another_file/fyvutilbiyni/00000001"},
				},
			},
			rep2: {
				"https://my-example.com_segments": {
					{Size: 5, Name: "tiedosto/gybtvtro6vtrob/00000001"},
				},
				"old-bucket_segments": {
					{Size: 4, Name: "dir+2/dir3.2.1/file.c4gh/ftkuvdticyidtyvi/00000001"},
					{Size: 5, Name: "dir+2/dir3.2.1/file.c4gh/ftkuvdticyidtyvi/00000002"},
					{Size: 50, Name: "dir+2/logs/driyvfyuvfubofyuv/00000001"},
					{Size: 5, Name: "dir4/another_file.c4gh/ftuovrubotov/00000002"},
					{Size: 11, Name: "dir+2/logs/driyvfyuvfubofyuv/00000002"},
					{Size: 40, Name: "dir+2/logs/driyvfyuvfubofyuv/00000003"},
					{Size: 11, Name: "dir+2/dir3.2.1/file.c4gh/ftkuvdticyidtyvi/00000003"},
					{Size: 9, Name: "dir+2/dir3.2.1/file.c4gh/ftkuvdticyidtyvi/00000004"},
					{Size: 10, Name: "dir4/another_file/fkuvruycvrurui/00000001"},
					{Size: 8, Name: "dir4/another_file.c4gh/ftuovrubotov/00000001"},
				},
			},
		},
		bucketsErr: map[api.Repo]error{},
		objectsErr: map[string]error{},
	}
}

// mockStorageCalls mocks the api functions used by buildGoTree() so that they return the contents of `storage`.
// Buckets and objects that are not found in `storage` return an error.
func mockStorageCalls(t *testing.T, storage *testStorage) {
	origGetRepositories := api.GetRepositories
	origGetProjectName := api.GetProjectName
	origGetBuckets := api.GetBuckets
	origGetObjects := api.GetObjects
	origGetSegmentedObjects := api.GetSegmentedObjects
	origDeleteFileFromCache := api.DeleteFileFromCache
	origHeaders := fi.headers
	origGuiFun := fi.guiFun
	t.Cleanup(func() {
		api.GetRepositories = origGetRepositories
		api.GetProjectName = origGetProjectName
		api.GetBuckets = origGetBuckets
		api.GetObjects = origGetObjects
		api.GetSegmentedObjects = origGetSegmentedObjects
		api.DeleteFileFromCache = origDeleteFileFromCache
		fi.headers = origHeaders
		fi.guiFun = origGuiFun
	})

	fi.headers = make(map[_Ctype_ino_t]header)
	fi.guiFun = nil

	api.GetRepositories = func() []api.Repo {
		return []api.Repo{rep1, rep2, "Bad-Repo", "Substandard-Repo"}
	}
	api.GetProjectName = func() string {
		return "project"
	}
	api.GetBuckets = func(rep api.Repo) ([]api.Metadata, error) {
		if storage.panicMsg != "" {
			panic(storage.panicMsg)
		}
		if err := storage.bucketsErr[rep]; err != nil {
			return nil, err
		}
		buckets, ok := storage.buckets[rep]
		if !ok {
			return nil, fmt.Errorf("api.GetBuckets() received invalid repository %q", rep)
		}

		return slices.Clone(buckets), nil
	}
	api.GetObjects = func(rep api.Repo, bucket, path, owner, prefix string) ([]api.Metadata, error) {
		if err := storage.objectsErr[bucket]; err != nil {
			return nil, err
		}
		objects, ok := storage.objects[rep][bucket]
		if !ok {
			return nil, fmt.Errorf("api.GetObjects() received invalid %s bucket %s", rep, bucket)
		}

		return slices.Clone(objects), nil
	}
	api.GetSegmentedObjects = func(rep api.Repo, bucket string) ([]api.Metadata, error) {
		segments, ok := storage.segments[rep][bucket]
		if !ok {
			return nil, fmt.Errorf("api.GetSegmentedObjects() received invalid %s bucket %s", rep, bucket)
		}

		return slices.Clone(segments), nil
	}
	api.DeleteFileFromCache = func(rep api.Repo, nodes []string, size int64) {
		storage.deletedFromCache = append(storage.deletedFromCache, cacheEntry(rep, strings.Join(nodes, "/"), size))
	}
}

// cacheEntry formats a call to api.DeleteFileFromCache()
func cacheEntry(rep api.Repo, origPath string, size int64) string {
	return fmt.Sprintf("%s:%s:%d", rep.ForPath(), origPath, size)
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

// buildTestFilesystem creates the filesystem like a mount does, with MountFilesystem() building the Go tree
// and InitFilesystem() creating the C tree, and frees it at cleanup
func buildTestFilesystem(t *testing.T) {
	t.Helper()

	if fi.root != nil {
		t.Fatal("fi.root should be nil at the start of the test, a previous test did not clean up")
	}

	t.Cleanup(DestroyFilesystem)
	buildGoTree()
	InitFilesystem()
}

func TestBuildFilesystem(t *testing.T) {
	testRoot := getTestFuse(t)
	storage := getTestStorage(t)
	mockStorageCalls(t, storage)
	t.Cleanup(DestroyFilesystem)

	buildGoTree()

	// No C memory should be allocated before InitFilesystem()
	if fi.root.cNode != rootCNode() {
		t.Fatal("Go root should point to the static C root")
	}
	if fi.root.cNode.chld_count != 0 || fi.root.cNode.children != nil {
		t.Fatal("C root should not have children before InitFilesystem()")
	}
	var assertNoCNodes func(node *goNode, path string)
	assertNoCNodes = func(node *goNode, path string) {
		for name, child := range node.children {
			if child.cNode != nil {
				t.Errorf("Node %s/%s has a C node before InitFilesystem()", path, name)
			}
			assertNoCNodes(child, path+"/"+name)
		}
	}
	assertNoCNodes(fi.root, "")

	InitFilesystem()

	if fi.root.cNode == testRoot {
		t.Fatal("Global root should not point to test root")
	}
	if fi.state.root != nil {
		t.Fatal("C state root should not be defined")
	}
	if err := isValidFuse(testRoot, fi.root.cNode, nil, ""); err != nil {
		t.Fatalf("FUSE was not created correctly: %s", err.Error())
	}
	expectedHeaders := map[string]header{
		"SD-Apply/my-example.com/tiedosto":                           {fileID: "e72b6f25-62df-4a03-bf07-1f0b35a9684e", owner: "muumi"},
		"SD-Connect/project/shared_bucket/shared-file.txt":           {owner: "sharing-project-2"},
		"SD-Connect/project/shared_bucket(58dca8)/shared-file-2.txt": {owner: "sharing-project-1"},
	}
	for path, expectedHdr := range expectedHeaders {
		node := findChildNode(t, fi.root.cNode, strings.Split(path, "/")...)
		header, ok := fi.headers[node.stat.st_ino]
		if !ok {
			t.Fatalf("No header found for node %s", path)
		}
		if header != expectedHdr {
			t.Errorf("Incorrect header for node %s\nExpected=%v\nReceived=%v", path, expectedHdr, header)
		}
		delete(fi.headers, node.stat.st_ino)
	}
	if len(fi.headers) > 0 {
		t.Fatalf("Too many headers, leftover: %+v", fi.headers)
	}
	if len(storage.deletedFromCache) > 0 {
		t.Errorf("api.DeleteFileFromCache() should not be called when filesystem is first created, received %v", storage.deletedFromCache)
	}
	if len(fi.forgotten) > 0 {
		t.Errorf("No nodes should have been forgotten when filesystem is first created, received %d nodes", len(fi.forgotten))
	}
	if len(fi.notes) > 0 {
		t.Errorf("No kernel notifications should be queued when filesystem is first created, received %+v", fi.notes)
	}
}

func TestBuildFilesystem_Remount(t *testing.T) {
	mockStorageCalls(t, getTestStorage(t))
	buildTestFilesystem(t)

	root := fi.root.cNode
	// Simulate s3_destroy()
	DestroyFilesystem()

	if root.children != nil || root.name != nil || root.orig_name != nil || root.chld_count != 0 {
		t.Fatal("Root node was not reset")
	}
	if fi.root != nil {
		t.Fatal("Go root should be nil after reset")
	}
	if len(fi.headers) > 0 {
		t.Fatalf("Headers should be empty after reset, got %+v", fi.headers)
	}

	testRoot := getTestFuse(t)
	buildGoTree()
	InitFilesystem()
	if err := isValidFuse(testRoot, fi.root.cNode, nil, ""); err != nil {
		t.Fatalf("FUSE was not created correctly after remount: %s", err.Error())
	}
}

func TestRemoveInvalidChars(t *testing.T) {
	var tests = []struct {
		original, modified string
	}{
		{"b.a:d!s/t_r@i+n|g", "b.a_d_s_t_r_i_n_g"},
		{"qwerty__\"###hello<html>$$money$$", "qwerty______hello_html___money__"},
		{"%_csc::>d>p>%%'hello'", "__csc___d_p____hello_"},
	}

	for i, tt := range tests {
		testname := fmt.Sprintf("OK_%d", i+1)
		t.Run(testname, func(t *testing.T) {
			ret := removeInvalidChars(tt.original)
			if ret != tt.modified {
				t.Errorf("String %s should have become %s, got %s", tt.original, tt.modified, ret)
			}
		})
	}
}
