package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"net/url"
)

const (
	officialSkinHost = "textures.minecraft.net"
	skinURLMax       = 2048
	skinBytesMax     = 1 << 20
	// skinLayout is the width of the standard skin image; a larger skin scales the same layout.
	skinLayout   = 64
	skinWidthMax = 512
)

var errNotSkin = errors.New("not a Minecraft skin")

// skinURLOf reads the textures property of a profile and is empty for a player without a skin of their own.
func skinURLOf(properties []json.RawMessage) string {
	for _, raw := range properties {
		var property struct {
			Name  string `json:"name"`
			Value []byte `json:"value"`
		}
		if json.Unmarshal(raw, &property) != nil || property.Name != "textures" {
			continue
		}
		var textures struct {
			Textures struct {
				Skin struct {
					URL string `json:"url"`
				} `json:"SKIN"`
			} `json:"textures"`
		}
		if json.Unmarshal(property.Value, &textures) != nil {
			return ""
		}
		return usableSkinURL(textures.Textures.Skin.URL)
	}
	return ""
}

func usableSkinURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > skinURLMax || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	if u.Host == officialSkinHost {
		u.Scheme = "https"
	}
	return u.String()
}

// renderHead draws the front of the head with its outer layer as a square PNG.
func renderHead(skinPNG []byte) ([]byte, error) {
	size, err := png.DecodeConfig(bytes.NewReader(skinPNG))
	if err != nil {
		return nil, err
	}
	// Skins from before Minecraft 1.8 are half as high.
	legacy := size.Width == 2*size.Height
	if size.Width > skinWidthMax || size.Width%skinLayout != 0 || (!legacy && size.Width != size.Height) {
		return nil, errNotSkin
	}
	skin, err := png.Decode(bytes.NewReader(skinPNG))
	if err != nil {
		return nil, err
	}
	scale := size.Width / skinLayout
	head := image.NewNRGBA(image.Rect(0, 0, 8*scale, 8*scale))
	draw.Draw(head, head.Bounds(), image.Black, image.Point{}, draw.Src)
	draw.Draw(head, head.Bounds(), skin, image.Pt(8*scale, 8*scale), draw.Over)
	// The game ignores the outer layer of a legacy skin that is opaque throughout.
	if !legacy || !opaque(skin, image.Rect(32*scale, 0, 64*scale, 32*scale)) {
		draw.Draw(head, head.Bounds(), skin, image.Pt(40*scale, 8*scale), draw.Over)
	}
	var out bytes.Buffer
	err = png.Encode(&out, head)
	return out.Bytes(), err
}

func opaque(img image.Image, area image.Rectangle) bool {
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			if _, _, _, alpha := img.At(x, y).RGBA(); alpha < 0x8000 {
				return false
			}
		}
	}
	return true
}
