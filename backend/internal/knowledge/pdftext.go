package knowledge

import (
	"sort"
	"strings"

	"github.com/ledongthuc/pdf"
)

// Posição de cada letra de uma página de PDF. A biblioteca não conhece a largura das letras de
// fontes compostas (Type0, as que Chrome, LibreOffice e a maioria dos geradores atuais usam),
// então não dá para saber onde uma palavra termina e a seguinte começa. Aqui o conteúdo da
// página é interpretado de novo, lendo as larguras do próprio arquivo.

type pdfGlyph struct {
	s          string
	x, y, w, h float64 // h: tamanho da fonte na página
}

type pdfMatrix [3][3]float64

var pdfIdent = pdfMatrix{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}

func (a pdfMatrix) mul(b pdfMatrix) pdfMatrix {
	var c pdfMatrix
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			for k := 0; k < 3; k++ {
				c[i][j] += a[i][k] * b[k][j]
			}
		}
	}
	return c
}

func pdfTranslate(tx, ty float64) pdfMatrix { return pdfMatrix{{1, 0, 0}, {0, 1, 0}, {tx, ty, 1}} }

// pdfFont guarda o que é preciso para medir e decodificar o texto de uma fonte.
type pdfFont struct {
	font      pdf.Font
	enc       pdf.TextEncoding
	composite bool            // códigos de 2 bytes
	widths    map[int]float64 // largura por código (fontes compostas)
	defWidth  float64
}

func newPDFFont(f pdf.Font) *pdfFont {
	pf := &pdfFont{font: f, enc: f.Encoder(), defWidth: 1000}
	if f.V.Key("Subtype").Name() != "Type0" {
		return pf
	}
	pf.composite = true
	pf.widths = map[int]float64{}
	d := f.V.Key("DescendantFonts").Index(0)
	if dw := d.Key("DW"); dw.Kind() == pdf.Integer || dw.Kind() == pdf.Real {
		pf.defWidth = dw.Float64()
	}
	// W: [c [w1 w2 …]  cPrimeiro cÚltimo w  …]
	w := d.Key("W")
	for i := 0; i < w.Len(); {
		first := int(w.Index(i).Int64())
		next := w.Index(i + 1)
		if next.Kind() == pdf.Array {
			for j := 0; j < next.Len(); j++ {
				pf.widths[first+j] = next.Index(j).Float64()
			}
			i += 2
			continue
		}
		last, width := int(next.Int64()), w.Index(i+2).Float64()
		for c := first; c <= last && c-first < 70000; c++ {
			pf.widths[c] = width
		}
		i += 3
	}
	return pf
}

// codes separa o texto bruto em códigos de letra, com a largura (em milésimos) de cada um.
func (pf *pdfFont) codes(raw string, each func(text string, width float64, isSpace bool)) {
	step := 1
	if pf.composite {
		step = 2
	}
	for i := 0; i+step <= len(raw); i += step {
		chunk := raw[i : i+step]
		code := int(chunk[0])
		if step == 2 {
			code = int(chunk[0])<<8 | int(chunk[1])
		}
		width := pf.defWidth
		if pf.composite {
			if w, ok := pf.widths[code]; ok {
				width = w
			}
		} else if width = pf.font.Width(code); width == 0 {
			width = 500 // fonte sem tabela de larguras: meia altura é uma média razoável
		}
		text := chunk
		if pf.enc != nil {
			text = pf.enc.Decode(chunk)
		}
		each(text, width, step == 1 && code == 32)
	}
}

