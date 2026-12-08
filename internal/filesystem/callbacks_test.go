package filesystem

import (
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"sda-filesystem/internal/api"
)

func TestCheckHeaderExistence_Found(t *testing.T) {
	testRoot := getTestFuse(t)

	origGetReencryptedHeader := api.GetReencryptedHeader
	origFileHeader := api.GetFileHeader
	origHeaders := fi.headers
	defer func() {
		api.GetReencryptedHeader = origGetReencryptedHeader
		api.GetFileHeader = origFileHeader
		fi.headers = origHeaders
	}()

	api.GetReencryptedHeader = func(bucket, object string) (string, int64, error) {
		t.Errorf("api.GetReencryptedHeader() should not be called")

		return "", 0, nil
	}
	api.GetFileHeader = func(rep api.Repo, bucket, object, owner, id string) (string, error) {
		if bucket != "bucket_2" {
			t.Errorf("api.GetFileHeader() received incorrect bucket. Expected=bucket_2, received=%s", bucket)
		}
		if object != "?folder/test" {
			t.Errorf("api.GetFileHeader() received incorrect object. Expected=?folder/test, received=%s", object)
		}
		if id != "45646746" {
			t.Errorf("api.GetFileHeader() received incorrect id. Expected=45646746, received=%s", id)
		}

		return "hello", nil
	}

	node := findChildNode(t, testRoot, rep1.ForPath(), "project", "bucket_2", "_folder", "test")
	node.stat.st_size = 484
	fi.headers = map[_Ctype_ino_t]header{node.stat.st_ino: {fileID: "45646746"}}

	if offset := CheckHeaderExistence(node); offset != 0 {
		t.Errorf("Function returned incorrect offset. Expected=0, received=%d", offset)
	}
	if !reflect.DeepEqual(fi.headers, map[_Ctype_ino_t]header{node.stat.st_ino: {fileID: "45646746", value: "hello"}}) {
		t.Errorf("Headers were modified to %v", fi.headers)
	}

	// The file's encrypted size (484) decrypts to 456 (one block, minus the 28-byte MAC);
	// the resulting 28-byte difference should propagate up through every ancestor's size.
	origFs := getTestFuse(t)
	origNode := findChildNode(t, origFs, rep1.ForPath(), "project", "bucket_2", "_folder", "test")
	origNode.stat.st_size = 456
	diff := origNode.stat.st_size - 484
	for p := origNode.parent; p != nil; p = p.parent {
		p.stat.st_size += diff
	}

	if err := isValidFuse(origFs, testRoot, nil, ""); err != nil {
		t.Errorf("Filesystem affected incorrectly: %s", err.Error())
	}
}

