package voiceid

// Example: plugging in your own engine.
//
// An external project that embeds Tomoe registers its engine under a name
// before Tomoe starts, without depending on Tomoe internals:
//
//	func init() {
//	    voiceid.Register("directory", func(s voiceid.Settings) (voiceid.Engine, error) {
//	        return newDirectoryEngine(s.DataDir)
//	    })
//	}
//
// and the user selects it in config.toml:
//
//	[meeting]
//	voice_recognition = "directory"
//
// A minimal engine that knows a fixed set of voices and learns nothing:
//
//	type fixed struct{ people map[string]voiceid.Voice } // name -> voice
//
//	func (f *fixed) Suggest(ctx context.Context, q voiceid.Query) (map[int]voiceid.Suggestion, error) {
//	    out := map[int]voiceid.Suggestion{}
//	    for k, v := range q.Voices {
//	        for name, p := range f.people {
//	            sim := voiceid.Similarity(v.Centroid(), p.Centroid())
//	            if sim > out[k].Similarity {
//	                out[k] = voiceid.Suggestion{Match: voiceid.Match{Name: name, Profile: name, Similarity: sim}, Sure: sim >= 0.8}
//	            }
//	        }
//	    }
//	    return out, nil
//	}
//
//	func (f *fixed) Knows(ctx context.Context, model, name string) (bool, error) {
//	    _, ok := f.people[name]
//	    return ok, nil
//	}
//
//	func (f *fixed) Learn(ctx context.Context, m voiceid.Meeting) ([]string, error) { return nil, nil }
//
// Tomoe, not the engine, settles which voice gets which name (see Assign):
// one voice per person, never a name the user already gave someone else.
