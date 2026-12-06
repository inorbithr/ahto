//go:build windows

package retry

import (
	"errors"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestBusyWindowsErrors(t *testing.T) {
	for _, errno := range []error{windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION, windows.ERROR_ACCESS_DENIED} {
		if !busy(errno) {
			t.Errorf("busy(%v) = false, want true", errno)
		}
		wrapped := &os.LinkError{Op: "rename", Old: "a", New: "b", Err: errno}
		if !busy(wrapped) {
			t.Errorf("busy(LinkError{%v}) = false, want true", errno)
		}
	}
	if busy(windows.ERROR_FILE_NOT_FOUND) || busy(errors.New("other")) {
		t.Error("busy is true for an error that is not a sharing, lock or access violation")
	}
}
