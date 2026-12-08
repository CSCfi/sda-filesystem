package filesystem

import (
	"fmt"
	"strings"
	"testing"
)

// buildTestFilesystem creates the filesystem like a mount does, with MountFilesystem() building the Go tree
// and InitFilesystem() creating the C tree, and frees it at cleanup
func buildTestFilesystem(t *testing.T) {
	t.Helper()

	if fi.root != nil {
		t.Fatal("fi.root should be nil at the start of the test, a previous test did not clean up")
	}
	// DestroyFilesystem() also resets the static C root and fi.root, so that later tests start from an empty filesystem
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
