// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"regexp"
	"strings"
	"unicode"
)

// maths reads the math of a block's text as MathJax finds it on the
// page: between $$ it is display math and left out, between $ it is
// inline math and read as words, or left out when it cannot be. A $
// written \$ is a dollar sign. Two dollar signs around prose, as in
// "$10 a day, and $7,000 a year", are prices that the page's math
// delimiters happen to pair, and stay as written.
func maths(s, lang string) string {
	if !strings.Contains(s, "$") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		switch {
		case strings.HasPrefix(s[i:], `\$`):
			b.WriteByte('$')
			i += 2
		case strings.HasPrefix(s[i:], "$$"):
			end := strings.Index(s[i+2:], "$$")
			if end < 0 {
				b.WriteString(s[i:])
				return b.String()
			}
			b.WriteByte(' ')
			i += 2 + end + 2
		case s[i] == '$':
			end := closing(s, i+1)
			if end < 0 {
				b.WriteString(s[i:])
				return b.String()
			}
			src := s[i+1 : end]
			switch {
			case prose(src):
				b.WriteString(s[i : end+1])
			default:
				if words, ok := spokenMath(src, lang); ok {
					b.WriteString(words)
				} else {
					b.WriteByte(' ')
				}
			}
			i = end + 1
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String()
}

// closing is where the $ that closes inline math opened before from is,
// or -1: the next one not written \$ and not part of $$.
func closing(s string, from int) int {
	for i := from; i < len(s); i++ {
		switch {
		case s[i] == '\\':
			i++
		case s[i] == '$':
			if i == from {
				return -1 // $$ is display math, handled by the caller
			}
			return i
		}
	}
	return -1
}

var (
	texCommand = regexp.MustCompile(`\\[a-zA-Z]+(\{[^{}]*\})?`)
	word3      = regexp.MustCompile(`[A-Za-z]{3,}`)
)

// prose reports whether what stands between two dollar signs is words
// rather than math: two or more words of three letters or more, outside
// TeX's commands.
func prose(src string) bool {
	return len(word3.FindAllString(texCommand.ReplaceAllString(src, " "), 3)) >= 2
}

// mostWords is the most words inline math is read in. Longer math is a
// formula to look at, and reading it aloud loses the sentence.
const mostWords = 24

// spokenMath reads TeX math as words in lang: x_1 is "x 1", \alpha is
// "alpha", \frac{a}{b} is "a over b" (zh: "b 分之 a"), x^2 is "x squared".
// It knows the common letters, operators, relations and functions; ok
// is false when the math has anything else, or is too long to read.
func spokenMath(src, lang string) (string, bool) {
	p := &texParser{toks: tokenize(src), zh: lang == "zh", ok: true}
	words := p.expr(false)
	if !p.ok || len(words) == 0 || len(words) > mostWords {
		return "", false
	}
	var b strings.Builder
	for i, w := range words {
		if i > 0 && w != "," {
			b.WriteByte(' ')
		}
		b.WriteString(w)
	}
	return b.String(), true
}

// A tok is one token of TeX: a command such as \alpha or \,, or a single
// character, or a number.
type tok struct {
	s   string
	cmd bool
}

func tokenize(src string) []tok {
	var out []tok
	rs := []rune(src)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case unicode.IsSpace(r):
		case r == '\\' && i+1 < len(rs) && unicode.IsLetter(rs[i+1]):
			j := i + 1
			for j < len(rs) && unicode.IsLetter(rs[j]) {
				j++
			}
			out = append(out, tok{s: string(rs[i+1 : j]), cmd: true})
			i = j - 1
		case r == '\\' && i+1 < len(rs):
			out = append(out, tok{s: string(rs[i+1]), cmd: true})
			i++
		case unicode.IsDigit(r):
			j := i
			for j < len(rs) && (unicode.IsDigit(rs[j]) || rs[j] == '.' && j+1 < len(rs) && unicode.IsDigit(rs[j+1])) {
				j++
			}
			out = append(out, tok{s: string(rs[i:j])})
			i = j - 1
		default:
			out = append(out, tok{s: string(r)})
		}
	}
	return out
}

