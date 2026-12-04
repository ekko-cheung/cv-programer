package native

import "errors"

const secretAccount = "s3-secret-key"

var ErrPasteTarget = errors.New("Copied to the clipboard. Paste it in the target app.")

type Target struct {
	window uintptr
	pid    uint32
}
