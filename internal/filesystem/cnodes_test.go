package filesystem

import (
	"fmt"
	"reflect"
	"testing"
)

func TestSearchNode(t *testing.T) {
	testRoot := getTestFuse(t)

	origRoot := fi.root
	fi.root = &goNode{cNode: testRoot}
	t.Cleanup(func() { fi.root = origRoot })

	var tests = []struct {
		testname, path string
		nodeMatch      *_Ctype_struct_Node
	}{
		{
			"OK_1", rep1.ForPath() + "/project/bucket_2/_folder/",
			findChildNode(t, testRoot, rep1.ForPath(), "project", "bucket_2", "_folder"),
		},
		{
			"OK_2", rep1.ForPath() + "/project/bucket_1///dir_////another_file",
			findChildNode(t, testRoot, rep1.ForPath(), "project", "bucket_1", "dir_", "another_file"),
		},
		{
			"OK_3", "/" + rep2.ForPath() + "/my-example.com/tiedosto",
			findChildNode(t, testRoot, rep2.ForPath(), "my-example.com", "tiedosto"),
		},
		{
			"NOT_FOUND_1", "Rep4/bucket_2/folder/file_3", nil,
		},
		{
			"NOT_FOUND_2", rep1.ForPath() + "/project/bucket_1//dir_/folder///another_folder", nil,
		},
	}

	for _, tt := range tests {
		testname := tt.testname
		t.Run(testname, func(t *testing.T) {
			node := searchNode(tt.path)

			switch {
			case tt.nodeMatch == nil:
				if node != nil {
					t.Errorf("Should not have returned node %s for path %q", toGoStr(node.orig_name), tt.path)
				}
			case node == nil:
				t.Errorf("Returned nil for path %q", tt.path)
			case node != tt.nodeMatch:
				t.Errorf("Node incorrect for path %q. Expected address %p, received %p", tt.path, tt.nodeMatch, node)
			}
		})
	}
}

func TestGetNodePath(t *testing.T) {
	testRoot := getTestFuse(t)

	var tests = []struct {
		testname, expectedPath string
		expectedOrigPath       []string
		node                   *_Ctype_struct_Node
	}{
		{
			"OK_1",
			rep1.ForPath() + "/project/bucket_2/_folder",
			[]string{"", rep1.ForPath(), "project", "bucket_2", "?folder"},
			findChildNode(t, testRoot, rep1.ForPath(), "project", "bucket_2", "_folder"),
		},
		{
			"OK_2",
			rep1.ForPath() + "/project/bucket_1/dir_/another_file",
			[]string{"", rep1.ForPath(), "project", "bucket_1", "dir+", "another_file"},
			findChildNode(t, testRoot, rep1.ForPath(), "project", "bucket_1", "dir_", "another_file"),
		},
		{
			"OK_3",
			rep2.ForPath() + "/my-example.com/tiedosto",
			[]string{"", rep2.ForPath(), "https://my-example.com", "tiedosto"},
			findChildNode(t, testRoot, rep2.ForPath(), "my-example.com", "tiedosto"),
		},
	}

	for _, tt := range tests {
		testname := tt.testname
		t.Run(testname, func(t *testing.T) {
			path := getNodePath(tt.node)

			if path.String() != tt.expectedPath {
				t.Errorf("Path incorrect\nExpected=%s\nReceived=%s", tt.expectedPath, path)
			}
			if !reflect.DeepEqual(path.origNames, tt.expectedOrigPath) {
				t.Errorf("Original path incorrect\nExpected=%v\nReceived=%v", tt.expectedOrigPath, path.origNames)
			}
		})
	}
}

func TestGetNodeChildren(t *testing.T) {
	origRoot := fi.root
	fi.root = &goNode{cNode: getTestFuse(t)}
	t.Cleanup(func() { fi.root = origRoot })

	var tests = []struct {
		path     string
		children []string
	}{
		{rep1.ForPath() + "/project/bucket_1", []string{"dir+", "kansio"}},
		{rep1.ForPath() + "/project/bucket_2", []string{"?folder"}},
		{rep1.ForPath() + "/project/bucket_4", nil},
	}

	for i, tt := range tests {
		testname := fmt.Sprintf("OK_%d", i+1)
		t.Run(testname, func(t *testing.T) {
			ret := GetNodeChildren(tt.path)
			if !reflect.DeepEqual(ret, tt.children) {
				t.Errorf("Path %s returned incorrect children\nExpected=%v\nReceived=%v", tt.path, tt.children, ret)
			}
		})
	}
}