// texParser reads a list of tokens as words.
type texParser struct {
	toks []tok
	i    int
	zh   bool
	ok   bool
}

func (p *texParser) peek() (tok, bool) {
	if p.i < len(p.toks) {
		return p.toks[p.i], true
	}
	return tok{}, false
}

// say is the word for en or zh.
func (p *texParser) say(en, zh string) string {
	if p.zh {
		return zh
	}
	return en
}

// expr reads terms up to the end, or up to the } that closes a group.
func (p *texParser) expr(group bool) []string {
	var words []string
	prev := false // the last term was something a ( applies to, as in f(x)
	for p.ok {
		t, more := p.peek()
		if !more {
			if group {
				p.ok = false
			}
			return words
		}
		if !t.cmd && t.s == "}" {
			if !group {
				p.ok = false
				return words
			}
			p.i++
			return words
		}
		if !t.cmd && (t.s == "(" || t.s == "[") {
			p.i++
			if prev && !p.zh {
				words = append(words, "of")
			}
			prev = false
			continue
		}
		w, applies := p.term()
		words = append(words, w...)
		prev = applies
	}
	return words
}

// term reads one atom with its subscript, superscript and primes.
func (p *texParser) term() (words []string, applies bool) {
	base, applies := p.atom()
	for p.ok {
		t, more := p.peek()
		if !more || t.cmd && t.s != "prime" || !t.cmd && t.s != "_" && t.s != "^" && t.s != "'" {
			break
		}
		p.i++
		switch {
		case t.s == "'" || t.s == "prime":
			base = append(base, "prime")
		case t.s == "_":
			base = append(base, p.arg()...)
			applies = true
		case t.s == "^":
			base = p.power(base)
			applies = false
		}
	}
	return base, applies
}

// power reads a superscript of base.
func (p *texParser) power(base []string) []string {
	start := p.i
	exp := p.arg()
	src := ""
	for _, t := range p.toks[start:p.i] {
		src += t.s
	}
	switch strings.Trim(src, "{}") {
	case "2":
		return append(base, p.say("squared", "的平方"))
	case "3":
		return append(base, p.say("cubed", "的立方"))
	case "-1":
		return append(base, p.say("inverse", "的逆"))
	case "top", "T", "intercal":
		return append(base, p.say("transpose", "的转置"))
	case "*", "ast":
		return append(base, p.say("star", "星"))
	case "prime":
		return append(base, "prime")
	}
	if p.zh {
		return append(append(append(base, "的"), exp...), "次方")
	}
	return append(append(base, "to the"), exp...)
}

// arg reads the argument of a command or a script: a group or one atom.
func (p *texParser) arg() []string {
	t, more := p.peek()
	if !more {
		p.ok = false
		return nil
	}
	if !t.cmd && t.s == "{" {
		p.i++
		return p.expr(true)
	}
	w, _ := p.atom()
	return w
}

// raw reads a group as the text in it, for \text{...}.
func (p *texParser) raw() []string {
	t, more := p.peek()
	if !more || t.cmd || t.s != "{" {
		p.ok = false
		return nil
	}
	p.i++
	var b strings.Builder
	for depth := 1; ; p.i++ {
		t, more := p.peek()
		if !more {
			p.ok = false
			return nil
		}
		switch {
		case !t.cmd && t.s == "{":
			depth++
		case !t.cmd && t.s == "}":
			depth--
			if depth == 0 {
				p.i++
				return strings.Fields(b.String())
			}
		case t.cmd:
			b.WriteString(" ")
			continue
		}
		b.WriteString(t.s)
	}
}

