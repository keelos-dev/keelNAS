package nas

// Smaller versions of photos for keelView (GET /view/v1/thumb, docs/17 §5): a JPEG of at most
// about N pixels on the long side, turned upright. Made with Go's own decoders (JPEG, PNG,
// GIF, and WebP, TIFF, BMP from golang.org/x/image); HEIC cannot be decoded here and answers
// 415, the device then reads the whole file. What was made is kept on the system disk
// (viewRT.cacheDir, at most viewCacheMax): a cache, never in a share, lost with an upgrade.

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const (
	viewCacheMax     = 2 << 30   // bytes of kept thumbnails; over it the oldest go (viewCacheSweep)
	viewMaxPixels    = 150 << 20 // a larger picture is not decoded (415)
	viewMaxGeneric   = 64 << 20  // the same for pictures that are not YCbCr JPEGs (they need 4 bytes a pixel)
	viewThumbsAtOnce = 2
	viewJPEGQuality  = 82
)

// viewSizes: the sizes that are made; a request gets the smallest one that is not smaller
// than what it asked for.
var viewSizes = []int{400, 1280, 2048, 3000}

func viewSize(n int) int {
	for _, s := range viewSizes {
		if n <= s {
			return s
		}
	}
	return viewSizes[len(viewSizes)-1]
}

// GET /view/v1/thumb?path=P&size=N
func (s *Server) viewThumb(w http.ResponseWriter, r *http.Request, d ViewDevice, root *os.Root) {
	q := r.URL.Query()
	f, fi, rel, ok := viewOpenPhoto(root, q.Get("path"))
	if !ok {
		viewErr(w, http.StatusNotFound, "not_found", "no such photo")
		return
	}
	defer f.Close()
	n, _ := strconv.Atoi(q.Get("size"))
	if n <= 0 {
		n = viewSizes[0]
	}
	n = viewSize(n)
	if e := viewExt(rel); e == "heic" || e == "heif" {
		viewErr(w, http.StatusUnsupportedMediaType, "unsupported", "no smaller version of this kind of file")
		return
	}
	send := func(b []byte) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.Write(b)
	}
	s.view.mu.Lock()
	dir := s.view.cacheDir
	if s.view.thumbs == nil {
		s.view.thumbs = make(chan struct{}, viewThumbsAtOnce)
	}
	slots := s.view.thumbs
	s.view.mu.Unlock()
	var cached string
	if dir != "" {
		sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%d\x00%d\x00%d", d.Dataset, d.Path, rel, fi.Size(), fi.ModTime().UnixNano(), n))
		h := hex.EncodeToString(sum[:])
		cached = filepath.Join(dir, h[:2], h[2:]+".jpg")
		if b, err := os.ReadFile(cached); err == nil {
			send(b)
			return
		}
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-r.Context().Done():
		return
	}
	b, err := makeThumb(f, n)
	if err != nil {
		viewErr(w, http.StatusUnsupportedMediaType, "unsupported", "no smaller version of this file: "+err.Error())
		return
	}
	if cached != "" {
		if err := os.MkdirAll(filepath.Dir(cached), 0o700); err == nil {
			tmp := cached + ".tmp" + strconv.Itoa(os.Getpid())
			if os.WriteFile(tmp, b, 0o600) == nil {
				os.Rename(tmp, cached)
			}
		}
	}
	send(b)
}

// makeThumb reads a picture and returns it as a JPEG of at most max pixels on the long side,
// upright. A picture that is smaller already is not enlarged.
func makeThumb(f io.ReadSeeker, max int) ([]byte, error) {
	cfg, kind, err := image.DecodeConfig(f)
	if err != nil {
		return nil, err
	}
	px := int64(cfg.Width) * int64(cfg.Height)
	if cfg.Width <= 0 || cfg.Height <= 0 || px > viewMaxPixels {
		return nil, fmt.Errorf("%d x %d pixels is too large", cfg.Width, cfg.Height)
	}
	if cfg.ColorModel != color.YCbCrModel && px > viewMaxGeneric {
		return nil, fmt.Errorf("%d x %d pixels is too large", cfg.Width, cfg.Height)
	}
	orient := 1
	if kind == "jpeg" {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		orient = jpegOrientation(f)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	m := turn(shrink(src, max), orient)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, m, &jpeg.Options{Quality: viewJPEGQuality}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// shrink returns src as RGBA with its long side at most max: whole blocks of k x k pixels are
// averaged first (cheap, and no aliasing), the rest (less than 2x) is interpolated.
func shrink(src image.Image, max int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	long := w
	if h > long {
		long = h
	}
	k := 1
	for long/(k+1) >= max {
		k++
	}
	var m *image.RGBA
	if y, ok := src.(*image.YCbCr); ok && k > 1 {
		m = boxYCbCr(y, k)
	} else {
		m = image.NewRGBA(image.Rect(0, 0, w, h))
		// transparent parts on white, not on black
		draw.Draw(m, m.Bounds(), image.White, image.Point{}, draw.Src)
		draw.Draw(m, m.Bounds(), src, b.Min, draw.Over)
		if k > 1 {
			m = boxRGBA(m, k)
		}
	}
	w, h = m.Bounds().Dx(), m.Bounds().Dy()
	long = w
	if h > long {
		long = h
	}
	if long <= max {
		return m
	}
	dw, dh := (w*max+long/2)/long, (h*max+long/2)/long
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), m, m.Bounds(), xdraw.Src, nil)
	return dst
}

