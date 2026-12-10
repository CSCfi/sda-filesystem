package filesystem

import (
	"slices"
	"strings"
	"syscall"
	"testing"

	"sda-filesystem/internal/logs"

	"github.com/sirupsen/logrus"
)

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

func TestKnownToKernel(t *testing.T) {
	root := &_Ctype_struct_Node{}
	root.stat.st_ino = 1 // FUSE_ROOT_ID
	if !knownToKernel(root) {
		t.Error("Root should always be known to the kernel, even though it is never looked up")
	}

	node := &_Ctype_struct_Node{}
	node.stat.st_ino = 2
	if knownToKernel(node) {
		t.Error("Node that has not been looked up should not be known to the kernel")
	}
	node.lookups = 1
	if !knownToKernel(node) {
		t.Error("Node that has been looked up should be known to the kernel")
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
