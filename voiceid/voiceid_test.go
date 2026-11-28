package voiceid

import (
	"context"
	"slices"
	"testing"
)

func TestAssignOneVoicePerPersonLikestWins(t *testing.T) {
	s := map[int]Suggestion{
		0: {Match: Match{Name: "Ana", Profile: "a", Similarity: 0.8}, Sure: true},
		1: {Match: Match{Name: "Ana", Profile: "a", Similarity: 0.9}, Sure: true}, // likelier Ana
		2: {Match: Match{Name: "Ben", Profile: "b", Similarity: 0.95}},            // not sure
		3: {Match: Match{Name: "Cy", Profile: "c", Similarity: 0.75}, Sure: true}, // Cy is taken
		4: {Match: Match{Name: "Dee", Profile: "d", Similarity: 0.7}, Sure: true},
	}
	got := Assign(s, func(name string) bool { return name == "Cy" })
	if len(got) != 2 || got[1].Name != "Ana" || got[4].Name != "Dee" {
		t.Errorf("Assign = %+v, want Ana for 1 and Dee for 4", got)
	}
	if got := Assign(s, nil); len(got) != 3 || got[3].Name != "Cy" {
		t.Errorf("with nothing taken, Cy should be named: %+v", got)
	}
}

func TestAssignTiesAreStable(t *testing.T) {
	s := map[int]Suggestion{
		5: {Match: Match{Name: "Ana", Profile: "a", Similarity: 0.8}, Sure: true},
		2: {Match: Match{Name: "Ana", Profile: "a", Similarity: 0.8}, Sure: true},
	}
	for range 20 {
		if got := Assign(s, nil); len(got) != 1 || got[2].Name != "Ana" {
			t.Fatalf("a tie should go to the lower key: %+v", got)
		}
	}
}

func TestVoice(t *testing.T) {
	var v Voice
	v.Add([]float32{1, 0})
	v.Add([]float32{0, 1})
	v.Add([]float32{1, 0, 0}) // another model's: ignored
	if v.N != 2 {
		t.Fatalf("N = %d", v.N)
	}
	c := v.Centroid()
	if sim := Similarity(c, []float32{1, 0}); sim < 0.70 || sim > 0.71 {
		t.Errorf("similarity %v, want ~0.707", sim)
	}
	if Similarity(c, []float32{1, 0, 0}) != -2 || Similarity(nil, c) != -2 {
		t.Error("different sizes or no voice should be -2")
	}
	var w Voice
	w.Merge(v)
	w.Merge(Voice{})
	if w.N != 2 || Similarity(w.Centroid(), c) < 0.999 {
		t.Errorf("merged %+v", w)
	}
}

type nopEngine struct{ s Settings }

func (nopEngine) Suggest(context.Context, Query) (map[int]Suggestion, error) { return nil, nil }
func (nopEngine) Knows(context.Context, string, string) (bool, error)        { return false, nil }
func (nopEngine) Learn(context.Context, Meeting) ([]string, error)           { return nil, nil }

func TestRegistry(t *testing.T) {
	Register("test-nop", func(s Settings) (Engine, error) { return nopEngine{s}, nil })
	if !Registered("test-nop") || !slices.Contains(Engines(), "test-nop") {
		t.Fatalf("not registered: %v", Engines())
	}
	e, err := New("test-nop", Settings{DataDir: "/x", Threshold: 0.6})
	if err != nil {
		t.Fatal(err)
	}
	if n := e.(nopEngine); n.s.DataDir != "/x" || n.s.Threshold != 0.6 {
		t.Errorf("settings not passed: %+v", n.s)
	}
	if _, err := New("no-such-engine", Settings{}); err == nil {
		t.Error("an unknown engine should be an error")
	}
	for _, name := range []string{"", Off, "test-nop"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("Register(%q) should panic", name)
				}
			}()
			Register(name, func(Settings) (Engine, error) { return nopEngine{}, nil })
		}()
	}
}
