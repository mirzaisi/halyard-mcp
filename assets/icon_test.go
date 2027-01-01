package assets

// The icon is the logo (assets/logo.svg) drawn with the standard library:
// the logo is two filled shapes and one round-capped stroke, each made of
// lines and cubic curves, so a small sampler is enough. Compared first:
// srwiley/oksvg with rasterx and golang.org/x/image/vector would draw it
// too, but each is a new module (AGENTS.md allows a module only when
// DESIGN.md names it), and they would be used only here, at build time.

import (
	"bytes"
	"encoding/binary"
	"flag"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "write halyard.ico from logo.svg")

type pt struct{ x, y float64 }

// The logo's shapes, in its 128 x 128 view box. TestLogoShapes checks that
// logo.svg holds exactly these.
var (
	red    = color.NRGBA{0xE5, 0x38, 0x3B, 0xFF}
	blue   = color.NRGBA{0x2F, 0x7B, 0xE5, 0xFF}
	paths  = []string{"M58 10 L58 88 L14 88 C36 70 50 44 58 10 Z", "M70 24 C92 40 108 62 114 88 L70 88 Z", "M14 104 C32 118 50 118 64 106 C78 94 98 96 114 108"}
	fills  = []color.NRGBA{red, blue}
	stroke = 8.0
	sizes  = []int{16, 24, 32, 48, 64, 128, 256}
)

// flatten turns "M x y", "L x y", "C x1 y1 x2 y2 x y" and "Z" into points.
func flatten(t *testing.T, d string) []pt {
	f := strings.Fields(d)
	num := func(i int) float64 {
		v, err := strconv.ParseFloat(f[i], 64)
		if err != nil {
			t.Fatalf("path %q: %v", d, err)
		}
		return v
	}
	var out []pt
	for i := 0; i < len(f); {
		cmd := f[i][:1]
		f[i] = f[i][1:]
		switch cmd {
		case "M", "L":
			out = append(out, pt{num(i), num(i + 1)})
			i += 2
		case "C":
			p0 := out[len(out)-1]
			p1, p2, p3 := pt{num(i), num(i + 1)}, pt{num(i + 2), num(i + 3)}, pt{num(i + 4), num(i + 5)}
			for k := 1; k <= 64; k++ {
				s := float64(k) / 64
				u := 1 - s
				out = append(out, pt{u*u*u*p0.x + 3*u*u*s*p1.x + 3*u*s*s*p2.x + s*s*s*p3.x,
					u*u*u*p0.y + 3*u*u*s*p1.y + 3*u*s*s*p2.y + s*s*s*p3.y})
			}
			i += 6
		case "Z":
			i++
		default:
			t.Fatalf("path command %q", cmd)
		}
		if i < len(f) && f[i] == "" {
			i++
		}
	}
	return out
}

func inside(poly []pt, p pt) bool {
	in := false
	for i, j := 0, len(poly)-1; i < len(poly); j, i = i, i+1 {
		a, b := poly[i], poly[j]
		if (a.y > p.y) != (b.y > p.y) && p.x < (b.x-a.x)*(p.y-a.y)/(b.y-a.y)+a.x {
			in = !in
		}
	}
	return in
}

func nearLine(line []pt, p pt, r float64) bool {
	for i := 1; i < len(line); i++ {
		a, b := line[i-1], line[i]
		dx, dy := b.x-a.x, b.y-a.y
		s := ((p.x-a.x)*dx + (p.y-a.y)*dy) / (dx*dx + dy*dy)
		s = math.Max(0, math.Min(1, s))
		ex, ey := a.x+s*dx-p.x, a.y+s*dy-p.y
		if ex*ex+ey*ey <= r*r {
			return true
		}
	}
	return false
}

// draw renders the logo at n x n pixels, 4 x 4 samples per pixel.
func draw(t *testing.T, n int) *image.NRGBA {
	shapes := [][]pt{flatten(t, paths[0]), flatten(t, paths[1])}
	line := flatten(t, paths[2])
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	const ss = 4
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			var r, g, b, a float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					p := pt{(float64(x) + (float64(sx)+0.5)/ss) * 128 / float64(n), (float64(y) + (float64(sy)+0.5)/ss) * 128 / float64(n)}
					var c *color.NRGBA
					for i, s := range shapes {
						if inside(s, p) {
							c = &fills[i]
						}
					}
					if nearLine(line, p, stroke/2) {
						c = &blue
					}
					if c != nil {
						r, g, b, a = r+float64(c.R), g+float64(c.G), b+float64(c.B), a+1
					}
				}
			}
			if a > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(r/a + 0.5), uint8(g/a + 0.5), uint8(b/a + 0.5), uint8(a*255/ss/ss + 0.5)})
			}
		}
	}
	return img
}

// makeICO writes an ICO whose images are PNG files (Windows Vista and later).
func makeICO(t *testing.T) []byte {
	var pngs [][]byte
	for _, n := range sizes {
		var b bytes.Buffer
		if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&b, draw(t, n)); err != nil {
			t.Fatal(err)
		}
		pngs = append(pngs, b.Bytes())
	}
	var out bytes.Buffer
	le := func(v any) { _ = binary.Write(&out, binary.LittleEndian, v) }
	le(uint16(0))
	le(uint16(1))
	le(uint16(len(sizes)))
	off := 6 + 16*len(sizes)
	for i, n := range sizes {
		w := uint8(n)
		if n == 256 {
			w = 0
		}
		out.Write([]byte{w, w, 0, 0})
		le(uint16(1))
		le(uint16(32))
		le(uint32(len(pngs[i])))
		le(uint32(off))
		off += len(pngs[i])
	}
	for _, p := range pngs {
		out.Write(p)
	}
	return out.Bytes()
}

func TestLogoShapes(t *testing.T) {
	svg := string(LogoSVG)
	for _, d := range paths {
		if !strings.Contains(svg, `d="`+d+`"`) {
			t.Errorf("logo.svg does not hold the path %q the icon draws", d)
		}
	}
	for _, c := range []string{`fill="#E5383B"`, `fill="#2F7BE5"`, `stroke="#2F7BE5" stroke-width="8" stroke-linecap="round"`} {
		if !strings.Contains(svg, c) {
			t.Errorf("logo.svg lacks %s", c)
		}
	}
	if n := strings.Count(svg, "<path"); n != len(paths) {
		t.Errorf("logo.svg has %d paths, the icon draws %d", n, len(paths))
	}
}

// The committed icon is exactly the logo drawn at every size.
func TestIconIsTheLogo(t *testing.T) {
	want := makeICO(t)
	if *update {
		if err := os.WriteFile("halyard.ico", want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if !bytes.Equal(Icon, want) {
		t.Fatal("halyard.ico is not the logo drawn from logo.svg: run go test ./assets -update")
	}
	if len(Icon) < 6 || string(Icon[:4]) != "\x00\x00\x01\x00" || int(binary.LittleEndian.Uint16(Icon[4:])) != len(sizes) {
		t.Fatal("not an ICO with every size")
	}
	// The 256 image keeps the logo's colours: a red pixel in the left sail,
	// a blue one in the right sail and the rope, and a clear corner.
	img := draw(t, 256)
	for _, c := range []struct {
		x, y int
		want color.NRGBA
	}{{100, 140, red}, {180, 150, blue}, {128, 214, blue}, {2, 2, color.NRGBA{}}} {
		if got := img.NRGBAAt(c.x, c.y); got != c.want {
			t.Errorf("pixel %d,%d: %v, want %v", c.x, c.y, got, c.want)
		}
	}
}
