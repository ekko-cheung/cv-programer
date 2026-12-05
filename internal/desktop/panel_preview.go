package desktop

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"io"
	"os"
	"sync/atomic"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"github.com/ekko-cheung/cv-programer/internal/history"
)

type previewResult struct {
	text   string
	bitmap gfx.Bitmap
}

type previewRequest struct {
	id       int64
	sequence uint64
}

type panelPreview struct {
	open, loading bool
	request       previewRequest
	title, detail string
	message       string
	result        previewResult
	load          *ui.EffectState[previewResult, previewRequest]
}

func (s *panelPreview) init(store *history.Store) {
	s.load = ui.NewEffectKeyed(func(ctx context.Context, request previewRequest) (previewResult, error) {
		if err := ctx.Err(); err != nil {
			return previewResult{}, err
		}
		content, err := store.Content(request.id)
		if err != nil {
			return previewResult{}, err
		}
		if content.Kind == "image" {
			bitmap, err := decodePreview(ctx, bytes.NewReader(content.PNG), 480, 290)
			return previewResult{bitmap: bitmap}, err
		}
		return previewResult{text: content.Text}, nil
	})
}

func (s *panelPreview) show(item *displayItem) {
	s.open, s.loading = true, true
	s.request = previewRequest{id: item.ID, sequence: s.request.sequence + 1}
	s.detail = item.exactTime
	s.title = "Clipboard preview"
	switch item.Category {
	case "code":
		s.title = "Code preview"
	case "image":
		s.title = "Image preview"
	case "file":
		s.title = "File list preview"
	case "link":
		s.title = "Link preview"
	}
	s.result, s.message = previewResult{}, ""
}

func (s *panelPreview) view(c ui.C, p *panel) {
	if !s.open {
		return
	}
	ui.Effect(c, s.load, s.request)
	if result, err, ok := s.load.Take(); ok {
		s.loading, s.result = false, result
		if err != nil {
			s.message = "Could not load preview: " + err.Error()
		}
	}
	ui.Modal(c, &s.open, s.title, ui.ModalSpec{Description: s.detail, Width: 520, Height: 408}, func() {
		switch {
		case s.loading:
			ui.Column(c).Fill().Center().Gap(8).Children(func() {
				ui.Spinner(c)
				ui.Text(c, "Loading preview…").Muted()
			})
		case s.message != "":
			ui.Paragraph(c, s.message, 3).FillWidth().Muted()
		case s.result.bitmap.Pix != nil:
			bitmap := s.result.bitmap
			ui.Column(c).Fill().Center().Children(func() {
				ui.Image(c, bitmap).Size(float32(bitmap.Width), float32(bitmap.Height)).Label("Clipboard image")
			})
		default:
			field := ui.TextArea(c, &s.result.text, "Clipboard contents", "").
				FillWidth().Grow(1).ReadOnly(true).FontSize(13)
			if s.title == "Code preview" {
				field.MonoFace(p.desktop.mono)
			}
		}
	}, func() {
		if ui.Button(c, "Paste item").Disabled(s.loading || s.message != "").Clicked() {
			s.open = false
			p.paste(s.request.id)
		}
	})
}

var bitmapID atomic.Uint64

func loadThumbnail(ctx context.Context, path string) (gfx.Bitmap, error) {
	file, err := os.Open(path)
	if err != nil {
		return gfx.Bitmap{}, err
	}
	defer file.Close()
	return decodePreview(ctx, file, 36, 34)
}

func decodePreview(ctx context.Context, source io.ReadSeeker, maxWidth, maxHeight float64) (gfx.Bitmap, error) {
	config, err := png.DecodeConfig(source)
	if err != nil {
		return gfx.Bitmap{}, err
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 40_000_000 {
		return gfx.Bitmap{}, fmt.Errorf("image dimensions are too large for a preview")
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		return gfx.Bitmap{}, err
	}
	if err := ctx.Err(); err != nil {
		return gfx.Bitmap{}, err
	}
	img, err := png.Decode(source)
	if err != nil {
		return gfx.Bitmap{}, err
	}
	scale := min(1, maxWidth/float64(config.Width), maxHeight/float64(config.Height))
	width, height := max(1, int(float64(config.Width)*scale)), max(1, int(float64(config.Height)*scale))
	pixels := make([]byte, width*height*4)
	for y := range height {
		for x := range width {
			r, g, b, a := img.At(x*config.Width/width, y*config.Height/height).RGBA()
			i := (y*width + x) * 4
			pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = byte(b>>8), byte(g>>8), byte(r>>8), byte(a>>8)
		}
	}
	return gfx.Bitmap{Pix: pixels, Width: width, Height: height, Stride: width * 4, ID: bitmapID.Add(1)}, nil
}
