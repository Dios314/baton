package core

import (
	"bytes"
	"errors"
	"testing"
)

func TestA14FrozenTransfer(t *testing.T) {
	s, _ := testStore(t)
	push(t, s, "a", "key")
	step(t, s, askAgent)
	qs, err := s.Questions()
	check(t, err)
	check(t, s.Control("pause"))
	b, err := s.Export()
	check(t, err)
	root := t.TempDir()
	corrupted := bytes.Clone(b)
	corrupted[len(b)/2] ^= 255
	if _, err = Import(root, corrupted); err == nil {
		t.Fatal("accepted corrupt ZIP")
	}
	copy, err := Import(root, b)
	check(t, err)
	defer copy.Close()
	if _, err = Import(root, b); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if err = copy.Control("resume"); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	ok, err := copy.Deliver(t.Context(), nil)
	check(t, err)
	if ok {
		t.Fatal("frozen delivery")
	}
	if _, err = copy.Answer(qs[0].ID, reply(qs[0], "goods")); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	check(t, copy.Control("activate"))
	_, err = copy.Answer(qs[0].ID, reply(qs[0], "goods"))
	check(t, err)
	step(t, copy, send)
	push(t, copy, "a", "key")
	events, err := copy.Events()
	check(t, err)
	if len(events) != 2 {
		t.Fatal(events)
	}
}
