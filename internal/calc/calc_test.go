package calc

import (
	"math"
	"testing"
)

func TestEval(t *testing.T) {
	for in, want := range map[string]float64{"2^10": 1024, "(255-15)/8": 30, "28+1.5%": 28.42, "200-10%": 180, "200*15%": 30, "7%4": 3, "-2^2": -4, "2^3^2": 512,
		"sqrt(16)+abs(-2)": 6, "1.5e3": 1500, "2*pi": 2 * math.Pi, "50%": .5, "10-2-3": 5} {
		if v, err := Eval(in); err != nil || math.Abs(v-want) > 1e-9 {
			t.Errorf("%s = %v, %v; want %v", in, v, err, want)
		}
	}
	for _, in := range []string{"", "1/0", "2+", "(1", "foo(2)", "ln(0)", "1 2)"} {
		if v, err := Eval(in); err == nil {
			t.Errorf("%s = %v, want an error", in, v)
		}
	}
}
