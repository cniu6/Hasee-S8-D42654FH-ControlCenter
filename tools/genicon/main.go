package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
)

// extractLargestPNGFromICO parses a Windows ICO container and extracts the
// largest embedded PNG frame verbatim, preserving full 32-bit RGBA alpha transparency.
func extractLargestPNGFromICO(path string) (*image.NRGBA, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 6 {
		return nil, fmt.Errorf("ICO file too short: %d bytes", len(data))
	}
	reserved := binary.LittleEndian.Uint16(data[0:2])
	typ := binary.LittleEndian.Uint16(data[2:4])
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if reserved != 0 || typ != 1 || count <= 0 {
		return nil, fmt.Errorf("invalid ICO header: reserved=%d type=%d count=%d", reserved, typ, count)
	}
	if len(data) < 6+count*16 {
		return nil, fmt.Errorf("truncated ICO directory: need %d bytes, got %d", 6+count*16, len(data))
	}

	pngSig := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	bestArea := -1
	var bestBytes []byte
	for i := 0; i < count; i++ {
		ent := data[6+i*16 : 22+i*16]
		w := int(ent[0])
		if w == 0 {
			w = 256
		}
		h := int(ent[1])
		if h == 0 {
			h = 256
		}
		sz := int(binary.LittleEndian.Uint32(ent[8:12]))
		off := int(binary.LittleEndian.Uint32(ent[12:16]))
		if off < 0 || sz <= 0 || off+sz > len(data) {
			continue
		}
		frame := data[off : off+sz]
		if bytes.HasPrefix(frame, pngSig) && w*h > bestArea {
			bestArea = w * h
			bestBytes = frame
		}
	}
	if len(bestBytes) == 0 {
		return nil, fmt.Errorf("no embedded PNG frame found in %s", path)
	}
	img, err := png.Decode(bytes.NewReader(bestBytes))
	if err != nil {
		return nil, fmt.Errorf("decode PNG frame: %w", err)
	}
	return toNRGBA(img), nil
}