func TestCheckHeaderExistence_ErrorNoChange(t *testing.T) {
	var tests = []struct {
		testname                                string
		path                                    []string
		allowReencryptedHeader, allowFileHeader bool
		reencryptedErr                          error
	}{
		{
			// Bucket-level path is too short for a valid SD Apply object
			"FAIL_BAD_PATH_APPLY", []string{rep2.ForPath(), "bad-bucket"}, false, false, nil,
		},
		{
			// Bucket-level path is too short for a valid SD Connect object
			"FAIL_BAD_PATH_CONNECT", []string{rep1.ForPath(), "project", "bucket_1"}, false, false, nil,
		},
		{
			// SD Apply never falls back to a re-encrypted header
			"FAIL_SDAPPLY_NOT_ENCRYPTED", []string{rep2.ForPath(), "my-example.com", "tiedosto"}, false, true, nil,
		},
		{
			// SD Connect falls back to a re-encrypted header, which also fails here
			"FAIL_SDCONNECT_NOT_ENCRYPTED", []string{rep1.ForPath(), "project", "bucket_3", "testi"}, true, true, errExpected,
		},
	}

	origGetReencryptedHeader := api.GetReencryptedHeader
	origGetFileHeader := api.GetFileHeader
	origHeaders := fi.headers
	defer func() {
		api.GetReencryptedHeader = origGetReencryptedHeader
		api.GetFileHeader = origGetFileHeader
		fi.headers = origHeaders
	}()

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			api.GetReencryptedHeader = func(bucket, object string) (string, int64, error) {
				if !tt.allowReencryptedHeader {
					t.Errorf("api.GetReencryptedHeader() should not be called")
				}

				return "", 0, tt.reencryptedErr
			}
			api.GetFileHeader = func(rep api.Repo, bucket, object, owner, id string) (string, error) {
				if !tt.allowFileHeader {
					t.Errorf("api.GetFileHeader() should not be called")
				}

				return "", nil
			}

			testRoot := getTestFuse(t)
			node := findChildNode(t, testRoot, tt.path...)
			fi.headers = make(map[_Ctype_ino_t]header)

			if offset := CheckHeaderExistence(node); offset != -1 {
				t.Errorf("Function returned incorrect offset. Expected=-1, received=%d", offset)
			}
			if len(fi.headers) > 0 {
				t.Errorf("Headers were modified to %v", fi.headers)
			}

			origFs := getTestFuse(t)
			if err := isValidFuse(origFs, testRoot, nil, ""); err != nil {
				t.Errorf("Filesystem affected: %s", err.Error())
			}
		})
	}
}

func TestCheckHeaderExistence_Reencrypted(t *testing.T) {
	testRoot := getTestFuse(t)

	origGetReencryptedHeader := api.GetReencryptedHeader
	origGetFileHeader := api.GetFileHeader
	origHeaders := fi.headers
	defer func() {
		api.GetReencryptedHeader = origGetReencryptedHeader
		api.GetFileHeader = origGetFileHeader
		fi.headers = origHeaders
	}()

	api.GetReencryptedHeader = func(bucket, object string) (string, int64, error) {
		if bucket != "bucket_1" {
			t.Errorf("api.GetReencryptedHeader() received incorrect bucket. Expected=bucket_1, received=%s", bucket)
		}
		if object != "dir+/another_file" {
			t.Errorf("api.GetReencryptedHeader() received incorrect object. Expected=dir+/another_file, received=%s", object)
		}

		return "i-am-a-header", 58, nil
	}
	api.GetFileHeader = func(rep api.Repo, bucket, object, owner, id string) (string, error) {
		return "", nil
	}

	node := findChildNode(t, testRoot, rep1.ForPath(), "project", "bucket_1", "dir_", "another_file")
	fi.headers = make(map[_Ctype_ino_t]header)

	if offset := CheckHeaderExistence(node); offset != 58 {
		t.Errorf("Function returned incorrect offset. Expected=58, received=%d", offset)
	}
	expectedHeaders := map[_Ctype_ino_t]header{node.stat.st_ino: {value: "i-am-a-header"}}
	if !reflect.DeepEqual(fi.headers, expectedHeaders) {
		t.Errorf("Headers are incorrect\nExpected=%v\nReceived=%v", expectedHeaders, fi.headers)
	}

	// Body size is 112-58=54 bytes, one block, decrypts to 54-28=26 bytes;
	// the resulting 86-byte difference should propagate up through every ancestor's size.
	origFs := getTestFuse(t)
	origNode := findChildNode(t, origFs, rep1.ForPath(), "project", "bucket_1", "dir_", "another_file")
	oldSize := origNode.stat.st_size
	origNode.stat.st_size = 26
	diff := origNode.stat.st_size - oldSize
	for p := origNode.parent; p != nil; p = p.parent {
		p.stat.st_size += diff
	}

	if err := isValidFuse(origFs, testRoot, nil, ""); err != nil {
		t.Errorf("Filesystem affected incorrectly: %s", err.Error())
	}
}

