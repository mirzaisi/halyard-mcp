package draft

// Width, height and a small preview of a photo, so that the receiver's
// WhatsApp shows it in the right shape before it has downloaded it. Only the
// standard library's decoders are used (JPEG, PNG, GIF); a WebP photo goes
// out without them. The photo itself is never changed.

import (
	"bytes"
	"image"
	"image/color"
	_ "image/gif" // registers the GIF decoder
	"image/jpeg"
	_ "image/png" // registers the PNG decoder
)

// Thumbnail limits: the long side of the preview, and the largest photo that
// is decoded for it (larger ones go without a preview, with their size).
const (
	ThumbSide      = 100
	maxThumbPixels = 40_000_000
)

// ImageMeta is what the receiver needs to lay a photo out before download.
type ImageMeta struct {
	Width, Height int
	Thumbnail     []byte // a small JPEG; nil when the photo could not be decoded
}

// Image reads the size of a JPEG, PNG or GIF photo and makes its preview. ok
// is false when not even the size could be read (WebP, damaged files).
func Image(data []byte) (ImageMeta, bool) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return ImageMeta{}, false
	}
	m := ImageMeta{Width: cfg.Width, Height: cfg.Height}
	if cfg.Width*cfg.Height > maxThumbPixels {
		return m, true
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return m, true
	}
	var b bytes.Buffer
	if jpeg.Encode(&b, shrink(img, ThumbSide), &jpeg.Options{Quality: 60}) == nil {
		m.Thumbnail = b.Bytes()
	}
	return m, true
}

// The picture a Send card shows for a photo (internal/card): a JPEG whose
// long side is at most PreviewSide, small enough for a tool result.
const (
	PreviewSide  = 640
	PreviewBytes = 200 << 10
)

// Preview makes the card's picture of a JPEG, PNG or GIF photo of up to
// MaxFileBytes from its exact bytes (the frozen copy). ok is false when it
// cannot be decoded, has more than maxThumbPixels pixels (the same limit as
// the receiver's preview), or no quality fits in PreviewBytes. The photo
// itself is never changed.
func Preview(data []byte) ([]byte, bool) {
	if len(data) == 0 || len(data) > MaxFileBytes {
		return nil, false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxThumbPixels {
		return nil, false
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	small := shrink(img, PreviewSide)
	for _, q := range []int{80, 60, 40} {
		var b bytes.Buffer
		if jpeg.Encode(&b, small, &jpeg.Options{Quality: q}) == nil && b.Len() <= PreviewBytes {
			return b.Bytes(), true
		}
	}
	return nil, false
}

// shrink scales img so its long side is at most side pixels, averaging a
// few samples per pixel, over white (a preview has no transparency).
func shrink(img image.Image, side int) *image.RGBA {
	r := img.Bounds()
	w, h := r.Dx(), r.Dy()
	tw, th := w, h
	if w >= h && w > side {
		tw, th = side, max(1, h*side/w)
	} else if h > w && h > side {
		tw, th = max(1, w*side/h), side
	}
	out := image.NewRGBA(image.Rect(0, 0, tw, th))
	const n = 4 // samples per direction
	for y := range th {
		for x := range tw {
			var sr, sg, sb uint32
			for j := range n {
				for i := range n {
					sx := r.Min.X + ((x*n+i)*w)/(tw*n)
					sy := r.Min.Y + ((y*n+j)*h)/(th*n)
					cr, cg, cb, ca := img.At(sx, sy).RGBA()
					// premultiplied colour over white
					sr += cr + 0xffff - ca
					sg += cg + 0xffff - ca
					sb += cb + 0xffff - ca
				}
			}
			out.SetRGBA(x, y, color.RGBA{uint8(sr / (n * n) >> 8), uint8(sg / (n * n) >> 8), uint8(sb / (n * n) >> 8), 0xff})
		}
	}
	return out
}
