package core

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"sort"
	"strings"
	"testing"
)

func sampleImage(t *testing.T, format string, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	switch format {
	case "png":
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				img.Set(x, y, color.RGBA{uint8(x * 40), uint8(y * 40), 120, 255})
			}
		}
		check(t, png.Encode(&buf, img))
	case "jpeg":
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				img.Set(x, y, color.RGBA{uint8(x * 20), uint8(y * 30), 200, 255})
			}
		}
		check(t, jpeg.Encode(&buf, img, nil))
	case "gif":
		pal := color.Palette{color.Black, color.White, color.RGBA{255, 0, 0, 255}}
		img := image.NewPaletted(image.Rect(0, 0, w, h), pal)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				img.SetColorIndex(x, y, uint8((x+y)%len(pal)))
			}
		}
		check(t, gif.Encode(&buf, img, nil))
	default:
		t.Fatalf("unsupported %s", format)
	}
	return buf.Bytes()
}

func hugePNGHeader(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8], ihdr[9] = 8, 2
	var chunk bytes.Buffer
	binary.Write(&chunk, binary.BigEndian, uint32(len(ihdr)))
	chunk.WriteString("IHDR")
	chunk.Write(ihdr)
	binary.Write(&chunk, binary.BigEndian, crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr...)))
	b.Write(chunk.Bytes())
	return b.Bytes()
}

func TestImageStoreAndRead(t *testing.T) {
	s, _ := testStore(t)
	before, err := s.Info()
	check(t, err)
	pngData := sampleImage(t, "png", 3, 2)
	img, err := s.PutImage("photo.png", pngData)
	check(t, err)
	if !validImageID(img.ID) || img.ID != digest(pngData) || img.Name != "photo.png" || img.Path != "images/"+img.ID+".png" || img.MIME != "image/png" || img.Bytes != len(pngData) || img.Width != 3 || img.Height != 2 {
		t.Fatalf("unexpected image metadata %+v", img)
	}
	again, err := s.PutImage("renamed.png", pngData)
	check(t, err)
	if again != img {
		t.Fatalf("duplicate upload not idempotent: %+v vs %+v", again, img)
	}
	listed, err := s.Images()
	check(t, err)
	if len(listed) != 1 || listed[0] != img {
		t.Fatalf("unexpected image list %+v", listed)
	}
	got, data, err := s.Image(img.ID)
	check(t, err)
	if got != img || !bytes.Equal(data, pngData) {
		t.Fatal("image bytes mismatch")
	}
	tools := &Tools{s: s}
	if _, data, err = tools.ReadImage(img.ID); err != nil || !bytes.Equal(data, pngData) {
		t.Fatalf("ReadImage: %v", err)
	}
	after, err := s.Info()
	check(t, err)
	if after.Revision != before.Revision {
		t.Fatalf("image upload changed project revision %d -> %d", before.Revision, after.Revision)
	}
	if _, _, err = s.Image(strings.Repeat("0", 64)); !errors.Is(err, ErrMissing) {
		t.Fatalf("missing image: %v", err)
	}
	if _, _, err = s.Image("bad"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid image id: %v", err)
	}
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"a/b.png", pngData},
		{"a\\b.png", pngData},
		{"bad\x00.png", pngData},
		{"bad\n.png", pngData},
		{"", pngData},
		{"empty.png", nil},
		{"text.png", []byte("not an image")},
		{"truncated.png", pngData[:len(pngData)/2]},
		{"huge-dims.png", hugePNGHeader(5000, 5000)},
		{"huge-bytes.png", append(append([]byte{}, pngData...), make([]byte, MaxImageBytes)...)},
	} {
		if _, err = s.PutImage(tc.name, tc.data); !errors.Is(err, ErrInvalid) {
			t.Fatalf("PutImage(%q) = %v, want invalid", tc.name, err)
		}
	}
	jpg, err := s.PutImage("photo.jpg", sampleImage(t, "jpeg", 4, 5))
	check(t, err)
	if jpg.Path != "images/"+jpg.ID+".jpg" || jpg.MIME != "image/jpeg" {
		t.Fatalf("jpeg metadata %+v", jpg)
	}
	g, err := s.PutImage("anim.gif", sampleImage(t, "gif", 2, 2))
	check(t, err)
	if g.Path != "images/"+g.ID+".gif" || g.MIME != "image/gif" {
		t.Fatalf("gif metadata %+v", g)
	}
	// Tampered stored bytes must fail verification.
	check(t, atomicFile(s.object(img.ID), append([]byte("x"), pngData[1:]...)))
	if _, _, err = s.Image(img.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("tampered object accepted: %v", err)
	}
}

