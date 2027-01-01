package draft

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"halyard/internal/draft/drafttest"
)

// The made-up files come from drafttest.
var (
	makeOpus = drafttest.Opus
	makeMP3  = drafttest.MP3
	makeM4A  = drafttest.M4A
)

func makeZip(t *testing.T, parts map[string]string) []byte { t.Helper(); return drafttest.Zip(parts) }

func contentTypes(main string) string { return drafttest.ContentTypes(main) }

// ---------- tests ----------

func TestFreezeNewKinds(t *testing.T) {
	docx := makeZip(t, map[string]string{"[Content_Types].xml": contentTypes(officeMain[MIMEDocx]), "word/document.xml": "<w/>"})
	xlsx := makeZip(t, map[string]string{"[Content_Types].xml": contentTypes(officeMain[MIMEXlsx]), "xl/workbook.xml": "<x/>"})
	pptx := makeZip(t, map[string]string{"[Content_Types].xml": contentTypes(officeMain[MIMEPptx]), "ppt/presentation.xml": "<p/>"})
	plainZip := makeZip(t, map[string]string{"notes/readme.txt": "hello", "docs/plan.txt": "plan"})
	cases := []struct {
		name string
		data []byte
		mime string
	}{
		{"memo.ogg", makeOpus(3), MIMEVoice},
		{"memo.opus", makeOpus(1.4), MIMEVoice},
		{"song.mp3", makeMP3(100, true), MIMEMP3},
		{"song.m4a", makeM4A("soun", 5), MIMEM4A},
		{"letter.docx", docx, MIMEDocx},
		{"budget.xlsx", xlsx, MIMEXlsx},
		{"slides.pptx", pptx, MIMEPptx},
		{"table.csv", []byte("name,qty\nbolts,4\n"), MIMECSV},
		{"bundle.zip", plainZip, MIMEZip},
	}
	for _, c := range cases {
		f, err := Freeze(c.name, c.data)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if f.MIME != c.mime || !bytes.Equal(f.Data, c.data) {
			t.Errorf("%s: MIME %q", c.name, f.MIME)
		}
	}
}

