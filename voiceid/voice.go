package voiceid

import "math"

// Voice is a set of speaker fingerprints (embeddings from one speaker
// model): their sum, each one L2-normalized, and how many. Its direction
// is the voice.
type Voice struct {
	Sum []float32 `json:"sum"`
	N   int       `json:"n"`
}

// Add adds a fingerprint.
func (v *Voice) Add(emb []float32) {
	if v.Sum == nil {
		v.Sum = make([]float32, len(emb))
	}
	if len(emb) != len(v.Sum) {
		return
	}
	for i, x := range emb {
		v.Sum[i] += x
	}
	v.N++
}

// Merge adds another voice's fingerprints.
func (v *Voice) Merge(o Voice) {
	if o.N == 0 {
		return
	}
	if v.Sum == nil {
		v.Sum = make([]float32, len(o.Sum))
	}
	if len(o.Sum) != len(v.Sum) {
		return
	}
	for i, x := range o.Sum {
		v.Sum[i] += x
	}
	v.N += o.N
}

// Centroid is the voice's direction, L2-normalized (nil if empty).
func (v Voice) Centroid() []float32 {
	var s float64
	for _, x := range v.Sum {
		s += float64(x) * float64(x)
	}
	if v.N == 0 || s == 0 {
		return nil
	}
	s = math.Sqrt(s)
	out := make([]float32, len(v.Sum))
	for i, x := range v.Sum {
		out[i] = float32(float64(x) / s)
	}
	return out
}

// Similarity is the cosine similarity of two centroids (-2 if either is
// missing or they differ in size: another speaker model's).
func Similarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return -2
	}
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}
