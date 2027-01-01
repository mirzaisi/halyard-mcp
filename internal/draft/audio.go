package draft

// Reading the length of an audio attachment with small own code, so that a
// voice message goes out with its real length and a damaged file is refused
// before anyone approves it. Nothing is decoded or converted: the bytes that
// are approved are the bytes that are sent.
//
// Compared before writing it: pion/webrtc's oggreader (reads Ogg pages but
// pulls in the WebRTC module), abema/go-mp4 (a full MP4 box library) and
// tcolgate/mp3 (frame reader). Each would add a module for a few dozen lines
// of header reading, which the job that added voice messages ruled out.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
)

// MIME types of the audio attachments.
const (
	MIMEVoice = "audio/ogg; codecs=opus" // sent as a voice message (PTT)
	MIMEMP3   = "audio/mpeg"
	MIMEM4A   = "audio/mp4"
)

// ErrBadAudio: the file says it is audio but its structure is damaged or
// not the kind its extension names.
var ErrBadAudio = errors.New("this audio file is damaged or not the kind its extension says; voice messages must be Ogg/Opus (.ogg, .opus), audio files .mp3 or .m4a")

// MaxAudioSeconds caps the length a file may claim (a day).
const MaxAudioSeconds = 24 * 60 * 60

// AudioInfo is what is known about an audio attachment.
type AudioInfo struct {
	// Seconds is the length, rounded to the nearest second, at least 1.
	Seconds int
	// Voice: an Ogg/Opus file, sent as a voice message.
	Voice bool
	// Waveform is 64 levels from 0 to 100 for a voice message's bars. It is
	// drawn from the sizes of the Opus packets, which follow loudness in
	// most recordings (a constant-bitrate file gives flat bars); nil when
	// not a voice message.
	Waveform []byte
}

// IsAudio reports whether mime is one of the audio types Freeze accepts.
func IsAudio(mime string) bool { return mime == MIMEVoice || mime == MIMEMP3 || mime == MIMEM4A }

// Audio reads the length of an audio attachment of the given MIME type.
func Audio(mime string, data []byte) (AudioInfo, error) {
	var sec float64
	var err error
	var info AudioInfo
	switch mime {
	case MIMEVoice:
		var packets []int
		sec, packets, err = oggOpus(data)
		info.Voice = true
		if err == nil {
			info.Waveform = waveform(packets)
		}
	case MIMEMP3:
		sec, err = mp3Seconds(data)
	case MIMEM4A:
		sec, err = m4aSeconds(data)
	default:
		return AudioInfo{}, ErrBadAudio
	}
	if err != nil || math.IsNaN(sec) || sec <= 0 || sec > MaxAudioSeconds {
		return AudioInfo{}, ErrBadAudio
	}
	info.Seconds = max(1, int(math.Round(sec)))
	return info, nil
}

// ---------- Ogg/Opus (RFC 3533, RFC 7845) ----------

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

func oggChecksum(page []byte) uint32 {
	var c uint32
	for i, b := range page {
		if i >= 22 && i < 26 { // the checksum field counts as zero
			b = 0
		}
		c = c<<8 ^ oggCRC[byte(c>>24)^b]
	}
	return c
}