// boxYCbCr averages k x k blocks of a decoded JPEG straight from its planes.
func boxYCbCr(m *image.YCbCr, k int) *image.RGBA {
	b := m.Bounds()
	w, h := b.Dx()/k, b.Dy()/k
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	n := uint32(k * k)
	for oy := 0; oy < h; oy++ {
		row := dst.Pix[oy*dst.Stride:]
		for ox := 0; ox < w; ox++ {
			var ys, cbs, crs uint32
			x0, y0 := b.Min.X+ox*k, b.Min.Y+oy*k
			for dy := 0; dy < k; dy++ {
				yi := m.YOffset(x0, y0+dy)
				for dx := 0; dx < k; dx++ {
					ys += uint32(m.Y[yi+dx])
					ci := m.COffset(x0+dx, y0+dy)
					cbs += uint32(m.Cb[ci])
					crs += uint32(m.Cr[ci])
				}
			}
			r, g, bl := color.YCbCrToRGB(uint8((ys+n/2)/n), uint8((cbs+n/2)/n), uint8((crs+n/2)/n))
			row[ox*4], row[ox*4+1], row[ox*4+2], row[ox*4+3] = r, g, bl, 255
		}
	}
	return dst
}

// boxRGBA averages k x k blocks of an opaque RGBA picture.
func boxRGBA(m *image.RGBA, k int) *image.RGBA {
	w, h := m.Bounds().Dx()/k, m.Bounds().Dy()/k
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	n := uint32(k * k)
	for oy := 0; oy < h; oy++ {
		for ox := 0; ox < w; ox++ {
			var r, g, b uint32
			for dy := 0; dy < k; dy++ {
				p := m.Pix[(oy*k+dy)*m.Stride+ox*k*4:]
				for dx := 0; dx < k; dx++ {
					r += uint32(p[dx*4])
					g += uint32(p[dx*4+1])
					b += uint32(p[dx*4+2])
				}
			}
			o := dst.Pix[oy*dst.Stride+ox*4:]
			o[0], o[1], o[2], o[3] = uint8((r+n/2)/n), uint8((g+n/2)/n), uint8((b+n/2)/n), 255
		}
	}
	return dst
}

// turn applies an EXIF orientation (1 to 8) to a picture, so that it shows upright.
func turn(m *image.RGBA, o int) *image.RGBA {
	if o < 2 || o > 8 {
		return m
	}
	w, h := m.Bounds().Dx(), m.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2: // mirrored left to right
				dx, dy = w-1-x, y
			case 3: // upside down
				dx, dy = w-1-x, h-1-y
			case 4: // mirrored top to bottom
				dx, dy = x, h-1-y
			case 5: // transposed
				dx, dy = y, x
			case 6: // to be turned 90 degrees clockwise
				dx, dy = h-1-y, x
			case 7: // transversed
				dx, dy = h-1-y, w-1-x
			case 8: // to be turned 90 degrees counter-clockwise
				dx, dy = y, w-1-x
			}
			copy(dst.Pix[dy*dst.Stride+dx*4:dy*dst.Stride+dx*4+4], m.Pix[y*m.Stride+x*4:y*m.Stride+x*4+4])
		}
	}
	return dst
}

// jpegOrientation finds the EXIF orientation in a JPEG's first segments; 1 when there is none.
func jpegOrientation(r io.Reader) int {
	buf := make([]byte, 256<<10)
	n, _ := io.ReadFull(r, buf)
	buf = buf[:n]
	if len(buf) < 4 || buf[0] != 0xff || buf[1] != 0xd8 {
		return 1
	}
	for p := 2; p+4 <= len(buf); {
		if buf[p] != 0xff {
			return 1
		}
		mk := buf[p+1]
		if mk == 0xda || mk == 0xd9 { // the picture's data begins: no EXIF before it
			return 1
		}
		l := int(binary.BigEndian.Uint16(buf[p+2:]))
		if l < 2 || p+2+l > len(buf) {
			return 1
		}
		seg := buf[p+4 : p+2+l]
		if mk == 0xe1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		p += 2 + l
	}
	return 1
}

func tiffOrientation(t []byte) int {
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	off := int(bo.Uint32(t[4:]))
	if off < 8 || off+2 > len(t) {
		return 1
	}
	cnt := int(bo.Uint16(t[off:]))
	for i := 0; i < cnt; i++ {
		e := off + 2 + i*12
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:]) == 0x0112 {
			if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// viewCacheSweep keeps the kept thumbnails under viewCacheMax: over it, the oldest go until
// four fifths are left. Run from Tick once an hour.
func (s *Server) viewCacheSweep(max int64) {
	s.view.mu.Lock()
	dir := s.view.cacheDir
	s.view.mu.Unlock()
	if dir == "" {
		return
	}
	type ent struct {
		path  string
		size  int64
		mtime int64
	}
	var all []ent
	var total int64
	filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() {
			return nil
		}
		if fi, err := de.Info(); err == nil {
			all = append(all, ent{p, fi.Size(), fi.ModTime().UnixNano()})
			total += fi.Size()
		}
		return nil
	})
	if total <= max {
		return
	}
	sort.Slice(all, func(i, j int) bool { return all[i].mtime < all[j].mtime })
	n := 0
	for _, e := range all {
		if total <= max/5*4 {
			break
		}
		if os.Remove(e.path) == nil {
			total -= e.size
			n++
		}
	}
	s.Log.Printf("view: %d kept thumbnails removed, %d MiB left", n, total>>20)
}
