//go:build darwin && cgo

package native

/*
#cgo LDFLAGS: -framework Carbon
#include <Carbon/Carbon.h>

extern void cvShortcutPressed(uint32_t id);

static OSStatus cv_shortcut_event(EventHandlerCallRef next, EventRef event, void *data) {
	EventHotKeyID key;
	if (GetEventParameter(event, kEventParamDirectObject, typeEventHotKeyID, NULL,
	                      sizeof(key), NULL, &key) != noErr || key.signature != 0x43565052) {
		return eventNotHandledErr;
	}
	cvShortcutPressed(key.id);
	return noErr;
}

static OSStatus cv_register_shortcut(UInt32 key, UInt32 modifiers, UInt32 id,
                                    EventHandlerRef *handler, EventHotKeyRef *hotkey) {
	EventTypeSpec type = {kEventClassKeyboard, kEventHotKeyPressed};
	EventTargetRef target = GetApplicationEventTarget();
	OSStatus status = InstallEventHandler(target, cv_shortcut_event, 1, &type, NULL, handler);
	if (status != noErr) return status;
	EventHotKeyID identifier = {0x43565052, id};
	status = RegisterEventHotKey(key, modifiers, identifier, target, 0, hotkey);
	if (status != noErr) RemoveEventHandler(*handler);
	return status;
}
*/
import "C"

import (
	"fmt"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// Carbon delivers these registrations on the same application event thread
// that installs and removes them.
var punctuationCallbacks = make(map[uint32]func())
var punctuationID uint32

//export cvShortcutPressed
func cvShortcutPressed(id C.uint32_t) {
	if callback := punctuationCallbacks[uint32(id)]; callback != nil {
		callback()
	}
}

func RegisterPunctuationShortcut(shortcut app.GlobalShortcut, pressed func()) (func(), error) {
	codes := map[string]C.UInt32{
		"`": C.kVK_ANSI_Grave, "-": C.kVK_ANSI_Minus, "=": C.kVK_ANSI_Equal,
		"[": C.kVK_ANSI_LeftBracket, "]": C.kVK_ANSI_RightBracket, "\\": C.kVK_ANSI_Backslash,
		";": C.kVK_ANSI_Semicolon, "'": C.kVK_ANSI_Quote, ",": C.kVK_ANSI_Comma,
		".": C.kVK_ANSI_Period, "/": C.kVK_ANSI_Slash,
	}
	var modifiers C.UInt32
	if shortcut.Modifiers&gfx.ModifierMeta != 0 {
		modifiers |= C.cmdKey
	}
	if shortcut.Modifiers&gfx.ModifierControl != 0 {
		modifiers |= C.controlKey
	}
	if shortcut.Modifiers&gfx.ModifierAlt != 0 {
		modifiers |= C.optionKey
	}
	if shortcut.Modifiers&gfx.ModifierShift != 0 {
		modifiers |= C.shiftKey
	}
	punctuationID++
	id := punctuationID
	var handler C.EventHandlerRef
	var hotkey C.EventHotKeyRef
	if status := C.cv_register_shortcut(codes[shortcut.Key], modifiers, C.UInt32(id), &handler, &hotkey); status != 0 {
		return nil, fmt.Errorf("system shortcut registration failed (%d)", int(status))
	}
	punctuationCallbacks[id] = pressed
	return func() {
		delete(punctuationCallbacks, id)
		C.UnregisterEventHotKey(hotkey)
		C.RemoveEventHandler(handler)
	}, nil
}