// oggOpus checks that data is one complete Ogg stream of Opus audio and
// returns its length in seconds and the sizes of its audio packets.
func oggOpus(data []byte) (float64, []int, error) {
	var (
		serial   uint32
		seq      uint32
		packets  [][]byte // the first two packets (OpusHead, OpusTags)
		sizes    []int    // sizes of the audio packets
		cur      []byte
		curLen   int
		npackets int
		granule  int64 = -1
		preSkip  int
	)
	for pos, page := 0, 0; pos < len(data); page++ {
		if len(data)-pos < 27 || string(data[pos:pos+4]) != "OggS" || data[pos+4] != 0 {
			return 0, nil, ErrBadAudio
		}
		h := data[pos:]
		flags := h[5]
		g := int64(binary.LittleEndian.Uint64(h[6:14]))
		s := binary.LittleEndian.Uint32(h[14:18])
		n := binary.LittleEndian.Uint32(h[18:22])
		nseg := int(h[26])
		if len(h) < 27+nseg {
			return 0, nil, ErrBadAudio
		}
		body := 0
		for _, l := range h[27 : 27+nseg] {
			body += int(l)
		}
		end := 27 + nseg + body
		if len(h) < end || binary.LittleEndian.Uint32(h[22:26]) != oggChecksum(h[:end]) {
			return 0, nil, ErrBadAudio
		}
		switch {
		case page == 0:
			if flags&0x02 == 0 || flags&0x01 != 0 { // must begin the stream
				return 0, nil, ErrBadAudio
			}
			serial, seq = s, n
		case s != serial || n != seq+1 || flags&0x02 != 0:
			return 0, nil, ErrBadAudio // another stream, a missing page or a second start
		default:
			seq = n
		}
		if page > 0 && (flags&0x01 != 0) != (curLen > 0) {
			// a page is marked "continued" exactly when the packet before it is unfinished
			return 0, nil, ErrBadAudio
		}
		off := 27 + nseg
		for _, l := range h[27 : 27+nseg] {
			if npackets < 2 {
				cur = append(cur, h[off:off+int(l)]...)
			}
			curLen += int(l)
			off += int(l)
			if l < 255 { // the packet ends here
				if npackets < 2 {
					packets = append(packets, cur)
				} else {
					sizes = append(sizes, curLen)
				}
				npackets++
				cur, curLen = nil, 0
			}
		}
		if g != -1 {
			if g < granule && granule != -1 {
				return 0, nil, ErrBadAudio
			}
			granule = g
		}
		if page == 0 {
			// RFC 7845: the first page holds exactly the identification header
			if npackets != 1 || curLen != 0 || g != 0 {
				return 0, nil, ErrBadAudio
			}
			id := packets[0]
			if len(id) < 19 || string(id[:8]) != "OpusHead" || id[8]>>4 != 0 || id[9] == 0 {
				return 0, nil, ErrBadAudio
			}
			preSkip = int(binary.LittleEndian.Uint16(id[10:12]))
		}
		pos += end
		if flags&0x04 != 0 && pos != len(data) { // nothing after the end of the stream
			return 0, nil, ErrBadAudio
		}
	}
	if npackets < 3 || curLen != 0 || len(packets) < 2 || !bytes.HasPrefix(packets[1], []byte("OpusTags")) || granule <= int64(preSkip) {
		return 0, nil, ErrBadAudio
	}
	return float64(granule-int64(preSkip)) / 48000, sizes, nil
}

// waveform turns packet sizes into 64 levels from 0 to 100.
func waveform(sizes []int) []byte {
	const bars = 64
	out := make([]byte, bars)
	if len(sizes) == 0 {
		return out
	}
	avg := make([]float64, bars)
	top := 0.0
	for i := range bars {
		from, to := i*len(sizes)/bars, (i+1)*len(sizes)/bars
		if to <= from {
			to = from + 1
		}
		sum := 0
		for _, s := range sizes[from:min(to, len(sizes))] {
			sum += s
		}
		avg[i] = float64(sum) / float64(to-from)
		top = max(top, avg[i])
	}
	for i, a := range avg {
		if top > 0 {
			out[i] = byte(math.Round(a / top * 100))
		}
	}
	return out
}

// ---------- MP3 (MPEG-1/2/2.5 Layer III) ----------

var (
	mp3Rates1 = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	mp3Rates2 = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
	mp3Hz     = map[int][3]int{3: {44100, 48000, 32000}, 2: {22050, 24000, 16000}, 0: {11025, 12000, 8000}}
)

// mp3Frame reads the frame header at b: its length, samples and rate.
func mp3Frame(b []byte) (size, samples, hz int, ok bool) {
	if len(b) < 4 || b[0] != 0xff || b[1]&0xe0 != 0xe0 {
		return 0, 0, 0, false
	}
	ver, layer := int(b[1]>>3&3), int(b[1]>>1&3)
	bi, si, pad := int(b[2]>>4), int(b[2]>>2&3), int(b[2]>>1&1)
	if ver == 1 || layer != 1 || bi == 0 || bi == 15 || si == 3 {
		return 0, 0, 0, false
	}
	hz = mp3Hz[ver][si]
	if ver == 3 {
		return 144000*mp3Rates1[bi]/hz + pad, 1152, hz, true
	}
	return 72000*mp3Rates2[bi]/hz + pad, 576, hz, true
}

