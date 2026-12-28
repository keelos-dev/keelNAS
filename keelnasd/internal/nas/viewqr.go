package nas

import (
	"strconv"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

// qrSVG draws text as a QR code: an SVG picture of black modules on white, quiet zone
// included, that scales to whatever size the page gives it.
func qrSVG(text string) (string, error) {
	q, err := qrcode.New(text, qrcode.Medium)
	if err != nil {
		return "", err
	}
	bm := q.Bitmap()
	n := len(bm)
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ` + strconv.Itoa(n) + ` ` + strconv.Itoa(n) +
		`" shape-rendering="crispEdges"><rect width="100%" height="100%" fill="#fff"/><path fill="#000" d="`)
	for y, row := range bm {
		for x := 0; x < n; x++ {
			if !row[x] {
				continue
			}
			x0 := x
			for x+1 < n && row[x+1] {
				x++
			}
			b.WriteString("M" + strconv.Itoa(x0) + " " + strconv.Itoa(y) + "h" + strconv.Itoa(x-x0+1) + "v1h-" + strconv.Itoa(x-x0+1) + "z")
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}