func toNRGBA(src image.Image) *image.NRGBA {
	if n, ok := src.(*image.NRGBA); ok {
		return n
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			dst.Set(x, y, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

func resize(img image.Image, size int) *image.NRGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	if w == 0 || h == 0 {
		return dst
	}
	sx, sy := float64(w)/float64(size), float64(h)/float64(size)
	at := func(x, y int) (float64, float64, float64, float64) {
		c := color.NRGBAModel.Convert(img.At(b.Min.X+min(max(x, 0), w-1), b.Min.Y+min(max(y, 0), h-1))).(color.NRGBA)
		a := float64(c.A)
		return float64(c.R) * a, float64(c.G) * a, float64(c.B) * a, a
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var r, g, bl, a, n float64
			if sx >= 1 {
				x0, x1 := int(float64(x)*sx), max(int(float64(x+1)*sx), int(float64(x)*sx)+1)
				y0, y1 := int(float64(y)*sy), max(int(float64(y+1)*sy), int(float64(y)*sy)+1)
				for yy := y0; yy < y1; yy++ {
					for xx := x0; xx < x1; xx++ {
						cr, cg, cb, ca := at(xx, yy)
						r, g, bl, a, n = r+cr, g+cg, bl+cb, a+ca, n+1
					}
				}
			} else {
				fx, fy := (float64(x)+0.5)*sx-0.5, (float64(y)+0.5)*sy-0.5
				x0, y0 := int(math.Floor(fx)), int(math.Floor(fy))
				dx, dy := fx-float64(x0), fy-float64(y0)
				for _, p := range [4]struct {
					x, y int
					wt   float64
				}{
					{x0, y0, (1 - dx) * (1 - dy)},
					{x0 + 1, y0, dx * (1 - dy)},
					{x0, y0 + 1, (1 - dx) * dy},
					{x0 + 1, y0 + 1, dx * dy},
				} {
					cr, cg, cb, ca := at(p.x, p.y)
					r, g, bl, a, n = r+cr*p.wt, g+cg*p.wt, bl+cb*p.wt, a+ca*p.wt, n+p.wt
				}
			}
			if a == 0 {
				continue
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(r/a + 0.5),
				G: uint8(g/a + 0.5),
				B: uint8(bl/a + 0.5),
				A: uint8(a/n + 0.5),
			})
		}
	}
	return dst
}

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func sortedKeys[V any](m map[uint16]V) []uint16 {
	keys := make([]uint16, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func buildManifest() []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="com.shenzhou.fan" version="2.3.1.0" processorArchitecture="*"/>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness>
      <activeCodePage xmlns="http://schemas.microsoft.com/SMI/2019/WindowsSettings">UTF-8</activeCodePage>
    </windowsSettings>
  </application>
</assembly>
`)
}

// buildAMD64Syso builds a standard Windows x64 COFF .rsrc object linking
// transparent PNG RT_ICON (3), RT_GROUP_ICON (14, ID 1), and RT_MANIFEST (24, ID 1).
func buildAMD64Syso(appImg, trayImg *image.NRGBA) ([]byte, error) {
	const (
		machineAMD64  uint16 = 0x8664
		relocADDR32NB uint16 = 0x0003
		rtIcon        uint16 = 3
		rtGroupIcon   uint16 = 14
		rtManifest    uint16 = 24
		langEnglishUS uint32 = 0x0409
	)
	sizes := []int{16, 24, 32, 48, 64, 128, 256}
	res := map[uint16]map[uint16][]byte{
		rtIcon:     {},
		rtManifest: {1: buildManifest()},
	}
	var group bytes.Buffer
	_ = binary.Write(&group, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
	for i, sz := range sizes {
		src := appImg
		if sz <= 32 {
			src = trayImg
		}
		pngBytes, err := encodePNG(resize(src, sz))
		if err != nil {
			return nil, err
		}
		id := uint16(i + 1)
		res[rtIcon][id] = pngBytes
		dim := byte(sz)
		if sz >= 256 {
			dim = 0
		}
		group.Write([]byte{dim, dim, 0, 0})
		_ = binary.Write(&group, binary.LittleEndian, [2]uint16{1, 32})
		_ = binary.Write(&group, binary.LittleEndian, uint32(len(pngBytes)))
		_ = binary.Write(&group, binary.LittleEndian, id)
	}
	res[rtGroupIcon] = map[uint16][]byte{1: group.Bytes()}

	types := sortedKeys(res)
	dirSize := func(n int) int { return 16 + 8*n }
	size := dirSize(len(types))
	count := 0
	for _, tp := range types {
		size += dirSize(len(res[tp])) + len(res[tp])*dirSize(1)
		count += len(res[tp])
	}
	entriesAt := size
	dataAt := entriesAt + 16*count

	raw := make([]byte, dataAt)
	le := binary.LittleEndian
	dir := func(at, n int) { le.PutUint16(raw[at+14:], uint16(n)) }
	var relocs []uint32
	var data bytes.Buffer
	dir(0, len(types))
	next := dirSize(len(types))
	entry := entriesAt
	for i, tp := range types {
		le.PutUint32(raw[16+8*i:], uint32(tp))
		le.PutUint32(raw[16+8*i+4:], uint32(next)|0x80000000)
		ids := sortedKeys(res[tp])
		idDir := next
		dir(idDir, len(ids))
		next += dirSize(len(ids))
		for j, id := range ids {
			le.PutUint32(raw[idDir+16+8*j:], uint32(id))
			le.PutUint32(raw[idDir+16+8*j+4:], uint32(next)|0x80000000)
			dir(next, 1)
			le.PutUint32(raw[next+16:], langEnglishUS)
			le.PutUint32(raw[next+20:], uint32(entry))
			next += dirSize(1)

			for data.Len()%8 != 0 {
				data.WriteByte(0)
			}
			le.PutUint32(raw[entry:], uint32(dataAt+data.Len()))
			le.PutUint32(raw[entry+4:], uint32(len(res[tp][id])))
			relocs = append(relocs, uint32(entry))
			entry += 16
			data.Write(res[tp][id])
		}
	}
	raw = append(raw, data.Bytes()...)
	for len(raw)%4 != 0 {
		raw = append(raw, 0)
	}

	var out bytes.Buffer
	const headerSize, sectionHeaderSize = 20, 40
	rawAt := headerSize + sectionHeaderSize
	relocAt := rawAt + len(raw)
	symbolsAt := relocAt + 10*len(relocs)
	_ = binary.Write(&out, le, struct {
		Machine, Sections                   uint16
		Time, Symbols, SymbolCount          uint32
		OptionalHeaderSize, Characteristics uint16
	}{machineAMD64, 1, 0, uint32(symbolsAt), 1, 0, 0})
	_ = binary.Write(&out, le, struct {
		Name                                        [8]byte
		VirtualSize, VirtualAddress, RawSize, RawAt uint32
		RelocAt, LineNumbersAt                      uint32
		Relocs, LineNumbers                         uint16
		Characteristics                             uint32
	}{[8]byte{'.', 'r', 's', 'r', 'c'}, 0, 0, uint32(len(raw)), uint32(rawAt), uint32(relocAt), 0, uint16(len(relocs)), 0, 0x40000040})
	out.Write(raw)
	for _, r := range relocs {
		_ = binary.Write(&out, le, r)
		_ = binary.Write(&out, le, uint32(0))
		_ = binary.Write(&out, le, relocADDR32NB)
	}
	out.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	_ = binary.Write(&out, le, uint32(0))
	_ = binary.Write(&out, le, uint16(1))
	_ = binary.Write(&out, le, uint16(0))
	out.Write([]byte{3, 0})
	_ = binary.Write(&out, le, uint32(4))
	return out.Bytes(), nil
}

func main() {
	assetsDir := filepath.Join("internal", "ui", "assets")
	icoPath := filepath.Join(assetsDir, "oem_controlcenter.ico")

	appImg, err := extractLargestPNGFromICO(icoPath)
	if err != nil {
		panic(err)
	}
	trayImg := resize(appImg, 64)

	b := appImg.Bounds()
	corners := [4]color.NRGBA{
		appImg.NRGBAAt(b.Min.X, b.Min.Y),
		appImg.NRGBAAt(b.Max.X-1, b.Min.Y),
		appImg.NRGBAAt(b.Min.X, b.Max.Y-1),
		appImg.NRGBAAt(b.Max.X-1, b.Max.Y-1),
	}
	for i, c := range corners {
		if c.A != 0 {
			panic(fmt.Sprintf("corner %d is not transparent: %+v", i, c))
		}
	}

	appPNG, err := encodePNG(appImg)
	if err != nil {
		panic(err)
	}
	trayPNG, err := encodePNG(trayImg)
	if err != nil {
		panic(err)
	}
	sysoBytes, err := buildAMD64Syso(appImg, trayImg)
	if err != nil {
		panic(err)
	}

	appPath := filepath.Join(assetsDir, "app_icon.png")
	trayPath := filepath.Join(assetsDir, "tray_icon.png")
	sysoPath := filepath.Join("cmd", "shenzhou-fan", "icon_windows_amd64.syso")

	if err := os.WriteFile(appPath, appPNG, 0o644); err != nil {
		panic(err)
	}
	if err := os.WriteFile(trayPath, trayPNG, 0o644); err != nil {
		panic(err)
	}
	if err := os.WriteFile(sysoPath, sysoBytes, 0o644); err != nil {
		panic(err)
	}
	fmt.Printf("Extracted OEM transparent icon: %s (%dx%d, %d B), %s (64x64, %d B), %s (%d B) — corners alpha=0\n",
		appPath, b.Dx(), b.Dy(), len(appPNG), trayPath, len(trayPNG), sysoPath, len(sysoBytes))
}
