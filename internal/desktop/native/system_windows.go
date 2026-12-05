package native

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/vivaui/viva/app"

	"github.com/ekko-cheung/cv-programer/internal/history"
)

var (
	user32                   = windows.NewLazySystemDLL("user32.dll")
	getClipboardSequence     = user32.NewProc("GetClipboardSequenceNumber")
	getClipboardOwner        = user32.NewProc("GetClipboardOwner")
	getForegroundWindow      = user32.NewProc("GetForegroundWindow")
	setForegroundWindow      = user32.NewProc("SetForegroundWindow")
	getWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	sendInput                = user32.NewProc("SendInput")
	advapi                   = windows.NewLazySystemDLL("advapi32.dll")
	credRead                 = advapi.NewProc("CredReadW")
	credWrite                = advapi.NewProc("CredWriteW")
	credDelete               = advapi.NewProc("CredDeleteW")
	credFree                 = advapi.NewProc("CredFree")
)

func DataRoot() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_RoamingAppData, 0)
}

func Setup() {}

func ClipboardSequence() uint64 {
	value, _, _ := getClipboardSequence.Call()
	return uint64(value)
}

func windowPID(window uintptr) uint32 {
	var pid uint32
	getWindowThreadProcessID.Call(window, uintptr(unsafe.Pointer(&pid)))
	return pid
}

func ClipboardSource() history.Source {
	owner, _, _ := getClipboardOwner.Call()
	if owner == 0 {
		owner, _, _ = getForegroundWindow.Call()
	}
	pid := windowPID(owner)
	if pid == 0 {
		return history.Source{}
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return history.Source{}
	}
	defer windows.CloseHandle(process)

	var path [32768]uint16
	size := uint32(len(path))
	if windows.QueryFullProcessImageName(process, 0, &path[0], &size) != nil {
		return history.Source{}
	}
	fullPath := windows.UTF16ToString(path[:size])
	name := filepath.Base(fullPath)
	return history.Source{Name: strings.TrimSuffix(name, filepath.Ext(name)), Path: fullPath}
}

func WatchClipboard(_ <-chan struct{}, wake func()) (func(), error) {
	if err := app.OnClipboardChange(wake); err != nil {
		return nil, err
	}
	return func() { _ = app.OnClipboardChange(nil) }, nil
}

func ForegroundTarget() Target {
	window, _, _ := getForegroundWindow.Call()
	pid := windowPID(window)
	if pid == 0 || pid == uint32(os.Getpid()) {
		return Target{}
	}
	return Target{window: window, pid: pid}
}

func ActivateTarget(target Target) bool {
	if target.window == 0 || windowPID(target.window) != target.pid {
		return false
	}
	current := ForegroundTarget()
	if current == target {
		return true
	}
	ok, _, _ := setForegroundWindow.Call(target.window)
	return ok != 0
}

type mouseInput struct {
	x, y              int32
	data, flags, time uint32
	extra             uintptr
}

type input struct {
	kind uint32
	data mouseInput
}

type keyboardInput struct {
	key, scan   uint16
	flags, time uint32
	extra       uintptr
}

func keyInput(key uint16, flags uint32) input {
	event := input{kind: 1}
	*(*keyboardInput)(unsafe.Pointer(&event.data)) = keyboardInput{key: key, flags: flags}
	return event
}

func SendPaste(target Target) error {
	if target.window == 0 || ForegroundTarget() != target {
		return ErrPasteTarget
	}
	const control, v, keyUp = 0x11, 0x56, 0x02
	events := [...]input{keyInput(control, 0), keyInput(v, 0), keyInput(v, keyUp), keyInput(control, keyUp)}
	count, _, _ := sendInput.Call(uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])), unsafe.Sizeof(events[0]))
	if count != uintptr(len(events)) {
		if count > 0 {
			sendInput.Call(2, uintptr(unsafe.Pointer(&events[2])), unsafe.Sizeof(events[0]))
		}
		return ErrPasteTarget
	}
	return nil
}

type credential struct {
	flags, kind             uint32
	target, comment         *uint16
	written                 windows.Filetime
	size                    uint32
	blob                    *byte
	persist, attributeCount uint32
	attributes              uintptr
	alias, username         *uint16
}

func legacyTarget() *uint16 {
	value, _ := windows.UTF16PtrFromString(secretAccount + "." + history.AppID)
	return value
}

func LoadSecret() ([]byte, error) {
	var value *credential
	ok, _, err := credRead.Call(uintptr(unsafe.Pointer(legacyTarget())), 1, 0, uintptr(unsafe.Pointer(&value)))
	if ok == 0 {
		if errors.Is(err, windows.ERROR_NOT_FOUND) {
			return nil, app.ErrSecretNotFound
		}
		return nil, fmt.Errorf("read S3 credential: %w", err)
	}
	defer credFree.Call(uintptr(unsafe.Pointer(value)))
	blob := unsafe.Slice(value.blob, int(value.size))
	if len(blob)%2 != 0 {
		return nil, errors.New("invalid S3 credential encoding")
	}
	units := make([]uint16, len(blob)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(blob[i*2:])
	}
	defer clear(units)
	return []byte(string(utf16.Decode(units))), nil
}

func SaveSecret(secret []byte) error {
	target := legacyTarget()
	if len(secret) == 0 {
		ok, _, err := credDelete.Call(uintptr(unsafe.Pointer(target)), 1, 0)
		if ok == 0 && !errors.Is(err, windows.ERROR_NOT_FOUND) {
			return fmt.Errorf("delete S3 credential: %w", err)
		}
		return nil
	}
	units := utf16.Encode([]rune(string(secret)))
	defer clear(units)
	blob := make([]byte, len(units)*2)
	defer clear(blob)
	for i, unit := range units {
		binary.LittleEndian.PutUint16(blob[i*2:], unit)
	}
	name, _ := windows.UTF16PtrFromString(secretAccount)
	value := credential{kind: 1, target: target, size: uint32(len(blob)), blob: &blob[0], persist: 3, username: name}
	ok, _, err := credWrite.Call(uintptr(unsafe.Pointer(&value)), 0)
	if ok == 0 {
		return fmt.Errorf("save S3 credential: %w", err)
	}
	return nil
}