func TestCheckHeaderExistence_FileHeaderError(t *testing.T) {
	testRoot := getTestFuse(t)

	origGetReencryptedHeader := api.GetReencryptedHeader
	origGetFileHeader := api.GetFileHeader
	origHeaders := fi.headers
	defer func() {
		api.GetReencryptedHeader = origGetReencryptedHeader
		api.GetFileHeader = origGetFileHeader
		fi.headers = origHeaders
	}()

	api.GetReencryptedHeader = func(bucket, object string) (string, int64, error) {
		t.Errorf("api.GetReencryptedHeader() should not be called")

		return "", 0, nil
	}
	api.GetFileHeader = func(rep api.Repo, bucket, object, owner, id string) (string, error) {
		return "", errExpected
	}

	node := findChildNode(t, testRoot, rep1.ForPath(), "project", "bucket_3", "testi")
	fi.headers = map[_Ctype_ino_t]header{node.stat.st_ino: {owner: "my-project"}}

	if offset := CheckHeaderExistence(node); offset != -1 {
		t.Errorf("Function returned incorrect offset. Expected=-1, received=%d", offset)
	}
	expectedHeaders := map[_Ctype_ino_t]header{node.stat.st_ino: {owner: "my-project"}}
	if !reflect.DeepEqual(fi.headers, expectedHeaders) {
		t.Errorf("Headers should be unchanged\nExpected=%v\nReceived=%v", expectedHeaders, fi.headers)
	}

	origFs := getTestFuse(t)
	if err := isValidFuse(origFs, testRoot, nil, ""); err != nil {
		t.Errorf("Filesystem affected: %s", err.Error())
	}
}

func TestCheckHeaderExistence_TooSmall(t *testing.T) {
	testRoot := getTestFuse(t)

	origGetReencryptedHeader := api.GetReencryptedHeader
	origGetFileHeader := api.GetFileHeader
	origHeaders := fi.headers
	defer func() {
		api.GetReencryptedHeader = origGetReencryptedHeader
		api.GetFileHeader = origGetFileHeader
		fi.headers = origHeaders
	}()

	api.GetReencryptedHeader = func(bucket, object string) (string, int64, error) {
		if bucket != "bucket_1" {
			t.Errorf("api.GetReencryptedHeader() received incorrect bucket. Expected=bucket_1, received=%s", bucket)
		}
		if object != "dir+/another_file" {
			t.Errorf("api.GetReencryptedHeader() received incorrect object. Expected=dir+/another_file, received=%s", object)
		}

		// Offset larger than the file's own (encrypted) size
		return "i-am-a-header", 124, nil
	}
	api.GetFileHeader = func(rep api.Repo, bucket, object, owner, id string) (string, error) {
		return "", nil
	}

	node := findChildNode(t, testRoot, rep1.ForPath(), "project", "bucket_1", "dir_", "another_file")
	fi.headers = make(map[_Ctype_ino_t]header)

	if offset := CheckHeaderExistence(node); offset != -1 {
		t.Errorf("Function returned incorrect offset. Expected=-1, received=%d", offset)
	}
	if len(fi.headers) > 0 {
		t.Errorf("Unexpected values in headers: %v", fi.headers)
	}

	origFs := getTestFuse(t)
	if err := isValidFuse(origFs, testRoot, nil, ""); err != nil {
		t.Errorf("Filesystem affected: %s", err.Error())
	}
}

