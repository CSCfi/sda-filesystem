package filesystem

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"sda-filesystem/internal/logs"
)

// Only used on macOS
var pidRegex = regexp.MustCompile(`^\d+[a-z]?$`)

// FilesOpen checks if any of the files are being used by fuse
func FilesOpen() bool {
	switch runtime.GOOS {
	case "linux":
		output, err := exec.Command("fuser", "-m", fi.mount).Output() // #nosec G204
		if err != nil {
			return false
		}

		pids := strings.Fields(string(output))
		for _, pid := range pids {
			isOpen, err := checkPID("/proc/" + pid)
			if err != nil {
				logs.Errorf("Update halted, could not determine if files are open: %w", err)

				return true
			}
			if isOpen {
				return true
			}
		}
	case "darwin":
		// plain stdout trims out the suffix in the pids
		output, err := exec.Command("fuser", "-c", fi.mount).CombinedOutput() // #nosec G204
		if err != nil {
			logs.Errorf("Update halted, could not determine if files are open: %w", err)

			return true
		}

		outputLines := strings.Split(strings.TrimSpace(string(output)), "\n")
		pidsLine := outputLines[len(outputLines)-1] // Last non-empty line in output

		pids := slices.DeleteFunc(strings.Fields(pidsLine), func(pid string) bool {
			return pidRegex.FindString(pid) == "" || strings.HasSuffix(pid, "c")
		})

		return len(pids) > 0
	}

	return false
}

// checkPID goes through the file descriptors of a PID and checks if there are files
// being used in the filesystem. Naturally, if the fd leads to a regular file, files are being
// accessed. However, if the fd points to a directory, it may be that, e.g. nautilus,
// is going through the files. In this case, if the fdinfo has a non-zero 'pos' value, assume files
// are being read.
func checkPID(processDir string) (bool, error) {
	fdDir := processDir + "/fd"
	fdinfoDir := processDir + "/fdinfo"
	fdFS := os.DirFS(fdDir)

	entries, err := fs.ReadDir(fdFS, ".")
	if err != nil {
		return false, fmt.Errorf("failed to read fd dir %s: %w", fdDir, err)
	}

	for _, entry := range entries {
		fdName := entry.Name()

		// Read the symlink target
		fdPath := fdDir + "/" + fdName
		target, err := os.Readlink(fdPath)
		if err != nil {
			continue // skip unreadable links
		}
		if !strings.HasPrefix(target, fi.mount) {
			continue
		}
		node := searchNode(strings.TrimPrefix(target, fi.mount))
		if node == nil { // Don't know if this could happen
			continue
		}
		if node.children == nil {
			return true, nil
		}

		fdinfoPath := fdinfoDir + "/" + fdName
		pos, err := readFDPos(fdinfoPath)
		if err != nil {
			return false, fmt.Errorf("failed to read fdinfo for %s: %v", fdPath, err)
		}
		if pos > 0 {
			return true, nil
		}
	}

	return false, nil
}

// readFDPos parses /proc/<pid>/fdinfo/<fd> and returns the pos value
func readFDPos(fdinfoPath string) (int64, error) {
	file, err := os.Open(fdinfoPath)
	if os.IsNotExist(err) { // just in case fd does not exist anymore
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()

		if strings.HasPrefix(line, "pos:") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}

			return strconv.ParseInt(fields[1], 10, 64)
		}
	}

	return 0, scanner.Err()
}
