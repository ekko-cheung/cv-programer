//go:build darwin && cgo

package native

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework AppKit -framework ApplicationServices
#include <AppKit/AppKit.h>
#include <ApplicationServices/ApplicationServices.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static void cv_accessory(void) {
	[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
}

static uint64_t cv_clipboard_sequence(void) {
	@autoreleasepool {
		return (uint64_t)[[NSPasteboard generalPasteboard] changeCount];
	}
}

static void cv_clipboard_source(char **name, char **path) {
	@autoreleasepool {
		NSRunningApplication *app = [[NSWorkspace sharedWorkspace] frontmostApplication];
		const char *localizedName = [[app localizedName] UTF8String];
		NSURL *url = app.bundleURL ?: app.executableURL;
		const char *appPath = [[url path] fileSystemRepresentation];
		*name = localizedName == NULL ? NULL : strdup(localizedName);
		*path = appPath == NULL ? NULL : strdup(appPath);
	}
}

static pid_t cv_frontmost(void) {
	@autoreleasepool {
		NSRunningApplication *app = [[NSWorkspace sharedWorkspace] frontmostApplication];
		return app == nil ? 0 : app.processIdentifier;
	}
}

static int cv_activate(pid_t pid) {
	@autoreleasepool {
		if (pid <= 0 || pid == getpid()) return 0;
		NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
		if (app == nil) return 0;
		return app.active || [app activateWithOptions:0];
	}
}

static int cv_paste(pid_t pid) {
	if (cv_frontmost() != pid || !AXIsProcessTrusted()) return 0;
	// ANSI V is the same virtual key used for the system Paste command.
	CGEventRef down = CGEventCreateKeyboardEvent(NULL, 9, true);
	CGEventRef up = CGEventCreateKeyboardEvent(NULL, 9, false);
	if (down == NULL || up == NULL) {
		if (down != NULL) CFRelease(down);
		if (up != NULL) CFRelease(up);
		return 0;
	}
	CGEventSetFlags(down, kCGEventFlagMaskCommand);
	CGEventSetFlags(up, kCGEventFlagMaskCommand);
	CGEventPostToPid(pid, down);
	CGEventPostToPid(pid, up);
	CFRelease(down);
	CFRelease(up);
	return 1;
}
*/
import "C"

import (
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"github.com/vivaui/viva/app"

	"github.com/ekko-cheung/cv-programer/internal/history"
)

func DataRoot() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, "Library", "Application Support"), err
}

func Setup() { C.cv_accessory() }

func ClipboardSequence() uint64 { return uint64(C.cv_clipboard_sequence()) }

func ClipboardSource() history.Source {
	var name, path *C.char
	C.cv_clipboard_source(&name, &path)
	defer C.free(unsafe.Pointer(name))
	defer C.free(unsafe.Pointer(path))
	return history.Source{Name: C.GoString(name), Path: C.GoString(path)}
}

func WatchClipboard(done <-chan struct{}, wake func()) (func(), error) {
	stop := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		timer := time.NewTicker(300 * time.Millisecond)
		defer timer.Stop()
		for {
			select {
			case <-done:
				return
			case <-stop:
				return
			case <-timer.C:
				wake()
			}
		}
	}()
	return func() {
		close(stop)
		<-finished
	}, nil
}

func ForegroundTarget() Target {
	pid := uint32(C.cv_frontmost())
	if pid == uint32(os.Getpid()) {
		return Target{}
	}
	return Target{pid: pid}
}

func ActivateTarget(target Target) bool {
	return C.cv_activate(C.pid_t(target.pid)) != 0
}

func SendPaste(target Target) error {
	if target.pid == 0 || C.cv_paste(C.pid_t(target.pid)) == 0 {
		return ErrPasteTarget
	}
	return nil
}

func LoadSecret() ([]byte, error) { return app.LoadSecret(history.AppID, secretAccount) }

func SaveSecret(secret []byte) error {
	if len(secret) == 0 {
		return app.DeleteSecret(history.AppID, secretAccount)
	}
	return app.StoreSecret(history.AppID, secretAccount, secret)
}