func TestDownloadData(t *testing.T) {
	var tests = []struct {
		testname, path string
		hdr            header
		expectedNodes  []string
		data           []byte
	}{
		{
			"OK_SD_CONNECT", rep1.ForPath() + "/project/bucket_1/dir_/another_file",
			header{value: "header-1"},
			[]string{"bucket_1", "dir+", "another_file"},
			[]byte("ten bytes!"),
		},
		{
			"OK_SD_CONNECT_SHARED", rep1.ForPath() + "/project/shared_bucket/shared-file.txt",
			header{value: "header-2", owner: "sharing-project"},
			[]string{"shared_bucket", "shared-file.txt"},
			[]byte("forty-two bytes of data from shared bucket"),
		},
		{
			"OK_SD_APPLY", rep2.ForPath() + "/my-example.com/tiedosto",
			header{value: "header-3", owner: "muumi", fileID: "file-id"},
			[]string{"https://my-example.com", "tiedosto"},
			[]byte("xyz"),
		},
		{
			"OK_PAST_END", rep2.ForPath() + "/my-example.com/tiedosto",
			header{value: "header-4"},
			[]string{"https://my-example.com", "tiedosto"},
			[]byte("abcd"),
		},
		{
			"OK_EMPTY_RESPONSE", rep1.ForPath() + "/project/bucket_3/testi",
			header{value: "header-5"},
			[]string{"bucket_3", "testi"},
			[]byte{},
		},
	}

	origDownloadData := api.DownloadData
	origHeaders := fi.headers
	defer func() {
		api.DownloadData = origDownloadData
		fi.headers = origHeaders
	}()

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			testRoot := getTestFuse(t)
			node := findChildNode(t, testRoot, strings.Split(tt.path, "/")...)
			node.offset = 12
			fi.headers = map[_Ctype_ino_t]header{node.stat.st_ino: tt.hdr}

			called := false
			api.DownloadData = func(rep api.Repo, nodes []string, path, owner, fileID, hdr string,
				startDecrypted, endDecrypted, oldOffset, fileSize int64,
			) ([]byte, error) {
				called = true
				if expectedRep := api.Repo(strings.Split(tt.path, "/")[0]); rep != expectedRep {
					t.Errorf("api.DownloadData() received incorrect repository. Expected=%s, received=%s", expectedRep, rep)
				}
				if !reflect.DeepEqual(nodes, tt.expectedNodes) {
					t.Errorf("api.DownloadData() received incorrect nodes\nExpected=%v\nReceived=%v", tt.expectedNodes, nodes)
				}
				if path != tt.path {
					t.Errorf("api.DownloadData() received incorrect path. Expected=%s, received=%s", tt.path, path)
				}
				if owner != tt.hdr.owner {
					t.Errorf("api.DownloadData() received incorrect owner. Expected=%s, received=%s", tt.hdr.owner, owner)
				}
				if fileID != tt.hdr.fileID {
					t.Errorf("api.DownloadData() received incorrect file ID. Expected=%s, received=%s", tt.hdr.fileID, fileID)
				}
				if hdr != tt.hdr.value {
					t.Errorf("api.DownloadData() received incorrect header. Expected=%s, received=%s", tt.hdr.value, hdr)
				}
				if startDecrypted != 4 || endDecrypted != 146 {
					t.Errorf("api.DownloadData() received incorrect range. Expected=[6, 148), received=[%d, %d)", startDecrypted, endDecrypted)
				}
				if oldOffset != 12 {
					t.Errorf("api.DownloadData() received incorrect node offset. Expected=12, received=%d", oldOffset)
				}
				if fileSize != int64(node.stat.st_size) {
					t.Errorf("api.DownloadData() received incorrect file size. Expected=%d, received=%d", int64(node.stat.st_size), fileSize)
				}

				return tt.data, nil
			}

			var errNo _Ctype_int
			var nBytes _Ctype_size_t
			buf := DownloadData(node, 142, 4, &errNo, &nBytes)
			if buf != nil {
				defer freeCPtr(unsafe.Pointer(buf))
			}

			if !called {
				t.Errorf("api.DownloadData() was not called")
			}
			if errNo != 0 {
				t.Errorf("Function set errNo to %d", errNo)
			}
			if int(nBytes) != len(tt.data) {
				t.Fatalf("Function returned incorrect number of bytes. Expected=%d, received=%d", len(tt.data), nBytes)
			}
			if nBytes > 0 && buf == nil {
				t.Fatal("Function returned nil buffer")
			}
			if nBytes > 0 {
				data := unsafe.Slice((*byte)(unsafe.Pointer(buf)), nBytes)
				if !slices.Equal(data, tt.data) {
					t.Errorf("Function returned incorrect data\nExpected=%s\nReceived=%s", string(tt.data), string(data))
				}
			}
		})
	}
}

