package filesystem

import (
	"reflect"
	"testing"
)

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