func TestFreezeNewKindRefusals(t *testing.T) {
	opus := makeOpus(2)
	flipped := bytes.Clone(opus)
	flipped[len(flipped)-3] ^= 0xff // a damaged last page: its checksum no longer fits
	cut := opus[:len(opus)-40]
	noTags := bytes.Clone(opus)
	copy(noTags[bytes.Index(noTags, []byte("OpusTags")):], "OpusTagz")
	docm := makeZip(t, map[string]string{"[Content_Types].xml": contentTypes("application/vnd.ms-word.document.macroEnabled.main+xml"), "word/document.xml": "<w/>"})
	vba := makeZip(t, map[string]string{"[Content_Types].xml": contentTypes(officeMain[MIMEDocx]), "word/vbaProject.bin": "macro"})
	xlsxAsDocx := makeZip(t, map[string]string{"[Content_Types].xml": contentTypes(officeMain[MIMEXlsx])})
	keyZip := makeZip(t, map[string]string{"notes/readme.txt": "hi", ".ssh/id_ed25519": "-----BEGIN OPENSSH PRIVATE KEY-----"})
	envZip := makeZip(t, map[string]string{"deploy/.env.production": "A=1"})
	climbing := makeZip(t, map[string]string{"../escape.txt": "x"})
	cases := map[string]struct {
		name string
		data []byte
		err  error
	}{
		"damaged ogg page":       {"memo.ogg", flipped, ErrBadAudio},
		"ogg cut short":          {"memo.ogg", cut, ErrBadAudio},
		"ogg without OpusTags":   {"memo.opus", noTags, ErrBadAudio},
		"ogg that is not opus":   {"memo.ogg", []byte("OggS\x00\x02rest of a vorbis file"), ErrBadAudio},
		"text named ogg":         {"memo.ogg", []byte("hello"), ErrUnsupported},
		"mp3 with one frame":     {"song.mp3", makeMP3(1, false), ErrBadAudio},
		"mp3 with junk after":    {"song.mp3", append(makeMP3(10, false), "junk after the frames"...), ErrBadAudio},
		"video named m4a":        {"clip.m4a", makeM4A("vide", 5), ErrBadAudio},
		"m4a without length":     {"clip.m4a", makeM4A("soun", 0), ErrBadAudio},
		"docm renamed docx":      {"letter.docx", docm, ErrMacro},
		"docx with vba part":     {"letter.docx", vba, ErrMacro},
		"xlsx renamed docx":      {"letter.docx", xlsxAsDocx, ErrUnsupported},
		"zip named docx":         {"letter.docx", makeZip(t, map[string]string{"notes/readme.txt": "x"}), ErrUnsupported},
		"docm extension":         {"letter.docm", docm, ErrUnsupported},
		"zip holding a key":      {"bundle.zip", keyZip, ErrSecret},
		"zip holding an env":     {"bundle.zip", envZip, ErrSecret},
		"zip climbing out":       {"bundle.zip", climbing, ErrUnsupported},
		"damaged zip":            {"bundle.zip", []byte("PK\x03\x04 not really"), ErrUnsupported},
		"binary csv":             {"table.csv", []byte("a,\x00b"), ErrUnsupported},
		"too large office":       {"letter.docx", bytes.Repeat([]byte("a"), MaxFileBytes+1), ErrTooLarge},
		"key pasted in csv":      {"table.csv", []byte("-----BEGIN RSA PRIVATE KEY-----\n"), ErrSecret},
		"mp3 named ogg":          {"memo.ogg", makeMP3(10, false), ErrUnsupported},
		"ogg named mp3":          {"song.mp3", opus, ErrUnsupported},
		"opus named m4a":         {"song.m4a", opus, ErrUnsupported},
		"m4a with mp4 extension": {"song.mp4", makeM4A("soun", 5), nil}, // an MP4 file stays a video file, as before
	}
	for what, c := range cases {
		_, err := Freeze(c.name, c.data)
		if !errors.Is(err, c.err) || (c.err == nil) != (err == nil) {
			t.Errorf("%s: got %v, want %v", what, err, c.err)
		}
	}
}

func TestAudioLength(t *testing.T) {
	a, err := Audio(MIMEVoice, makeOpus(3))
	if err != nil || !a.Voice || a.Seconds != 3 || len(a.Waveform) != 64 {
		t.Fatalf("voice: %+v %v", a, err)
	}
	if a.Waveform[63] != 100 || a.Waveform[0] >= a.Waveform[63] {
		t.Fatalf("waveform does not follow packet sizes: %v", a.Waveform)
	}
	if a, err := Audio(MIMEVoice, makeOpus(0.4)); err != nil || a.Seconds != 1 {
		t.Fatalf("short voice: %+v %v", a, err) // less than a second counts as one
	}
	// 100 frames of 1152 samples at 44.1 kHz: 2.6 s
	if a, err := Audio(MIMEMP3, makeMP3(100, true)); err != nil || a.Voice || a.Seconds != 3 || a.Waveform != nil {
		t.Fatalf("mp3: %+v %v", a, err)
	}
	if a, err := Audio(MIMEM4A, makeM4A("soun", 61)); err != nil || a.Voice || a.Seconds != 61 {
		t.Fatalf("m4a: %+v %v", a, err)
	}
	if _, err := Audio("audio/wav", []byte("RIFF")); !errors.Is(err, ErrBadAudio) {
		t.Fatalf("unknown audio type: %v", err)
	}
}

