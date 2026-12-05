package desktop

import (
	"context"
	"os"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

type sourceIcon struct {
	load   *ui.EffectState[gfx.Bitmap, string]
	bitmap gfx.Bitmap
	loaded bool
}

func loadSourceIcon(ctx context.Context, path string) (gfx.Bitmap, error) {
	if err := ctx.Err(); err != nil {
		return gfx.Bitmap{}, err
	}
	if _, err := os.Stat(path); err != nil {
		return gfx.Bitmap{}, err
	}
	bitmap, err := app.FileIcon(path, 24)
	if err == nil {
		bitmap.ID = bitmapID.Add(1)
	}
	return bitmap, err
}

func (p *panel) sourceAppIcon(c ui.C, item *displayItem) {
	if icon := p.sourceIcons[item.SourcePath]; icon != nil {
		if !icon.loaded {
			ui.Effect(c, icon.load, item.SourcePath)
			if bitmap, err, ready := icon.load.Take(); ready {
				icon.loaded = true
				if err == nil {
					icon.bitmap = bitmap
				}
			}
		}
		if icon.bitmap.Pix != nil {
			ui.Image(c, icon.bitmap).Size(11, 11)
			return
		}
	}
	ui.Icon(c, appMark).Size(11, 11).Color(c.Theme().MutedForeground)
}

var (
	clearMark = lineIcon(gfx.MoveTo(6, 6), gfx.LineTo(18, 18), gfx.MoveTo(18, 6), gfx.LineTo(6, 18))
	pinMark   = lineIcon(
		gfx.MoveTo(9, 4), gfx.LineTo(15, 4), gfx.LineTo(15, 10), gfx.LineTo(18, 14),
		gfx.LineTo(6, 14), gfx.LineTo(9, 10), gfx.ClosePath(), gfx.MoveTo(12, 14), gfx.LineTo(12, 21),
	)
	windowPinMark = lineIcon(
		gfx.MoveTo(3, 4), gfx.LineTo(21, 4), gfx.LineTo(21, 20), gfx.LineTo(3, 20), gfx.ClosePath(),
		gfx.MoveTo(3, 8), gfx.LineTo(21, 8),
		gfx.MoveTo(10, 11), gfx.LineTo(14, 11), gfx.LineTo(14, 13), gfx.LineTo(16, 16),
		gfx.LineTo(8, 16), gfx.LineTo(10, 13), gfx.ClosePath(), gfx.MoveTo(12, 16), gfx.LineTo(12, 18),
	)
	cloudMark = lineIcon(
		gfx.MoveTo(7, 18), gfx.CubicTo(1, 18, 1, 10, 6, 10),
		gfx.CubicTo(7, 3, 17, 3, 18, 10), gfx.CubicTo(24, 10, 24, 18, 18, 18), gfx.ClosePath(),
	)
	deleteMark = lineIcon(
		gfx.MoveTo(4, 7), gfx.LineTo(20, 7), gfx.MoveTo(9, 7), gfx.LineTo(9, 4), gfx.LineTo(15, 4), gfx.LineTo(15, 7),
		gfx.MoveTo(6, 7), gfx.LineTo(7, 21), gfx.LineTo(17, 21), gfx.LineTo(18, 7),
		gfx.MoveTo(10, 11), gfx.LineTo(10, 17), gfx.MoveTo(14, 11), gfx.LineTo(14, 17),
	)
	previewMark = lineIcon(
		gfx.MoveTo(2, 12), gfx.QuadTo(12, -2, 22, 12), gfx.QuadTo(12, 26, 2, 12), gfx.ClosePath(),
		gfx.MoveTo(12, 15), gfx.CubicTo(8, 15, 8, 9, 12, 9), gfx.CubicTo(16, 9, 16, 15, 12, 15),
	)
	codeMark = lineIcon(
		gfx.MoveTo(9, 6), gfx.LineTo(3, 12), gfx.LineTo(9, 18),
		gfx.MoveTo(15, 6), gfx.LineTo(21, 12), gfx.LineTo(15, 18),
	)
	linkMark = lineIcon(
		gfx.MoveTo(10, 8), gfx.LineTo(14, 4), gfx.CubicTo(18, 0, 24, 6, 20, 10), gfx.LineTo(16, 14),
		gfx.MoveTo(8, 10), gfx.LineTo(4, 14), gfx.CubicTo(0, 18, 6, 24, 10, 20), gfx.LineTo(14, 16),
		gfx.MoveTo(9, 15), gfx.LineTo(15, 9),
	)
	imageMark = lineIcon(
		gfx.MoveTo(3, 4), gfx.LineTo(21, 4), gfx.LineTo(21, 20), gfx.LineTo(3, 20), gfx.ClosePath(),
		gfx.MoveTo(3, 17), gfx.LineTo(9, 11), gfx.LineTo(13, 15), gfx.LineTo(16, 12), gfx.LineTo(21, 17),
		gfx.MoveTo(15, 8), gfx.LineTo(15.1, 8),
	)
	fileMark = lineIcon(
		gfx.MoveTo(5, 3), gfx.LineTo(14, 3), gfx.LineTo(19, 8), gfx.LineTo(19, 21), gfx.LineTo(5, 21), gfx.ClosePath(),
		gfx.MoveTo(14, 3), gfx.LineTo(14, 8), gfx.LineTo(19, 8),
		gfx.MoveTo(8, 13), gfx.LineTo(16, 13), gfx.MoveTo(8, 17), gfx.LineTo(14, 17),
	)
	appMark = lineIcon(
		gfx.MoveTo(3, 5), gfx.LineTo(21, 5), gfx.LineTo(21, 19), gfx.LineTo(3, 19), gfx.ClosePath(),
		gfx.MoveTo(3, 9), gfx.LineTo(21, 9),
	)
)

func lineIcon(path ...gfx.PathCommand) gfx.Icon {
	return gfx.Icon{ViewBox: 24, Stroke: 1.8, Cap: gfx.CapRound, Join: gfx.JoinRound, Commands: path}
}

func panelIconButton(c ui.C, label, hint string, icon gfx.Icon, size float32) ui.Box {
	button := ui.Button(c, label).Ghost().Size(size, size).Pad(0).Tooltip(hint)
	return button.Children(func() { ui.Icon(c, icon).Size(14, 14) })
}