// mp3Seconds walks every frame of an MP3 file (after an optional ID3v2 tag,
// before an optional ID3v1 or APE tag) and adds up their samples.
func mp3Seconds(data []byte) (float64, error) {
	pos := 0
	if len(data) >= 10 && string(data[:3]) == "ID3" {
		if data[6]|data[7]|data[8]|data[9] >= 0x80 {
			return 0, ErrBadAudio
		}
		size := int(data[6])<<21 | int(data[7])<<14 | int(data[8])<<7 | int(data[9])
		pos = 10 + size
		if data[5]&0x10 != 0 {
			pos += 10
		}
	}
	frames, total, hz := 0, 0.0, 0
	for pos < len(data) {
		size, samples, rate, ok := mp3Frame(data[pos:])
		if !ok || pos+size > len(data) {
			break
		}
		if hz == 0 {
			hz = rate
		} else if rate != hz {
			return 0, ErrBadAudio
		}
		total += float64(samples) / float64(rate)
		frames++
		pos += size
	}
	rest := data[min(pos, len(data)):]
	switch {
	case frames < 2:
		return 0, ErrBadAudio
	case len(rest) == 0, len(rest) == 128 && string(rest[:3]) == "TAG", bytes.HasPrefix(rest, []byte("APETAGEX")),
		len(bytes.Trim(rest, "\x00")) == 0:
	default:
		return 0, ErrBadAudio
	}
	return total, nil
}

// ---------- M4A (MPEG-4 audio) ----------

// box is one MPEG-4 box: its type and payload.
type box struct {
	typ  string
	body []byte
}

// boxes splits b into boxes that must fill it exactly.
func boxes(b []byte) ([]box, bool) {
	var out []box
	for len(b) > 0 {
		if len(b) < 8 {
			return nil, false
		}
		size, head := uint64(binary.BigEndian.Uint32(b)), 8
		switch size {
		case 0:
			size = uint64(len(b))
		case 1:
			if len(b) < 16 {
				return nil, false
			}
			size, head = binary.BigEndian.Uint64(b[8:]), 16
		}
		if size < uint64(head) || size > uint64(len(b)) {
			return nil, false
		}
		out = append(out, box{string(b[4:8]), b[head:size]})
		b = b[size:]
	}
	return out, true
}

func child(bs []box, typ string) (box, bool) {
	for _, b := range bs {
		if b.typ == typ {
			return b, true
		}
	}
	return box{}, false
}

// m4aSeconds reads the length from the movie header and checks that the
// file holds sound and no video track.
func m4aSeconds(data []byte) (float64, error) {
	top, ok := boxes(data)
	if !ok || len(top) == 0 || top[0].typ != "ftyp" || len(top[0].body) < 8 {
		return 0, ErrBadAudio
	}
	moov, ok := child(top, "moov")
	if !ok {
		return 0, ErrBadAudio
	}
	if _, ok := child(top, "mdat"); !ok {
		return 0, ErrBadAudio
	}
	inner, ok := boxes(moov.body)
	if !ok {
		return 0, ErrBadAudio
	}
	mvhd, ok := child(inner, "mvhd")
	if !ok || len(mvhd.body) < 20 {
		return 0, ErrBadAudio
	}
	var scale, dur uint64
	switch mvhd.body[0] {
	case 0:
		scale, dur = uint64(binary.BigEndian.Uint32(mvhd.body[12:])), uint64(binary.BigEndian.Uint32(mvhd.body[16:]))
	case 1:
		if len(mvhd.body) < 32 {
			return 0, ErrBadAudio
		}
		scale, dur = uint64(binary.BigEndian.Uint32(mvhd.body[20:])), binary.BigEndian.Uint64(mvhd.body[24:])
	default:
		return 0, ErrBadAudio
	}
	if scale == 0 {
		return 0, ErrBadAudio
	}
	sound := false
	for _, t := range inner {
		if t.typ != "trak" {
			continue
		}
		tb, ok := boxes(t.body)
		if !ok {
			return 0, ErrBadAudio
		}
		mdia, ok := child(tb, "mdia")
		if !ok {
			return 0, ErrBadAudio
		}
		mb, ok := boxes(mdia.body)
		if !ok {
			return 0, ErrBadAudio
		}
		hdlr, ok := child(mb, "hdlr")
		if !ok || len(hdlr.body) < 12 {
			return 0, ErrBadAudio
		}
		switch string(hdlr.body[8:12]) {
		case "soun":
			sound = true
		case "vide":
			return 0, ErrBadAudio // a video renamed .m4a
		}
	}
	if !sound {
		return 0, ErrBadAudio
	}
	return float64(dur) / float64(scale), nil
}
