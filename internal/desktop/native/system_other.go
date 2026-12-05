//go:build !windows && (!darwin || !cgo)

package native

import (
	"github.com/vivaui/viva/app"

	"github.com/ekko-cheung/cv-programer/internal/history"
)

func DataRoot() (string, error)                              { return "", app.ErrUnsupported }
func Setup()                                                 {}
func ClipboardSequence() uint64                              { return 0 }
func ClipboardSource() history.Source                        { return history.Source{} }
func WatchClipboard(<-chan struct{}, func()) (func(), error) { return nil, app.ErrUnsupported }
func ForegroundTarget() Target                               { return Target{} }
func ActivateTarget(Target) bool                             { return false }
func SendPaste(Target) error                                 { return ErrPasteTarget }
func LoadSecret() ([]byte, error)                            { return nil, app.ErrUnsupported }
func SaveSecret([]byte) error                                { return app.ErrUnsupported }

func RegisterPunctuationShortcut(app.GlobalShortcut, func()) (func(), error) {
	return nil, app.ErrUnsupported
}
