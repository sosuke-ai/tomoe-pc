package voices

import (
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/voiceid"
)

var _ interface {
	voiceid.Engine
	voiceid.Directory
	voiceid.Configurable
} = (*Engine)(nil)

func TestEngineIsRegisteredAsLocal(t *testing.T) {
	dir := t.TempDir()
	e, err := voiceid.New(EngineName, voiceid.Settings{DataDir: dir, SameName: sameFold, MinMeetings: 1})
	if err != nil {
		t.Fatal(err)
	}
	le, ok := e.(*Engine)
	if !ok {
		t.Fatalf("%q is a %T", EngineName, e)
	}
	if le.params.MinMeetings != 1 || le.params.Threshold != DefaultParams().Threshold {
		t.Errorf("settings not applied over the defaults: %+v", le.params)
	}
}

func TestEngineLearnSuggestKnows(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	e := NewEngine(voiceid.Settings{DataDir: dir, SameName: sameFold, MinMeetings: 1})
	path := Path(dir, "m")

	// Asking about voices with no profiles writes nothing.
	if s, err := e.Suggest(ctx, voiceid.Query{Model: "m", Voices: map[int]Voice{1: voiceOf(10, unit(0, 1, 0))}}); err != nil || len(s) != 0 {
		t.Fatalf("no profiles yet: %v %v", s, err)
	}
	if known, _ := e.Knows(ctx, "m", "Ilse Novak"); known {
		t.Error("nobody is known yet")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("asking wrote %s", path)
	}
	if _, err := e.Suggest(ctx, voiceid.Query{Voices: map[int]Voice{}}); err == nil {
		t.Error("a query with no speaker model should be an error")
	}

	at := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	names, err := e.Learn(ctx, voiceid.Meeting{Model: "m", Session: "m1", At: at, Heard: []Learned{
		{Name: "Ilse Novak", Source: FromTile, Voice: voiceOf(20, unit(0, 1, 0.1))},
		{Name: "Wayde Tyrrel", Source: FromTile, Voice: voiceOf(20, unit(1, 0, 0.1))},
	}})
	if err != nil || len(names) != 2 {
		t.Fatalf("learnt %v, %v", names, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("profiles not saved at %s: %v", path, err)
	}
	s, err := e.Suggest(ctx, voiceid.Query{Model: "m", Voices: map[int]Voice{
		1: voiceOf(10, unit(0, 1, 0.2)), // Ilse
		2: voiceOf(10, unit(2, 3, 0.1)), // nobody: suggested, not sure
		3: voiceOf(3, unit(1, 0, 0)),    // too few fingerprints
	}})
	if err != nil {
		t.Fatal(err)
	}
	if s[1].Name != "Ilse Novak" || !s[1].Sure {
		t.Errorf("Ilse's voice: %+v", s[1])
	}
	if sg, ok := s[2]; !ok || sg.Sure {
		t.Errorf("a voice like nobody should be suggested but not sure: %+v %v", sg, ok)
	}
	if _, ok := s[3]; ok {
		t.Errorf("a voice with too few fingerprints should be left out: %+v", s[3])
	}
	if known, _ := e.Knows(ctx, "m", "ilse novak"); !known {
		t.Error("Ilse should be known (by SameName)")
	}
	if _, err := e.Store("other"); err != nil {
		t.Fatal(err)
	}
	if known, _ := e.Knows(ctx, "other", "Ilse Novak"); known {
		t.Error("another speaker model's profiles are its own")
	}

	// The user says a voice Ilse's profile named is someone else's.
	stranger := voiceOf(10, unit(0, 2, 0.5))
	if s, _ := e.Suggest(ctx, voiceid.Query{Model: "m", Voices: map[int]Voice{1: stranger}}); !s[1].Sure || s[1].Name != "Ilse Novak" {
		t.Fatalf("setup: the stranger should be named Ilse: %+v", s[1])
	}
	ilse := s[1].Profile
	if _, err := e.Learn(ctx, voiceid.Meeting{Model: "m", Session: "m2", At: at, NotThem: []voiceid.NotThem{{Profile: ilse, Voice: stranger}}}); err != nil {
		t.Fatal(err)
	}
	if s, _ := e.Suggest(ctx, voiceid.Query{Model: "m", Voices: map[int]Voice{1: stranger}}); s[1].Sure && s[1].Name == "Ilse Novak" {
		t.Errorf("a rejected voice is still named Ilse: %+v", s[1])
	}
	if _, err := e.Learn(ctx, voiceid.Meeting{Model: "m", Session: "m2", NotThem: []voiceid.NotThem{{Profile: "nope", Voice: stranger}}}); err == nil {
		t.Error("rejecting for an unknown profile should be an error")
	}

	// Forgotten, then named by the user again.
	people, err := e.People(ctx, "m")
	if err != nil || len(people) != 2 {
		t.Fatalf("people %+v, %v", people, err)
	}
	var wayde voiceid.Person
	for _, p := range people {
		if p.Name == "Wayde Tyrrel" {
			wayde = p
		}
	}
	if !wayde.InUse || wayde.Meetings != 1 || wayde.Fingerprints != 20 {
		t.Errorf("Wayde: %+v", wayde)
	}
	if err := e.Forget(ctx, "m", wayde.ID); err != nil {
		t.Fatal(err)
	}
	waydeVoice := []Learned{{Name: "Wayde Tyrrel", Source: FromNamed, Voice: voiceOf(20, unit(1, 0, 0.1))}}
	if names, _ := e.Learn(ctx, voiceid.Meeting{Model: "m", Session: "m3", At: at, Heard: waydeVoice}); len(names) != 0 {
		t.Errorf("a forgotten name was learnt: %v", names)
	}
	if names, _ := e.Learn(ctx, voiceid.Meeting{Model: "m", Session: "m3", At: at, Heard: waydeVoice, Named: []string{"Wayde Tyrrel"}}); len(names) != 1 {
		t.Errorf("a name the user gave should be learnt again: %v", names)
	}

	// Rename and merge through the directory.
	people, _ = e.People(ctx, "m")
	ids := map[string]string{}
	for _, p := range people {
		ids[p.Name] = p.ID
	}
	if err := e.Rename(ctx, "m", ids["Wayde Tyrrel"], "Wayde T."); err != nil {
		t.Fatal(err)
	}
	if err := e.Merge(ctx, "m", ids["Ilse Novak"], ids["Wayde Tyrrel"]); err != nil {
		t.Fatal(err)
	}
	if people, _ = e.People(ctx, "m"); len(people) != 1 || people[0].Name != "Ilse Novak" {
		t.Errorf("after merging: %+v", people)
	}
}

func TestEngineConfigure(t *testing.T) {
	s, _ := open(t)
	e := EngineOver("m", s)
	if got, err := e.Store("m"); err != nil || got != s {
		t.Fatalf("EngineOver's store: %v %v", got, err)
	}
	if _, err := e.Store("other"); err == nil {
		t.Error("EngineOver has no other model's profiles")
	}
	e.Configure(voiceid.Settings{Threshold: 0.9, MinMeetings: 3})
	if s.params.Threshold != 0.9 || s.params.MinMeetings != 3 || s.params.Margin != DefaultParams().Margin {
		t.Errorf("Configure didn't reach the store: %+v", s.params)
	}
}

// matchBefore and likestBefore are Store.Match and Store.Likest as they
// were before Suggest, to show that naming is unchanged.
func (s *Store) matchBefore(voices map[int]Voice, taken func(name string) bool) map[int]Matched {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncLocked()
	type cand struct {
		key int
		p   *Profile
		sim float64
	}
	var cands []cand
	for key, v := range voices {
		if v.N < s.params.MinFingerprints {
			continue
		}
		c := v.Centroid()
		best, second := cand{key: key, sim: -2}, -2.0
		for _, p := range s.profiles {
			if !s.inUseLocked(p) {
				continue
			}
			sim := Similarity(c, p.centroid)
			if rejectedLike(c, p, sim) {
				continue
			}
			if sim > best.sim {
				second, best = best.sim, cand{key, p, sim}
			} else if sim > second {
				second = sim
			}
		}
		if best.p != nil && best.sim >= s.params.Threshold && best.sim-second >= s.params.Margin {
			cands = append(cands, best)
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].sim > cands[j].sim })
	out := map[int]Matched{}
	used := map[string]bool{}
	for _, c := range cands {
		if used[c.p.ID] || (taken != nil && taken(c.p.Name)) {
			continue
		}
		used[c.p.ID] = true
		out[c.key] = Matched{Name: c.p.Name, Profile: c.p.ID, Similarity: c.sim}
	}
	return out
}

