package auth

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"math/rand/v2"
)

const (
	captchaWidth  = 132
	captchaHeight = 44
)

func renderCaptchaPNG(code string) ([]byte, error) {
	bg := color.NRGBA{uint8(236 + rand.IntN(16)), uint8(236 + rand.IntN(16)), uint8(236 + rand.IntN(16)), 255}
	src := image.NewNRGBA(image.Rect(0, 0, captchaWidth, captchaHeight))
	draw.Draw(src, src.Rect, image.NewUniform(bg), image.Point{}, draw.Src)

	cell := float64(captchaWidth-16) / float64(len(code))
	for i := 0; i < len(code); i++ {
		g, ok := captchaGlyphs[code[i]]
		if !ok {
			continue
		}
		s := 3.6 + rand.Float64()*0.6
		shear := (rand.Float64() - 0.5) * 0.5
		x0 := 8 + float64(i)*cell + (cell-5*s)/2 + (rand.Float64()-0.5)*4
		y0 := (captchaHeight-7*s)/2 + (rand.Float64()-0.5)*6
		drawCaptchaGlyph(src, g, x0, y0, s, shear, captchaInk())
	}

	dst := image.NewNRGBA(src.Rect)
	ax, px, fx := 1+rand.Float64(), 30+rand.Float64()*20, rand.Float64()*2*math.Pi
	ay, py, fy := 1.5+rand.Float64()*1.5, 60+rand.Float64()*40, rand.Float64()*2*math.Pi
	for y := 0; y < captchaHeight; y++ {
		for x := 0; x < captchaWidth; x++ {
			sx := x + int(math.Round(ax*math.Sin(2*math.Pi*float64(y)/px+fx)))
			sy := y + int(math.Round(ay*math.Sin(2*math.Pi*float64(x)/py+fy)))
			if sx < 0 || sx >= captchaWidth || sy < 0 || sy >= captchaHeight {
				dst.SetNRGBA(x, y, bg)
				continue
			}
			dst.SetNRGBA(x, y, src.NRGBAAt(sx, sy))
		}
	}

	for range 2 {
		c := captchaInk()
		amp, period, phase := 3+rand.Float64()*6, 50+rand.Float64()*60, rand.Float64()*2*math.Pi
		mid := 12 + rand.Float64()*(captchaHeight-24)
		for x := 0; x < captchaWidth; x++ {
			captchaDot(dst, x, int(mid+amp*math.Sin(2*math.Pi*float64(x)/period+phase)), c)
		}
	}
	for range 120 {
		captchaDot(dst, rand.IntN(captchaWidth), rand.IntN(captchaHeight), color.NRGBA{uint8(rand.IntN(200)), uint8(rand.IntN(200)), uint8(rand.IntN(200)), 255})
	}

	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, dst); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func drawCaptchaGlyph(img *image.NRGBA, g [7]string, x0, y0, s, shear float64, c color.NRGBA) {
	h := 7 * s
	for y := int(y0) - 1; y <= int(y0+h)+1; y++ {
		gy := (float64(y) - y0) / s
		if gy < -1 || gy >= 8 {
			continue
		}
		offset := shear * (y0 + h/2 - float64(y))
		for x := int(x0+offset) - 2; x <= int(x0+offset+5*s)+2; x++ {
			gx := (float64(x) - x0 - offset) / s
			if gx < -1 || gx >= 6 {
				continue
			}
			if captchaSolid(g, gx, gy) {
				captchaDot(img, x, y, c)
			}
		}
	}
}

func captchaSolid(g [7]string, gx, gy float64) bool {
	const d = 0.3
	for _, p := range [][2]float64{{0, 0}, {-d, 0}, {d, 0}, {0, -d}, {0, d}} {
		x, y := gx+p[0], gy+p[1]
		if x >= 0 && x < 5 && y >= 0 && y < 7 && g[int(y)][int(x)] == '#' {
			return true
		}
	}
	return false
}

func captchaInk() color.NRGBA {
	return color.NRGBA{uint8(20 + rand.IntN(110)), uint8(20 + rand.IntN(110)), uint8(20 + rand.IntN(110)), 255}
}

func captchaDot(img *image.NRGBA, x, y int, c color.NRGBA) {
	if image.Pt(x, y).In(img.Rect) {
		img.SetNRGBA(x, y, c)
	}
}

var captchaGlyphs = map[byte][7]string{
	'2': {".###.", "#...#", "....#", "...#.", "..#..", ".#...", "#####"},
	'3': {"#####", "...#.", "..#..", "...#.", "....#", "#...#", ".###."},
	'4': {"...#.", "..##.", ".#.#.", "#..#.", "#####", "...#.", "...#."},
	'5': {"#####", "#....", "####.", "....#", "....#", "#...#", ".###."},
	'6': {"..##.", ".#...", "#....", "####.", "#...#", "#...#", ".###."},
	'7': {"#####", "....#", "...#.", "..#..", ".#...", ".#...", ".#..."},
	'8': {".###.", "#...#", "#...#", ".###.", "#...#", "#...#", ".###."},
	'9': {".###.", "#...#", "#...#", ".####", "....#", "...#.", ".##.."},
	'A': {".###.", "#...#", "#...#", "#####", "#...#", "#...#", "#...#"},
	'B': {"####.", "#...#", "#...#", "####.", "#...#", "#...#", "####."},
	'C': {".###.", "#...#", "#....", "#....", "#....", "#...#", ".###."},
	'D': {"###..", "#..#.", "#...#", "#...#", "#...#", "#..#.", "###.."},
	'E': {"#####", "#....", "#....", "####.", "#....", "#....", "#####"},
	'F': {"#####", "#....", "#....", "####.", "#....", "#....", "#...."},
	'G': {".###.", "#...#", "#....", "#.###", "#...#", "#...#", ".####"},
	'H': {"#...#", "#...#", "#...#", "#####", "#...#", "#...#", "#...#"},
	'J': {"..###", "...#.", "...#.", "...#.", "...#.", "#..#.", ".##.."},
	'K': {"#...#", "#..#.", "#.#..", "##...", "#.#..", "#..#.", "#...#"},
	'M': {"#...#", "##.##", "#.#.#", "#.#.#", "#...#", "#...#", "#...#"},
	'N': {"#...#", "#...#", "##..#", "#.#.#", "#..##", "#...#", "#...#"},
	'P': {"####.", "#...#", "#...#", "####.", "#....", "#....", "#...."},
	'Q': {".###.", "#...#", "#...#", "#...#", "#.#.#", "#..#.", ".##.#"},
	'R': {"####.", "#...#", "#...#", "####.", "#.#..", "#..#.", "#...#"},
	'S': {".####", "#....", "#....", ".###.", "....#", "....#", "####."},
	'T': {"#####", "..#..", "..#..", "..#..", "..#..", "..#..", "..#.."},
	'U': {"#...#", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."},
	'W': {"#...#", "#...#", "#...#", "#.#.#", "#.#.#", "#.#.#", ".#.#."},
	'X': {"#...#", "#...#", ".#.#.", "..#..", ".#.#.", "#...#", "#...#"},
	'Y': {"#...#", "#...#", ".#.#.", "..#..", "..#..", "..#..", "..#.."},
	'Z': {"#####", "....#", "...#.", "..#..", ".#...", "#....", "#####"},
}
