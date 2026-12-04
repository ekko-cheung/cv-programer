package native

import (
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

var (
	registerHotkey    = user32.NewProc("RegisterHotKey")
	unregisterHotkey  = user32.NewProc("UnregisterHotKey")
	getMessage        = user32.NewProc("GetMessageW")
	peekMessage       = user32.NewProc("PeekMessageW")
	postThreadMessage = user32.NewProc("PostThreadMessageW")
)

type hotkeyMessage struct {
	window        uintptr
	kind          uint32
	first, second uintptr
	time          uint32
	x, y          int32
	private       uint32
}

func RegisterPunctuationShortcut(shortcut app.GlobalShortcut, pressed func()) (func(), error) {
	codes := map[string]uintptr{
		"`": 0xc0, "-": 0xbd, "=": 0xbb, "[": 0xdb, "]": 0xdd, "\\": 0xdc,
		";": 0xba, "'": 0xde, ",": 0xbc, ".": 0xbe, "/": 0xbf,
	}
	const noRepeat, quit, hotkey = 0x4000, 0x12, 0x312
	flags := uintptr(noRepeat)
	if shortcut.Modifiers&gfx.ModifierAlt != 0 {
		flags |= 1
	}
	if shortcut.Modifiers&gfx.ModifierControl != 0 {
		flags |= 2
	}
	if shortcut.Modifiers&gfx.ModifierShift != 0 {
		flags |= 4
	}
	if shortcut.Modifiers&gfx.ModifierMeta != 0 {
		flags |= 8
	}
	type registration struct {
		thread uint32
		err    error
	}
	started := make(chan registration, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var message hotkeyMessage
		peekMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0, 0)
		if ok, _, err := registerHotkey.Call(0, 1, flags, codes[shortcut.Key]); ok == 0 {
			started <- registration{err: fmt.Errorf("system shortcut registration failed: %w", err)}
			return
		}
		defer unregisterHotkey.Call(0, 1)
		started <- registration{thread: windows.GetCurrentThreadId()}
		for {
			result, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
			if int32(result) <= 0 {
				return
			}
			if message.kind == hotkey {
				pressed()
			}
		}
	}()
	registered := <-started
	if registered.err != nil {
		return nil, registered.err
	}
	return sync.OnceFunc(func() {
		postThreadMessage.Call(uintptr(registered.thread), quit, 0, 0)
		<-done
	}), nil
}