func TestChatImagesHydrateAndActiveRevision(t *testing.T) {
	s, _ := testStore(t)
	infos := chatInfos()
	a, err := s.PutImage("a.png", sampleImage(t, "png", 2, 2))
	check(t, err)
	b, err := s.PutImage("b.jpg", sampleImage(t, "jpeg", 2, 3))
	check(t, err)
	if _, err = s.Chat(ChatInput{Key: "blank", Text: "   "}, infos); !errors.Is(err, ErrInvalid) {
		t.Fatalf("blank chat: %v", err)
	}
	if _, err = s.Chat(ChatInput{Key: "too-many", Images: []string{a.ID, a.ID, b.ID, a.ID, b.ID}}, infos); !errors.Is(err, ErrInvalid) {
		t.Fatalf("too many images: %v", err)
	}
	if _, err = s.Chat(ChatInput{Key: "unknown", Images: []string{strings.Repeat("0", 64)}}, infos); !errors.Is(err, ErrMissing) {
		t.Fatalf("unknown image: %v", err)
	}
	if _, err = s.Chat(ChatInput{Key: "bad-id", Images: []string{"xyz"}}, infos); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad image id: %v", err)
	}
	entry, err := s.Chat(ChatInput{Key: "pics", Images: []string{a.ID, b.ID}}, infos)
	check(t, err)
	if entry.Payload["text"] != "" || len(entry.Images) != 2 || entry.Images[0] != a || entry.Images[1] != b {
		t.Fatalf("unexpected chat images %+v", entry)
	}
	same, err := s.Chat(ChatInput{Key: "pics", Text: "", Images: []string{a.ID, b.ID}}, infos)
	check(t, err)
	if same.ID != entry.ID {
		t.Fatalf("chat replay created new event")
	}
	if _, err = s.Chat(ChatInput{Key: "pics", Images: []string{b.ID, a.ID}}, infos); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed image order accepted: %v", err)
	}
	if _, err = s.Chat(ChatInput{Key: "pics", Text: "hi", Images: []string{a.ID, b.ID}}, infos); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed text accepted: %v", err)
	}
	dup, err := s.Chat(ChatInput{Key: "dup", Images: []string{a.ID, a.ID}}, infos)
	check(t, err)
	if len(dup.Images) != 1 || dup.Images[0] != a {
		t.Fatalf("duplicate ids not deduped: %+v", dup.Images)
	}
	forged := input("chat", "forge-images")
	forged.Images = []Image{a}
	if _, err = s.Enqueue(forged); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ordinary enqueue accepted images: %v", err)
	}
	// A chat message with only images hydrates into a run; uploading during the
	// active session must not advance the revision and fence that run.
	var seen Turn
	ctrlBefore, err := s.Info()
	check(t, err)
	revBefore := ctrlBefore.Revision
	if _, err = s.PutImage("c.png", sampleImage(t, "png", 3, 3)); err != nil {
		t.Fatal(err)
	}
	// Keep only the pics event pending by consuming/failed? The dup event is
	// pending after pics. Both are valid, so step through both.
	calls := 0
	agent := agentFunc(func(in Turn, tools *Tools) (Output, error) {
		calls++
		seen = in
		if calls == 1 {
			if len(in.Images) != 3 {
				t.Fatalf("hydrated images %+v", in.Images)
			}
			if _, err := s.PutImage("d.png", sampleImage(t, "png", 4, 4)); err != nil {
				return Output{}, err
			}
			return send(in, tools)
		}
		if len(in.Images) != 4 {
			t.Fatalf("hydrated images after upload %+v", in.Images)
		}
		return send(in, tools)
	})
	step(t, s, agent)
	step(t, s, agent)
	if len(seen.Images) != 4 {
		t.Fatalf("latest turn images %d", len(seen.Images))
	}
	after, err := s.Info()
	check(t, err)
	if after.Revision != revBefore+2 {
		t.Fatalf("revision changed by image uploads: before=%d after=%d", revBefore, after.Revision)
	}
	evs, err := s.Events()
	check(t, err)
	for _, ev := range evs {
		if ev.State != "consumed" {
			t.Fatalf("event not consumed: %+v", ev)
		}
	}
	cold, err := s.Context("chat", "")
	check(t, err)
	if len(cold.Images) != len(seen.Images) {
		t.Fatalf("context images %d", len(cold.Images))
	}
}

func zipFiles(t *testing.T, b []byte) map[string][]byte {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	check(t, err)
	files := map[string][]byte{}
	for _, f := range z.File {
		r, err := f.Open()
		check(t, err)
		var buf bytes.Buffer
		_, err = buf.ReadFrom(r)
		r.Close()
		check(t, err)
		files[f.Name] = buf.Bytes()
	}
	return files
}

