// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import "testing"

func TestSpokenMath(t *testing.T) {
	for _, c := range []struct{ lang, tex, want string }{
		{"en", `x`, "x"},
		{"en", `c_i \in \mathcal{U}`, "c i in U"},
		{"en", `|\mathcal{U}| \geq 2`, "U greater than or equal to 2"},
		{"en", `\frac{a}{b}`, "a over b"},
		{"zh", `\frac{a}{b}`, "b 分之 a"},
		{"en", `(g-w)/(g-p)`, "g minus w over g minus p"},
		{"en", `p < w < g`, "p less than w less than g"},
		{"en", `x^2`, "x squared"},
		{"en", `e^{-x}`, "e to the minus x"},
		{"zh", `x^n`, "x 的 n 次方"},
		{"en", `r_i(t)`, "r i of t"},
		{"en", `\alpha \to \beta`, "alpha tends to beta"},
		{"en", `\sum_{i=1}^{n} x_i`, "the sum from i equals 1 to n of x i"},
		{"en", `\sqrt{2}`, "the square root of 2"},
		{"en", `P(A \mid B)`, "P of A given B"},
		{"en", `\hat{\theta}`, "theta hat"},
		{"en", `\text{if } x`, "if x"},
	} {
		got, ok := spokenMath(c.tex, c.lang)
		if !ok || got != c.want {
			t.Errorf("%s %s = %q, %v; want %q", c.lang, c.tex, got, ok, c.want)
		}
	}
	for _, tex := range []string{`\sqrt[3]{x}`, `\begin{matrix} a \end{matrix}`, `\unknown{x}`, `{`} {
		if got, ok := spokenMath(tex, "en"); ok {
			t.Errorf("%s = %q; want it left out", tex, got)
		}
	}
}

func TestMathsTellsProseBetweenDollars(t *testing.T) {
	in := `paid $10–20 daily overages. One team's $7,000 bill`
	if got := maths(in, "en"); got != in {
		t.Errorf("maths(%q) = %q", in, got)
	}
	if got := maths(`a $x$ b $$y$$ c`, "en"); got != "a x b   c" {
		t.Errorf("maths = %q", got)
	}
}