func TestImageMeta(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 400, 200))
	for y := range 200 {
		for x := range 400 {
			src.Set(x, y, color.NRGBA{200, 10, 10, 255})
		}
	}
	src.Set(0, 0, color.NRGBA{0, 0, 0, 0}) // a transparent corner
	var pb, jb bytes.Buffer
	png.Encode(&pb, src)
	jpeg.Encode(&jb, src, nil)
	for name, data := range map[string][]byte{"png": pb.Bytes(), "jpeg": jb.Bytes()} {
		m, ok := Image(data)
		if !ok || m.Width != 400 || m.Height != 200 || len(m.Thumbnail) == 0 {
			t.Fatalf("%s: %+v %v", name, m, ok)
		}
		th, err := jpeg.Decode(bytes.NewReader(m.Thumbnail))
		if err != nil || th.Bounds().Dx() != ThumbSide || th.Bounds().Dy() != ThumbSide/2 {
			t.Fatalf("%s thumbnail: %v %v", name, th.Bounds(), err)
		}
		if r, _, _, _ := th.At(50, 25).RGBA(); r>>8 < 150 {
			t.Fatalf("%s thumbnail colour lost: %d", name, r>>8)
		}
	}
	if _, ok := Image([]byte("RIFF\x10\x00\x00\x00WEBPVP8 body")); ok {
		t.Fatal("webp decoded without a decoder")
	}
	// a huge declared size: the size is read, nothing is decoded
	var hb bytes.Buffer
	png.Encode(&hb, image.NewGray(image.Rect(0, 0, 8000, 6000)))
	if m, ok := Image(hb.Bytes()); !ok || m.Width != 8000 || m.Thumbnail != nil {
		t.Fatalf("large photo: %d %d %v", m.Width, m.Height, ok)
	}
}

// The Send card's picture: a JPEG of at most PreviewSide pixels on the long
// side and PreviewBytes, made from a photo of any accepted size; nothing for
// what cannot be decoded or is over the pixel limit.
func TestPreview(t *testing.T) {
	// a noisy photo of about 6 MB as PNG: far over the old 256 KiB limit
	src := image.NewNRGBA(image.Rect(0, 0, 2400, 900))
	seed := uint32(1)
	for i := range src.Pix {
		seed = seed*1664525 + 1013904223
		src.Pix[i] = byte(seed >> 24)
	}
	var pb, jb bytes.Buffer
	png.Encode(&pb, src)
	jpeg.Encode(&jb, src, &jpeg.Options{Quality: 95})
	for name, data := range map[string][]byte{"png": pb.Bytes(), "jpeg": jb.Bytes()} {
		if len(data) <= 256<<10 {
			t.Fatalf("%s: test photo too small (%d bytes)", name, len(data))
		}
		p, ok := Preview(data)
		if !ok || len(p) > PreviewBytes {
			t.Fatalf("%s: %v, %d bytes", name, ok, len(p))
		}
		im, err := jpeg.Decode(bytes.NewReader(p))
		if err != nil || im.Bounds().Dx() != PreviewSide || im.Bounds().Dy() != PreviewSide*900/2400 {
			t.Fatalf("%s preview: %v %v", name, im.Bounds(), err)
		}
	}
	// a small photo keeps its size
	var sb bytes.Buffer
	png.Encode(&sb, image.NewNRGBA(image.Rect(0, 0, 120, 80)))
	if p, ok := Preview(sb.Bytes()); !ok {
		t.Fatal("small photo: no preview")
	} else if im, _ := jpeg.Decode(bytes.NewReader(p)); im.Bounds().Dx() != 120 || im.Bounds().Dy() != 80 {
		t.Fatalf("small photo: %v", im.Bounds())
	}
	// over the pixel limit, WebP (no decoder), damaged, empty: nothing
	var hb bytes.Buffer
	png.Encode(&hb, image.NewGray(image.Rect(0, 0, 8000, 6000)))
	for name, data := range map[string][]byte{"huge": hb.Bytes(), "webp": []byte("RIFF\x10\x00\x00\x00WEBPVP8 body"),
		"damaged": append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 100)...), "empty": nil} {
		if _, ok := Preview(data); ok {
			t.Fatalf("%s: preview made", name)
		}
	}
}