var greek = map[string]bool{
	"alpha": true, "beta": true, "gamma": true, "delta": true, "epsilon": true, "varepsilon": true,
	"zeta": true, "eta": true, "theta": true, "vartheta": true, "iota": true, "kappa": true,
	"lambda": true, "mu": true, "nu": true, "xi": true, "pi": true, "varpi": true, "rho": true,
	"varrho": true, "sigma": true, "varsigma": true, "tau": true, "upsilon": true, "phi": true,
	"varphi": true, "chi": true, "psi": true, "omega": true,
	"Gamma": true, "Delta": true, "Theta": true, "Lambda": true, "Xi": true, "Pi": true,
	"Sigma": true, "Upsilon": true, "Phi": true, "Psi": true, "Omega": true,
}

// functions are read by their names.
var functions = map[string]bool{
	"log": true, "ln": true, "exp": true, "sin": true, "cos": true, "tan": true, "max": true,
	"min": true, "arg": true, "lim": true, "det": true, "Pr": true, "sup": true, "inf": true,
	"deg": true, "gcd": true, "dim": true, "ker": true,
}

// symbols are the commands and characters read as a word, in English and
// in Chinese.
var symbols = map[string][2]string{
	"=": {"equals", "等于"}, "+": {"plus", "加"}, "-": {"minus", "减"}, "−": {"minus", "减"},
	"pm": {"plus or minus", "正负"}, "cdot": {"times", "乘以"}, "times": {"times", "乘以"},
	"*": {"times", "乘以"}, "/": {"over", "除以"}, "<": {"less than", "小于"}, ">": {"greater than", "大于"},
	"le": {"less than or equal to", "小于等于"}, "leq": {"less than or equal to", "小于等于"},
	"ge": {"greater than or equal to", "大于等于"}, "geq": {"greater than or equal to", "大于等于"},
	"≤": {"less than or equal to", "小于等于"}, "≥": {"greater than or equal to", "大于等于"},
	"ne": {"is not equal to", "不等于"}, "neq": {"is not equal to", "不等于"}, "≠": {"is not equal to", "不等于"},
	"approx": {"is approximately", "约等于"}, "≈": {"is approximately", "约等于"},
	"propto": {"is proportional to", "正比于"}, "equiv": {"is equivalent to", "恒等于"},
	"to": {"tends to", "趋于"}, "rightarrow": {"tends to", "趋于"}, "→": {"tends to", "趋于"},
	"Rightarrow": {"implies", "推出"}, "Longrightarrow": {"implies", "推出"}, "implies": {"implies", "推出"},
	"iff": {"if and only if", "当且仅当"}, "Leftrightarrow": {"if and only if", "当且仅当"},
	"Longleftrightarrow": {"if and only if", "当且仅当"},
	"in":                 {"in", "属于"}, "notin": {"not in", "不属于"}, "subset": {"is a subset of", "包含于"},
	"subseteq": {"is a subset of", "包含于"}, "cup": {"union", "并"}, "cap": {"intersect", "交"},
	"forall": {"for all", "对所有"}, "exists": {"there exists", "存在"}, "neg": {"not", "非"},
	"lnot": {"not", "非"}, "wedge": {"and", "且"}, "land": {"and", "且"}, "vee": {"or", "或"},
	"lor": {"or", "或"}, "infty": {"infinity", "无穷"}, "partial": {"partial", "偏"},
	"nabla": {"nabla", "nabla"}, "succ": {"is preferred to", "优于"}, "prec": {"is less preferred than", "劣于"},
	"mid": {"given", "给定"}, "ldots": {"and so on", "等等"}, "dots": {"and so on", "等等"},
	"cdots": {"and so on", "等等"}, "!": {"factorial", "的阶乘"}, ",": {",", ","},
	"%": {"percent", "%"},
}

// silent are commands and characters that are not read: spacing, sizes
// of delimiters, and the delimiters themselves.
var silent = map[string]bool{
	",": true, ";": true, ":": true, "!": true, " ": true, "quad": true, "qquad": true,
	"left": true, "right": true, "big": true, "Big": true, "bigg": true, "Bigg": true,
	"bigl": true, "bigr": true, "Bigl": true, "Bigr": true, "displaystyle": true, "limits": true,
	"{": true, "}": true, "|": true, "vert": true, "lvert": true, "rvert": true,
}

