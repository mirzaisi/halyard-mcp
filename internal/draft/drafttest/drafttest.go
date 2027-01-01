// Package drafttest makes small made-up media files for tests: an Ogg/Opus
// voice message, MP3 and M4A audio, office files and ZIP archives. Nothing
// here is real audio; the files only have the structure the checks read.
package drafttest

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"sort"
)

var oggCRC = func() (t [256]uint32) {
	for i := range t {
		r := uint32(i) << 24
		for range 8 {
			if r&0x80000000 != 0 {
				r = r<<1 ^ 0x04c11db7
			} else {
				r <<= 1
			}
		}
		t[i] = r
	}
	return
}()

// OggPage builds one Ogg page of stream 0x5eed with the given segment table
// and body, its checksum filled in.
func OggPage(flags byte, granule int64, seq uint32, segs []byte, body []byte) []byte {
	h := []byte("OggS\x00")
	h = append(h, flags)
	h = binary.LittleEndian.AppendUint64(h, uint64(granule))
	h = binary.LittleEndian.AppendUint32(h, 0x5eed)
	h = binary.LittleEndian.AppendUint32(h, seq)
	h = append(h, 0, 0, 0, 0, byte(len(segs)))
	h = append(h, segs...)
	h = append(h, body...)
	var c uint32
	for _, b := range h {
		c = c<<8 ^ oggCRC[byte(c>>24)^b]
	}
	binary.LittleEndian.PutUint32(h[22:], c)
	return h
}

// lacing returns the segment table of one whole packet of n bytes.
func lacing(n int) []byte {
	var s []byte
	for n >= 255 {
		s = append(s, 255)
		n -= 255
	}
	return append(s, byte(n))
}

// Opus makes an Ogg/Opus file of the given length with 20 ms packets of
// growing size (so its waveform rises).
func Opus(seconds float64) []byte {
	head := []byte("OpusHead\x01\x01")
	head = binary.LittleEndian.AppendUint16(head, 312) // pre-skip
	head = binary.LittleEndian.AppendUint32(head, 48000)
	head = append(head, 0, 0, 0)
	tags := []byte("OpusTags\x04\x00\x00\x00test\x00\x00\x00\x00")
	out := OggPage(0x02, 0, 0, lacing(len(head)), head)
	out = append(out, OggPage(0, 0, 1, lacing(len(tags)), tags)...)
	frames := int(seconds * 50)
	var segs, body []byte
	seq := uint32(2)
	for i := range frames {
		p := bytes.Repeat([]byte{byte(i)}, 10+i%200)
		segs = append(segs, lacing(len(p))...)
		body = append(body, p...)
		last := i == frames-1
		if len(segs) > 200 || last {
			flags := byte(0)
			if last {
				flags = 0x04
			}
			out = append(out, OggPage(flags, int64(i+1)*960+312, seq, segs, body)...)
			seq++
			segs, body = nil, nil
		}
	}
	return out
}

// MP3 makes n MPEG-1 Layer III frames at 128 kbit/s, 44.1 kHz (each 1152
// samples), after a small ID3v2 tag when id3 is set.
func MP3(n int, id3 bool) []byte {
	var out []byte
	if id3 {
		out = append(out, "ID3\x03\x00\x00\x00\x00\x00\x05abcde"...)
	}
	for range n {
		f := make([]byte, 417) // 144000*128/44100
		copy(f, []byte{0xff, 0xfb, 0x90, 0x64})
		out = append(out, f...)
	}
	return out
}

func mp4Box(typ string, body ...[]byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(8+len(bytes.Join(body, nil))))
	b = append(b, typ...)
	return append(b, bytes.Join(body, nil)...)
}

// M4A makes an MPEG-4 file with one track of the handler kind ("soun" or
// "vide") and the given length.
func M4A(handler string, seconds uint32) []byte {
	mvhd := make([]byte, 100)
	binary.BigEndian.PutUint32(mvhd[12:], 1000)
	binary.BigEndian.PutUint32(mvhd[16:], seconds*1000)
	hdlr := append(make([]byte, 8), handler...)
	hdlr = append(hdlr, make([]byte, 13)...)
	trak := mp4Box("trak", mp4Box("mdia", mp4Box("hdlr", hdlr)))
	return bytes.Join([][]byte{mp4Box("ftyp", []byte("M4A \x00\x00\x00\x00isomM4A ")), mp4Box("moov", mp4Box("mvhd", mvhd), trak),
		mp4Box("mdat", []byte("audio data"))}, nil)
}

// Zip makes a ZIP file with the named parts, in name order.
func Zip(parts map[string]string) []byte {
	names := make([]string, 0, len(parts))
	for n := range parts {
		names = append(names, n)
	}
	sort.Strings(names)
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, n := range names {
		w, err := z.Create(n)
		if err != nil {
			panic(err)
		}
		w.Write([]byte(parts[n]))
	}
	if err := z.Close(); err != nil {
		panic(err)
	}
	return b.Bytes()
}

// ContentTypes is a [Content_Types].xml naming main as the main part's type.
func ContentTypes(main string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="xml" ContentType="application/xml"/><Override PartName="/main.xml" ContentType="` + main + `"/></Types>`
}

// Docx is a minimal Word document without macros.
func Docx() []byte {
	return Zip(map[string]string{"[Content_Types].xml": ContentTypes("application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"),
		"word/document.xml": "<w/>"})
}