func (s *Store) likestBefore(voices map[int]Voice) map[int]Matched {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncLocked()
	out := map[int]Matched{}
	for key, v := range voices {
		if v.N < s.params.MinFingerprints {
			continue
		}
		c := v.Centroid()
		var best *Profile
		bestSim := -2.0
		for _, p := range s.profiles {
			if !s.inUseLocked(p) {
				continue
			}
			sim := Similarity(c, p.centroid)
			if !rejectedLike(c, p, sim) && sim > bestSim {
				best, bestSim = p, sim
			}
		}
		if best != nil {
			out[key] = Matched{Name: best.Name, Profile: best.ID, Similarity: bestSim}
		}
	}
	return out
}

func TestSuggestNamesAsMatchAndLikestDid(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	near := func(base []float32, spread float64) []float32 {
		out := make([]float32, len(base))
		for i, x := range base {
			out[i] = x + float32(rng.NormFloat64()*spread)
		}
		return out
	}
	const dim = 8
	for trial := range 200 {
		path := filepath.Join(t.TempDir(), "v.json")
		params := DefaultParams()
		params.MinMeetings = 1 + trial%2
		s, err := Open(path, sameFold, params)
		if err != nil {
			t.Fatal(err)
		}
		var people [][]float32
		names := []string{"Ana Lee", "Ben Ode", "Cy Park", "Dee Moss", "Eve Ruiz", "Fay Gold"}
		for range names {
			p := make([]float32, dim)
			for i := range p {
				p[i] = float32(rng.NormFloat64())
			}
			people = append(people, p)
		}
		for m := range 3 {
			var learned []Learned
			for i, n := range names {
				if rng.Intn(3) == 0 {
					continue
				}
				var v Voice
				for range 5 + rng.Intn(30) {
					v.Add(near(people[i], 0.6))
				}
				learned = append(learned, Learned{Name: n, Source: FromTile, Voice: v})
			}
			if _, err := s.Learn("m"+string(rune('a'+m)), time.Now(), learned); err != nil {
				t.Fatal(err)
			}
		}
		if ps := s.Profiles(); len(ps) > 0 && rng.Intn(2) == 0 {
			var v Voice
			for range 10 {
				v.Add(near(people[rng.Intn(len(people))], 0.8))
			}
			_ = s.Reject(ps[0].ID, "mx", time.Now(), v)
		}
		vs := map[int]Voice{}
		for k := range 6 {
			var v Voice
			who := people[rng.Intn(len(people))]
			for range 4 + rng.Intn(20) {
				v.Add(near(who, 0.3+rng.Float64()))
			}
			vs[k] = v
		}
		taken := func(name string) bool { return name == names[trial%len(names)] }
		for _, tk := range []func(string) bool{nil, taken} {
			if got, want := s.Match(vs, tk), s.matchBefore(vs, tk); !sameMatches(got, want) {
				t.Fatalf("trial %d: Match %+v, before %+v", trial, got, want)
			}
		}
		if got, want := s.Likest(vs), s.likestBefore(vs); !sameMatches(got, want) {
			t.Fatalf("trial %d: Likest %+v, before %+v", trial, got, want)
		}
	}
}

func sameMatches(a, b map[int]Matched) bool {
	if len(a) != len(b) {
		return false
	}
	for k, m := range a {
		if b[k] != m {
			return false
		}
	}
	return true
}
