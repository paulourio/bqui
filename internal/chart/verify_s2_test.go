package chart

import (
	"math"
	"testing"
)

func TestRepro_S2_10_SubnormalDomainHalvingUnderflow(t *testing.T) {
	sub := math.SmallestNonzeroFloat64 // ~5e-324

	s1 := Scale{Domain: Domain{0, sub}, From: 0, To: 100}
	if p0, p1 := s1.Pos(0), s1.Pos(sub); p0 != 0 || p1 != 100 {
		t.Errorf("Scale[0, 5e-324]: Pos(0)=%v, Pos(5e-324)=%v; want 0 and 100", p0, p1)
	}

	s2 := Scale{Domain: Domain{0, 2 * sub}, From: 0, To: 100}
	if pm := s2.Pos(sub); pm != 50 {
		t.Errorf("Scale[0, 1e-323]: Pos(5e-324)=%v; want 50", pm)
	}
	if v := s1.Value(100); v != sub {
		t.Errorf("Scale[0, 5e-324].Value(100)=%v; want %v", v, sub)
	}
	if c := columnOf(sub, Domain{0, 2 * sub}, 10); c != 5 {
		t.Errorf("columnOf(5e-324, [0, 1e-323], 10)=%d; want 5", c)
	}

	ax := Linear(Domain{0, sub}, Space{ExtentPx: 400}, LinearOptions{})
	if ax.Scale.Domain.Min < 0 || ax.Scale.Domain.Max > 1e-300 {
		t.Errorf("Linear([0, 5e-324]) collapsed non-zero domain to %+v", ax.Scale.Domain)
	}
}