func packFiles(t *testing.T, files map[string][]byte, m manifest) []byte {
	t.Helper()
	m.Files = nil
	names := make([]string, 0, len(files))
	for name := range files {
		if name == "manifest.json" {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		m.Files = append(m.Files, manifestFile{name, len(files[name]), digest(files[name])})
	}
	mb, err := json.Marshal(m)
	check(t, err)
	files["manifest.json"] = mb
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, name := range append(names, "manifest.json") {
		w, err := z.Create(name)
		check(t, err)
		_, err = w.Write(files[name])
		check(t, err)
	}
	check(t, z.Close())
	return buf.Bytes()
}

func TestArchiveImagesRoundTripAndTamper(t *testing.T) {
	s, _ := testStore(t)
	img, err := s.PutImage("pic.png", sampleImage(t, "png", 5, 4))
	check(t, err)
	_, err = s.Chat(ChatInput{Key: "pic", Images: []string{img.ID}}, chatInfos())
	check(t, err)
	step(t, s, send)
	b, err := s.Export()
	check(t, err)
	files := zipFiles(t, b)
	if !bytes.Equal(files[img.Path], sampleImage(t, "png", 5, 4)) {
		t.Fatal("archive missing image file")
	}
	var m manifest
	check(t, json.Unmarshal(files["manifest.json"], &m))
	copied, err := Import(t.TempDir(), b)
	check(t, err)
	defer copied.Close()
	got, data, err := copied.Image(img.ID)
	check(t, err)
	if got != img || !bytes.Equal(data, files[img.Path]) {
		t.Fatalf("imported image mismatch %+v", got)
	}
	evs, err := copied.Events()
	check(t, err)
	var found bool
	for _, ev := range evs {
		if ev.Key == "pic" {
			found = true
			if len(ev.Images) != 1 || ev.Images[0] != img {
				t.Fatalf("imported event images %+v", ev.Images)
			}
		}
	}
	if !found {
		t.Fatal("imported event missing")
	}
	check(t, copied.Control("activate"))
	turn, err := copied.Context("chat", "")
	check(t, err)
	if len(turn.Images) != 1 || turn.Images[0] != img {
		t.Fatalf("imported hydrate images %+v", turn.Images)
	}
	// Frozen projects reject uploads.
	frozen, err := Import(t.TempDir(), b)
	check(t, err)
	defer frozen.Close()
	if _, err = frozen.PutImage("new.png", sampleImage(t, "png", 2, 2)); !errors.Is(err, ErrPaused) {
		t.Fatalf("frozen upload: %v", err)
	}
	// Tampered image bytes with a matching outer manifest digest.
	base := func() map[string][]byte {
		cp := map[string][]byte{}
		for k, v := range files {
			cp[k] = bytes.Clone(v)
		}
		return cp
	}
	badBytes := base()
	badBytes[img.Path] = []byte("not the image")
	if _, err = Import(t.TempDir(), packFiles(t, badBytes, m)); err == nil {
		t.Fatal("accepted tampered image bytes")
	}
	// Tampered image metadata in the snapshot.
	badMeta := base()
	var snap snapshot
	check(t, json.Unmarshal(badMeta["state/snapshot.json"], &snap))
	for i := range snap.Records {
		if snap.Records[i].Kind == "image" {
			var record Image
			check(t, json.Unmarshal(snap.Records[i].Data, &record))
			record.Width++
			raw, err := json.Marshal(record)
			check(t, err)
			snap.Records[i].Data = raw
		}
	}
	snapBytes, err := json.Marshal(snap)
	check(t, err)
	badMeta["state/snapshot.json"] = snapBytes
	if _, err = Import(t.TempDir(), packFiles(t, badMeta, m)); err == nil {
		t.Fatal("accepted tampered image metadata")
	}
	// Tampered event association to a non-existent image id.
	badEvent := base()
	snap = snapshot{}
	check(t, json.Unmarshal(badEvent["state/snapshot.json"], &snap))
	for i := range snap.Records {
		if snap.Records[i].Kind == "event" {
			var ev Entry
			check(t, json.Unmarshal(snap.Records[i].Data, &ev))
			if len(ev.Images) > 0 {
				ev.Images[0].ID = strings.Repeat("0", 64)
				raw, err := json.Marshal(ev)
				check(t, err)
				snap.Records[i].Data = raw
			}
		}
	}
	snapBytes, err = json.Marshal(snap)
	check(t, err)
	badEvent["state/snapshot.json"] = snapBytes
	if _, err = Import(t.TempDir(), packFiles(t, badEvent, m)); err == nil {
		t.Fatal("accepted forged event image association")
	}
}
