package core

import (
	"bytes"
	"database/sql"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"unicode"
	"unicode/utf8"
)

type imageFormat struct {
	ext  string
	mime string
}

var imageFormats = map[string]imageFormat{
	"png":  {".png", "image/png"},
	"jpeg": {".jpg", "image/jpeg"},
	"gif":  {".gif", "image/gif"},
	"webp": {".webp", "image/webp"},
}

func validImageID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c < '0' || c > '9' && c < 'a' || c > 'f' {
			return false
		}
	}
	return true
}

func validImageName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 255 || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func formatForMIME(mime string) (imageFormat, string, bool) {
	for name, f := range imageFormats {
		if f.mime == mime {
			return f, name, true
		}
	}
	return imageFormat{}, "", false
}

func validImageMeta(img Image) error {
	f, _, ok := formatForMIME(img.MIME)
	if !ok || !validImageID(img.ID) || !validImageName(img.Name) ||
		img.Path != "images/"+img.ID+f.ext || img.Bytes <= 0 || img.Bytes > MaxImageBytes ||
		img.Width <= 0 || img.Height <= 0 || img.Width > MaxImagePixels/img.Height {
		return invalid("image metadata")
	}
	return nil
}

// inspectImage validates the name, size, dimensions and complete content before
// any metadata or bytes are persisted.
func inspectImage(name string, data []byte) (Image, error) {
	if !validImageName(name) {
		return Image{}, invalid("image name")
	}
	if len(data) == 0 || len(data) > MaxImageBytes {
		return Image{}, invalid("image size")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Image{}, invalid("invalid image")
	}
	f, ok := imageFormats[format]
	if !ok || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxImagePixels/cfg.Height {
		return Image{}, invalid("invalid image dimensions")
	}
	if _, decoded, err := image.Decode(bytes.NewReader(data)); err != nil || decoded != format {
		return Image{}, invalid("incomplete image")
	}
	id := digest(data)
	return Image{ID: id, Name: name, Path: "images/" + id + f.ext, MIME: f.mime, Bytes: len(data), Width: cfg.Width, Height: cfg.Height}, nil
}

// imageBytes verifies the stored object against its metadata without touching
// the database, so callers inside a transaction may use it.
func (s *Store) imageBytes(img Image) ([]byte, error) {
	if err := validImageMeta(img); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(s.object(img.ID))
	if err != nil {
		return nil, err
	}
	if len(data) != img.Bytes || digest(data) != img.ID {
		return nil, invalid("damaged image object for %s", img.ID)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != mimeFormatName(img.MIME) || cfg.Width != img.Width || cfg.Height != img.Height {
		return nil, invalid("damaged image metadata for %s", img.ID)
	}
	return data, nil
}

func mimeFormatName(mime string) string {
	_, name, _ := formatForMIME(mime)
	return name
}

func (s *Store) PutImage(name string, data []byte) (Image, error) {
	img, err := inspectImage(name, data)
	if err != nil {
		return Image{}, err
	}
	err = s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		prior, err := get[Image](tx, "image", img.ID)
		if err == nil {
			if err = validImageMeta(prior); err != nil {
				return err
			}
			img = prior
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		if err = atomicFile(s.object(img.ID), data); err != nil {
			return err
		}
		return put(tx, "image", img.ID, img)
	})
	if err != nil {
		return Image{}, err
	}
	return img, nil
}

func (s *Store) Images() ([]Image, error) {
	return list[Image](s.db, "image", "ORDER BY seq")
}

func (s *Store) Image(id string) (Image, []byte, error) {
	if !validImageID(id) {
		return Image{}, nil, invalid("image id")
	}
	img, err := get[Image](s.db, "image", id)
	if err != nil {
		return Image{}, nil, err
	}
	if img.ID != id {
		return Image{}, nil, invalid("image metadata")
	}
	data, err := s.imageBytes(img)
	if err != nil {
		return Image{}, nil, err
	}
	return img, data, nil
}

func (t *Tools) ReadImage(id string) (Image, []byte, error) {
	if err := t.policy.Allow("read_image"); err != nil {
		return Image{}, nil, err
	}
	return t.s.Image(id)
}

// checkEventImages rejects forged references and requires exact stored metadata.
func checkEventImages(tx *sql.Tx, images []Image) error {
	if len(images) == 0 {
		return nil
	}
	if len(images) > MaxChatImages {
		return invalid("too many images")
	}
	seen := map[string]bool{}
	for _, img := range images {
		if !validImageID(img.ID) || seen[img.ID] {
			return invalid("image reference")
		}
		seen[img.ID] = true
		stored, err := get[Image](tx, "image", img.ID)
		if err != nil {
			return err
		}
		if stored != img {
			return invalid("event image mismatch")
		}
	}
	return nil
}
