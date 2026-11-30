package pdf

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
)

// PDF object model. Values are: nil (null), bool, int, float64, Name, String,
// Array, Dict, Ref and Stream.
type (
	Name   string
	String []byte
	Array  []any
	Dict   map[Name]any
	Ref    struct{ Num, Gen int }
	Stream struct {
		Dict Dict
		Raw  []byte // still encoded; aliases the file buffer
	}
	keyword string
)

const maxDepth = 100

var errSyntax = errors.New("pdf: syntax error")

type parser struct {
	b   []byte
	pos int
}

func isSpace(c byte) bool {
	return c == 0 || c == 9 || c == 10 || c == 12 || c == 13 || c == 32
}

func isDelim(c byte) bool {
	switch c {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func (p *parser) skipSpace() {
	for p.pos < len(p.b) {
		c := p.b[p.pos]
		switch {
		case isSpace(c):
			p.pos++
		case c == '%':
			for p.pos < len(p.b) && p.b[p.pos] != '\n' && p.b[p.pos] != '\r' {
				p.pos++
			}
		default:
			return
		}
	}
}

func (p *parser) hasPrefix(s string) bool {
	return bytes.HasPrefix(p.b[p.pos:], []byte(s))
}

func (p *parser) token() string {
	start := p.pos
	for p.pos < len(p.b) && !isSpace(p.b[p.pos]) && !isDelim(p.b[p.pos]) {
		p.pos++
	}
	return string(p.b[start:p.pos])
}

func (p *parser) readInt() (int, error) {
	p.skipSpace()
	start := p.pos
	for p.pos < len(p.b) && p.b[p.pos] >= '0' && p.b[p.pos] <= '9' {
		p.pos++
	}
	if start == p.pos || p.pos-start > 15 {
		return 0, errSyntax
	}
	n, _ := strconv.Atoi(string(p.b[start:p.pos]))
	return n, nil
}

func (p *parser) object(depth int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("%w: nesting too deep", errSyntax)
	}
	p.skipSpace()
	if p.pos >= len(p.b) {
		return nil, io.ErrUnexpectedEOF
	}
	switch c := p.b[p.pos]; {
	case c == '<' && p.pos+1 < len(p.b) && p.b[p.pos+1] == '<':
		p.pos += 2
		d := Dict{}
		for {
			p.skipSpace()
			if p.hasPrefix(">>") {
				p.pos += 2
				return d, nil
			}
			k, err := p.object(depth + 1)
			if err != nil {
				return nil, err
			}
			key, ok := k.(Name)
			if !ok {
				return nil, fmt.Errorf("%w: dictionary key is not a name", errSyntax)
			}
			v, err := p.object(depth + 1)
			if err != nil {
				return nil, err
			}
			if _, isKw := v.(keyword); isKw {
				return nil, fmt.Errorf("%w: missing dictionary value", errSyntax)
			}
			d[key] = v
		}
	case c == '<':
		return p.hexString()
	case c == '(':
		return p.literalString()
	case c == '[':
		p.pos++
		a := Array{}
		for {
			p.skipSpace()
			if p.pos < len(p.b) && p.b[p.pos] == ']' {
				p.pos++
				return a, nil
			}
			v, err := p.object(depth + 1)
			if err != nil {
				return nil, err
			}
			if _, isKw := v.(keyword); isKw {
				return nil, fmt.Errorf("%w: unexpected keyword in array", errSyntax)
			}
			a = append(a, v)
		}
	case c == '/':
		p.pos++
		return p.name(), nil
	case c == ')' || c == ']' || c == '>' || c == '{' || c == '}':
		return nil, fmt.Errorf("%w: unexpected %q", errSyntax, c)
	case c == '+' || c == '-' || c == '.' || (c >= '0' && c <= '9'):
		return p.number()
	}
	tok := p.token()
	switch tok {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null":
		return nil, nil
	case "":
		return nil, errSyntax
	}
	return keyword(tok), nil
}

func (p *parser) number() (any, error) {
	tok := p.token()
	if bytes.ContainsRune([]byte(tok), '.') {
		f, err := strconv.ParseFloat(tok, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: bad number %q", errSyntax, tok)
		}
		return f, nil
	}
	n, err := strconv.Atoi(tok)
	if err != nil {
		return nil, fmt.Errorf("%w: bad number %q", errSyntax, tok)
	}
	if n >= 0 && tok[0] != '+' {
		// possible indirect reference: "N G R"
		save := p.pos
		p.skipSpace()
		if g, err := p.readInt(); err == nil {
			p.skipSpace()
			if p.pos < len(p.b) && p.b[p.pos] == 'R' &&
				(p.pos+1 == len(p.b) || isSpace(p.b[p.pos+1]) || isDelim(p.b[p.pos+1])) {
				p.pos++
				return Ref{n, g}, nil
			}
		}
		p.pos = save
	}
	return n, nil
}

func (p *parser) name() Name {
	var out []byte
	for p.pos < len(p.b) && !isSpace(p.b[p.pos]) && !isDelim(p.b[p.pos]) {
		c := p.b[p.pos]
		if c == '#' && p.pos+2 < len(p.b) {
			if h, ok := hexByte(p.b[p.pos+1], p.b[p.pos+2]); ok {
				out = append(out, h)
				p.pos += 3
				continue
			}
		}
		out = append(out, c)
		p.pos++
	}
	return Name(out)
}

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

func hexByte(a, b byte) (byte, bool) {
	x, y := hexVal(a), hexVal(b)
	if x < 0 || y < 0 {
		return 0, false
	}
	return byte(x<<4 | y), true
}

func (p *parser) hexString() (any, error) {
	p.pos++ // '<'
	var out []byte
	hi := -1
	for p.pos < len(p.b) {
		c := p.b[p.pos]
		p.pos++
		switch {
		case c == '>':
			if hi >= 0 {
				out = append(out, byte(hi<<4))
			}
			return String(out), nil
		case isSpace(c):
		case hexVal(c) >= 0:
			if hi < 0 {
				hi = hexVal(c)
			} else {
				out = append(out, byte(hi<<4|hexVal(c)))
				hi = -1
			}
		default:
			return nil, fmt.Errorf("%w: bad hex string", errSyntax)
		}
	}
	return nil, io.ErrUnexpectedEOF
}

func (p *parser) literalString() (any, error) {
	p.pos++ // '('
	var out []byte
	depth := 1
	for p.pos < len(p.b) {
		c := p.b[p.pos]
		p.pos++
		switch c {
		case '(':
			depth++
			out = append(out, c)
		case ')':
			depth--
			if depth == 0 {
				return String(out), nil
			}
			out = append(out, c)
		case '\r':
			if p.pos < len(p.b) && p.b[p.pos] == '\n' {
				p.pos++
			}
			out = append(out, '\n')
		case '\\':
			if p.pos >= len(p.b) {
				return nil, io.ErrUnexpectedEOF
			}
			e := p.b[p.pos]
			p.pos++
			switch e {
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case '\r':
				if p.pos < len(p.b) && p.b[p.pos] == '\n' {
					p.pos++
				}
			case '\n':
			case '0', '1', '2', '3', '4', '5', '6', '7':
				v := int(e - '0')
				for i := 0; i < 2 && p.pos < len(p.b) && p.b[p.pos] >= '0' && p.b[p.pos] <= '7'; i++ {
					v = v*8 + int(p.b[p.pos]-'0')
					p.pos++
				}
				out = append(out, byte(v))
			default:
				out = append(out, e)
			}
		default:
			out = append(out, c)
		}
	}
	return nil, io.ErrUnexpectedEOF
}

// ---- writing ----

func writeName(buf *bytes.Buffer, n Name) {
	buf.WriteByte('/')
	for i := range len(n) {
		c := n[i]
		if c <= ' ' || c > '~' || c == '#' || isDelim(c) {
			fmt.Fprintf(buf, "#%02X", c)
		} else {
			buf.WriteByte(c)
		}
	}
}

func writeString(buf *bytes.Buffer, s String) {
	plain := true
	for _, c := range s {
		if c < ' ' || c > '~' || c == '(' || c == ')' || c == '\\' {
			plain = false
			break
		}
	}
	if plain {
		buf.WriteByte('(')
		buf.Write(s)
		buf.WriteByte(')')
		return
	}
	buf.WriteByte('<')
	for _, c := range s {
		fmt.Fprintf(buf, "%02X", c)
	}
	buf.WriteByte('>')
}

// write serialises a non-stream object deterministically.
func write(buf *bytes.Buffer, o any) error {
	switch v := o.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		buf.WriteString(strconv.FormatBool(v))
	case int:
		buf.WriteString(strconv.Itoa(v))
	case float64:
		buf.WriteString(strconv.FormatFloat(v, 'f', -1, 64))
	case Name:
		writeName(buf, v)
	case String:
		writeString(buf, v)
	case Ref:
		fmt.Fprintf(buf, "%d %d R", v.Num, v.Gen)
	case Array:
		buf.WriteByte('[')
		for i, e := range v {
			if i > 0 {
				buf.WriteByte(' ')
			}
			if err := write(buf, e); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case Dict:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, string(k))
		}
		sort.Strings(keys)
		buf.WriteString("<<")
		for _, k := range keys {
			buf.WriteByte(' ')
			writeName(buf, Name(k))
			buf.WriteByte(' ')
			if err := write(buf, v[Name(k)]); err != nil {
				return err
			}
		}
		buf.WriteString(" >>")
	default:
		return fmt.Errorf("pdf: cannot serialise %T", o)
	}
	return nil
}

func serialise(o any) ([]byte, error) {
	var b bytes.Buffer
	if err := write(&b, o); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func copyDict(d Dict) Dict {
	out := make(Dict, len(d)+4)
	for k, v := range d {
		out[k] = v
	}
	return out
}

func toInt(o any) (int, bool) {
	switch v := o.(type) {
	case int:
		return v, true
	case float64:
		if v == float64(int(v)) {
			return int(v), true
		}
	}
	return 0, false
}
