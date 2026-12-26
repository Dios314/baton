package core

import _ "golang.org/x/image/webp"

const MaxImageBytes = 8 << 20
const MaxImagePixels = 20_000_000
const MaxChatImages = 4

type Image struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	MIME   string `json:"mime"`
	Bytes  int    `json:"bytes"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}