// pdfPageGlyphs devolve as letras da página com posição e largura.
func pdfPageGlyphs(p pdf.Page) []pdfGlyph {
	strm := p.V.Key("Contents")
	if p.V.IsNull() || strm.Kind() == pdf.Null {
		return nil
	}
	type gstate struct {
		tc, tw, th, tl, tfs, trise float64
		font                       *pdfFont
		tm, tlm, ctm               pdfMatrix
	}
	g := gstate{th: 1, ctm: pdfIdent, tm: pdfIdent, tlm: pdfIdent}
	var stack []gstate
	fonts := map[string]*pdfFont{}
	var out []pdfGlyph

	show := func(raw string) {
		if g.font == nil {
			return
		}
		g.font.codes(raw, func(text string, width float64, isSpace bool) {
			trm := pdfMatrix{{g.tfs * g.th, 0, 0}, {0, g.tfs, 0}, {0, g.trise, 1}}.mul(g.tm).mul(g.ctm)
			out = append(out, pdfGlyph{s: text, x: trm[2][0], y: trm[2][1], w: width / 1000 * trm[0][0], h: trm[1][1]})
			tx := width/1000*g.tfs + g.tc
			if isSpace {
				tx += g.tw
			}
			g.tm = pdfTranslate(tx*g.th, 0).mul(g.tm)
		})
	}
	nextLine := func() {
		g.tlm = pdfTranslate(0, -g.tl).mul(g.tlm)
		g.tm = g.tlm
	}
	matrixOf := func(args []pdf.Value) pdfMatrix {
		var m pdfMatrix
		for i := 0; i < 6; i++ {
			m[i/2][i%2] = args[i].Float64()
		}
		m[2][2] = 1
		return m
	}

	pdf.Interpret(strm, func(stk *pdf.Stack, op string) {
		n := stk.Len()
		args := make([]pdf.Value, n)
		for i := n - 1; i >= 0; i-- {
			args[i] = stk.Pop()
		}
		switch op {
		case "cm":
			if len(args) == 6 {
				g.ctm = matrixOf(args).mul(g.ctm)
			}
		case "q":
			stack = append(stack, g)
		case "Q":
			if len(stack) > 0 {
				g = stack[len(stack)-1]
				stack = stack[:len(stack)-1]
			}
		case "BT":
			g.tm, g.tlm = pdfIdent, pdfIdent
		case "T*":
			nextLine()
		case "Tc":
			if len(args) == 1 {
				g.tc = args[0].Float64()
			}
		case "Tw":
			if len(args) == 1 {
				g.tw = args[0].Float64()
			}
		case "Tz":
			if len(args) == 1 {
				g.th = args[0].Float64() / 100
			}
		case "TL":
			if len(args) == 1 {
				g.tl = args[0].Float64()
			}
		case "Ts":
			if len(args) == 1 {
				g.trise = args[0].Float64()
			}
		case "TD", "Td":
			if len(args) == 2 {
				if op == "TD" {
					g.tl = -args[1].Float64()
				}
				g.tlm = pdfTranslate(args[0].Float64(), args[1].Float64()).mul(g.tlm)
				g.tm = g.tlm
			}
		case "Tm":
			if len(args) == 6 {
				g.tm = matrixOf(args)
				g.tlm = g.tm
			}
		case "Tf":
			if len(args) == 2 {
				name := args[0].Name()
				if fonts[name] == nil {
					fonts[name] = newPDFFont(p.Font(name))
				}
				g.font, g.tfs = fonts[name], args[1].Float64()
			}
		case "\"":
			if len(args) == 3 {
				g.tw, g.tc = args[0].Float64(), args[1].Float64()
				nextLine()
				show(args[2].RawString())
			}
		case "'":
			if len(args) == 1 {
				nextLine()
				show(args[0].RawString())
			}
		case "Tj":
			if len(args) == 1 {
				show(args[0].RawString())
			}
		case "TJ":
			if len(args) == 1 {
				v := args[0]
				for i := 0; i < v.Len(); i++ {
					if x := v.Index(i); x.Kind() == pdf.String {
						show(x.RawString())
					} else {
						g.tm = pdfTranslate(-x.Float64()/1000*g.tfs*g.th, 0).mul(g.tm)
					}
				}
			}
		}
	})
	return out
}

// pdfLines agrupa as letras em linhas (pela altura) e monta o texto de cada uma, da esquerda
// para a direita, pondo espaço onde há um vão entre o fim de uma letra e o começo da seguinte.
func pdfLines(glyphs []pdfGlyph) []string {
	sort.SliceStable(glyphs, func(a, b int) bool {
		if d := glyphs[a].y - glyphs[b].y; d > 2 || d < -2 {
			return d > 0
		}
		return glyphs[a].x < glyphs[b].x
	})
	var lines []string
	var line strings.Builder
	lastY, end := 0.0, 0.0
	flush := func() {
		if s := oneLine(line.String()); s != "" {
			lines = append(lines, s)
		}
		line.Reset()
	}
	for i, g := range glyphs {
		size := g.h
		if size < 0 {
			size = -size
		}
		if i > 0 && (lastY-g.y > 2 || g.y-lastY > 2) {
			flush()
		} else if i > 0 && g.x-end > size*0.2 {
			line.WriteString(" ")
		}
		line.WriteString(g.s)
		lastY, end = g.y, g.x+g.w
	}
	flush()
	return lines
}