// atom reads one atom: a letter, a number, a symbol, a group, or a
// command with its arguments. applies says that a ( after it is read as
// "of", as after f or \log.
func (p *texParser) atom() (words []string, applies bool) {
	t, more := p.peek()
	if !more {
		p.ok = false
		return nil, false
	}
	p.i++
	if !t.cmd {
		r := []rune(t.s)[0]
		switch {
		case t.s == "{":
			return p.expr(true), true
		case unicode.IsDigit(r):
			return []string{t.s}, false
		case unicode.IsLetter(r) && r < 0x80:
			return []string{t.s}, true
		case t.s == ")" || t.s == "]" || t.s == "|" || t.s == "~" || t.s == "&" || t.s == ";" || t.s == ":":
			return nil, true
		case t.s == ".":
			return nil, false
		}
		if w, ok := symbols[t.s]; ok {
			return []string{p.say(w[0], w[1])}, false
		}
		p.ok = false
		return nil, false
	}
	switch name := t.s; {
	case greek[name]:
		return []string{name}, true
	case functions[name]:
		return []string{name}, true
	case silent[name]:
		return nil, false
	case name == "$" || name == "%" || name == "#" || name == "&" || name == "_":
		if name == "%" {
			return []string{p.say("percent", "%")}, false
		}
		return nil, false
	case name == "frac" || name == "dfrac" || name == "tfrac":
		num, den := p.arg(), p.arg()
		if p.zh {
			return append(append(den, "分之"), num...), false
		}
		return append(append(num, "over"), den...), false
	case name == "sqrt":
		if t, more := p.peek(); more && !t.cmd && t.s == "[" {
			p.ok = false // an nth root
			return nil, false
		}
		x := p.arg()
		return append([]string{p.say("the square root of", "根号")}, x...), false
	case name == "text" || name == "textrm" || name == "textit" || name == "textbf" || name == "mbox" || name == "operatorname":
		return p.raw(), true
	case name == "mathrm" || name == "mathit" || name == "mathbf" || name == "mathcal" || name == "mathbb" ||
		name == "mathsf" || name == "mathtt" || name == "mathscr" || name == "mathfrak" || name == "boldsymbol" || name == "bm":
		return p.arg(), true
	case name == "hat" || name == "widehat":
		return append(p.arg(), "hat"), true
	case name == "bar" || name == "overline":
		return append(p.arg(), "bar"), true
	case name == "tilde" || name == "widetilde":
		return append(p.arg(), "tilde"), true
	case name == "dot":
		return append(p.arg(), "dot"), true
	case name == "vec":
		return append([]string{p.say("vector", "向量")}, p.arg()...), true
	case name == "sum" || name == "prod":
		return p.bigOperator(name), false
	}
	if w, ok := symbols[t.s]; ok {
		return []string{p.say(w[0], w[1])}, false
	}
	p.ok = false
	return nil, false
}

// bigOperator reads a sum or a product with its limits: \sum_{i} is "the
// sum over i of", \sum_{i=1}^{n} "the sum from i equals 1 to n of".
func (p *texParser) bigOperator(name string) []string {
	var sub, sup []string
	for {
		t, more := p.peek()
		if !more || t.cmd && t.s != "limits" || !t.cmd && t.s != "_" && t.s != "^" {
			break
		}
		p.i++
		switch t.s {
		case "_":
			sub = p.arg()
		case "^":
			sup = p.arg()
		}
	}
	what := p.say("the sum", "求和")
	if name == "prod" {
		what = p.say("the product", "求积")
	}
	if p.zh {
		var out []string
		switch {
		case sub != nil && sup != nil:
			out = append(append(append(append([]string{"对"}, sub...), "到"), sup...), what)
		case sub != nil:
			out = append(append([]string{"对"}, sub...), what)
		default:
			out = []string{what}
		}
		return out
	}
	out := []string{what}
	switch {
	case sub != nil && sup != nil:
		out = append(append(append(append(out, "from"), sub...), "to"), sup...)
	case sub != nil:
		out = append(append(out, "over"), sub...)
	}
	return append(out, "of")
}