func TestDownloadData_Error(t *testing.T) {
	var tests = []struct {
		testname, path string
		hdr            *header
		tryDownload    bool
		downloadErr    error
		expectedErrNo  int
	}{
		{
			// Bucket-level path is too short for a valid SD Apply object
			"FAIL_BAD_PATH_APPLY", rep2.ForPath() + "/bad-bucket",
			&header{value: "header"}, false, nil,
			int(syscall.EFAULT),
		},
		{
			// Bucket-level path is too short for a valid SD Connect object
			"FAIL_BAD_PATH_CONNECT", rep1.ForPath() + "/project/bucket_1",
			&header{value: "header"}, false, nil,
			int(syscall.EFAULT),
		},
		{
			"FAIL_NO_HEADER", rep1.ForPath() + "/project/bucket_3/testi",
			nil, false, nil,
			int(syscall.EACCES),
		},
		{
			// Header was not found from Vault nor from the object itself
			"FAIL_EMPTY_HEADER", rep2.ForPath() + "/my-example.com/tiedosto",
			&header{owner: "muumi", fileID: "file-id"}, false, nil,
			int(syscall.EACCES),
		},
		{
			"FAIL_UNKNOWN_REPOSITORY", "Bad-Repo",
			nil, false, nil,
			int(syscall.EACCES),
		},
		{
			"FAIL_DOWNLOAD_SD_CONNECT", rep1.ForPath() + "/project/bucket_1/dir_/another_file",
			&header{value: "header"}, true, errExpected,
			int(syscall.EIO),
		},
		{
			"FAIL_DOWNLOAD_SD_APPLY", rep2.ForPath() + "/old-bucket/dir4/another_file",
			&header{value: "header"}, true, errExpected,
			int(syscall.EIO),
		},
		{
			// Reading from the end of the file is not an error, it just returns no data
			"OK_OFFSET_AT_END", rep2.ForPath() + "/my-example.com/tiedosto",
			&header{value: "header"}, false, nil,
			0,
		},
	}

	origDownloadData := api.DownloadData
	origHeaders := fi.headers
	defer func() {
		api.DownloadData = origDownloadData
		fi.headers = origHeaders
	}()

	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			testRoot := getTestFuse(t)
			node := findChildNode(t, testRoot, strings.Split(tt.path, "/")...)
			fi.headers = map[_Ctype_ino_t]header{}
			if tt.hdr != nil {
				fi.headers[node.stat.st_ino] = *tt.hdr
			}

			called := false
			api.DownloadData = func(rep api.Repo, nodes []string, path, owner, fileID, hdr string,
				startDecrypted, endDecrypted, oldOffset, fileSize int64,
			) ([]byte, error) {
				called = true
				if !tt.tryDownload {
					t.Errorf("api.DownloadData() should not be called")
				}

				return []byte("should not be returned"), tt.downloadErr
			}

			var errNo _Ctype_int
			var nBytes _Ctype_size_t
			buf := DownloadData(node, 34, 6, &errNo, &nBytes)
			if buf != nil {
				freeCPtr(unsafe.Pointer(buf))
				t.Errorf("Function should have returned nil buffer")
			}

			if tt.tryDownload && !called {
				t.Errorf("api.DownloadData() was not called")
			}
			if int(errNo) != tt.expectedErrNo {
				t.Errorf("Function set incorrect errNo. Expected=%v, received=%v",
					syscall.Errno(tt.expectedErrNo), syscall.Errno(int(errNo)))
			}
			if nBytes != 0 {
				t.Errorf("Number of bytes should be 0, received %d", nBytes)
			}

			origFs := getTestFuse(t)
			if err := isValidFuse(origFs, testRoot, nil, ""); err != nil {
				t.Errorf("Filesystem affected: %s", err.Error())
			}
		})
	}
}
