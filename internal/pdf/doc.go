package pdf

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
)

// Errors returned by Open and Embed.
var (
	ErrNotPDF    = errors.New("not a PDF file")
	ErrEncrypted = errors.New("encrypted PDFs are not supported")
	ErrDamaged   = errors.New("PDF structure is damaged or unsupported")
)

const maxInflate = 256 << 20

type xrefEntry struct {
	kind uint8 // 0 free, 1 in file, 2 inside an object stream
	a, b int   // kind 1: offset, generation; kind 2: stream object number, index
}

type objStm struct {
	data []byte
	nums []int
	offs []int
	// first is the offset of the first object inside data.
	first int
}

// Doc is a read-only view of a PDF's cross-reference structure.
type Doc struct {
	data      []byte
	base      int // offset of "%PDF-" (offsets in the file are relative to it)
	xref      map[int]xrefEntry
	trailer   Dict
	lastIsStm bool // newest xref section is an xref stream
	startXref int  // offset (relative to base) of the newest xref section
	size      int  // next free object number
	cache     map[int]any
	stms      map[int]*objStm
	depth     int
}

func damaged(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrDamaged, fmt.Sprintf(format, a...))
}

// Open parses the cross-reference data of a PDF.
func Open(data []byte) (*Doc, error) {
	head := data[:min(len(data), 1024)]
	base := bytes.Index(head, []byte("%PDF-"))
	if base < 0 {
		return nil, ErrNotPDF
	}
	d := &Doc{
		data:    data,
		base:    base,
		xref:    map[int]xrefEntry{},
		trailer: Dict{},
		cache:   map[int]any{},
		stms:    map[int]*objStm{},
	}
	tail := data[max(0, len(data)-2048):]
	i := bytes.LastIndex(tail, []byte("startxref"))
	if i < 0 {
		return nil, damaged("startxref not found")
	}
	p := &parser{b: tail, pos: i + len("startxref")}
	off, err := p.readInt()
	if err != nil {
		return nil, damaged("bad startxref")
	}
	d.startXref = off

	visited := map[int]bool{}
	for next, first := off, true; ; first = false {
		if visited[next] || len(visited) > 4096 {
			return nil, damaged("cross-reference loop")
		}
		visited[next] = true
		prev, ok, err := d.loadSection(next, first)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		next = prev
	}

	if _, ok := d.trailer["Encrypt"]; ok {
		return nil, ErrEncrypted
	}
	if _, ok := d.trailer["Root"].(Ref); !ok {
		return nil, damaged("missing /Root")
	}
	if n, ok := toInt(d.trailer["Size"]); ok {
		d.size = n
	}
	for n := range d.xref {
		d.size = max(d.size, n+1)
	}
	return d, nil
}

func (d *Doc) mergeTrailer(t Dict) {
	for k, v := range t {
		if _, ok := d.trailer[k]; !ok {
			d.trailer[k] = v
		}
	}
}

func (d *Doc) setEntry(num int, e xrefEntry) {
	if _, ok := d.xref[num]; !ok {
		d.xref[num] = e
	}
}

// loadSection reads one xref section (table or stream) at rel offset off.
func (d *Doc) loadSection(off int, first bool) (prev int, hasPrev bool, err error) {
	pos := off + d.base
	if off < 0 || pos >= len(d.data) {
		return 0, false, damaged("xref offset %d out of range", off)
	}
	p := &parser{b: d.data, pos: pos}
	p.skipSpace()
	var trailer Dict
	var entries map[int]xrefEntry
	if p.hasPrefix("xref") {
		p.pos += 4
		trailer, entries, err = d.readTable(p)
		if err != nil {
			return 0, false, err
		}
		if x, ok := toInt(trailer["XRefStm"]); ok {
			// Hybrid file: the stream supplies objects the table lists as free.
			_, extra, err := d.readStreamSection(x)
			if err != nil {
				return 0, false, err
			}
			for n, e := range extra {
				if cur, ok := entries[n]; !ok || cur.kind == 0 {
					entries[n] = e
				}
			}
		}
	} else {
		if first {
			d.lastIsStm = true
		}
		trailer, entries, err = d.readStreamSection(off)
		if err != nil {
			return 0, false, err
		}
	}
	for n, e := range entries {
		d.setEntry(n, e)
	}
	d.mergeTrailer(trailer)
	pv, ok := toInt(trailer["Prev"])
	return pv, ok, nil
}

func (d *Doc) readTable(p *parser) (Dict, map[int]xrefEntry, error) {
	entries := map[int]xrefEntry{}
	set := func(n int, e xrefEntry) {
		if _, ok := entries[n]; !ok {
			entries[n] = e
		}
	}
	for {
		p.skipSpace()
		if p.hasPrefix("trailer") {
			p.pos += len("trailer")
			break
		}
		start, err := p.readInt()
		if err != nil {
			return nil, nil, damaged("bad xref subsection")
		}
		count, err := p.readInt()
		if err != nil || count > len(d.data) {
			return nil, nil, damaged("bad xref subsection")
		}
		for i := range count {
			off, err1 := p.readInt()
			gen, err2 := p.readInt()
			p.skipSpace()
			if err1 != nil || err2 != nil || p.pos >= len(p.b) {
				return nil, nil, damaged("bad xref entry")
			}
			t := p.b[p.pos]
			p.pos++
			switch t {
			case 'n':
				if off == 0 {
					set(start+i, xrefEntry{kind: 0})
				} else {
					set(start+i, xrefEntry{kind: 1, a: off, b: gen})
				}
			case 'f':
				set(start+i, xrefEntry{kind: 0})
			default:
				return nil, nil, damaged("bad xref entry type")
			}
		}
	}
	o, err := p.object(0)
	if err != nil {
		return nil, nil, damaged("bad trailer: %v", err)
	}
	t, ok := o.(Dict)
	if !ok {
		return nil, nil, damaged("trailer is not a dictionary")
	}
	return t, entries, nil
}

func (d *Doc) readStreamSection(off int) (Dict, map[int]xrefEntry, error) {
	entries := map[int]xrefEntry{}
	set := func(n int, e xrefEntry) {
		if _, ok := entries[n]; !ok {
			entries[n] = e
		}
	}
	_, obj, err := d.parseIndirect(off+d.base, -1)
	if err != nil {
		return nil, nil, err
	}
	s, ok := obj.(Stream)
	if !ok || s.Dict["Type"] != Name("XRef") {
		return nil, nil, damaged("xref stream expected at %d", off)
	}
	data, err := d.decode(s)
	if err != nil {
		return nil, nil, damaged("xref stream: %v", err)
	}
	wa, _ := s.Dict["W"].(Array)
	if len(wa) != 3 {
		return nil, nil, damaged("bad xref /W")
	}
	var w [3]int
	rowLen := 0
	for i := range w {
		n, ok := toInt(wa[i])
		if !ok || n < 0 || n > 8 {
			return nil, nil, damaged("bad xref /W")
		}
		w[i] = n
		rowLen += n
	}
	if rowLen == 0 {
		return nil, nil, damaged("bad xref /W")
	}
	size, _ := toInt(s.Dict["Size"])
	index := []int{0, size}
	if ia, ok := s.Dict["Index"].(Array); ok {
		index = index[:0]
		for _, v := range ia {
			n, ok := toInt(v)
			if !ok || n < 0 {
				return nil, nil, damaged("bad xref /Index")
			}
			index = append(index, n)
		}
		if len(index)%2 != 0 {
			return nil, nil, damaged("bad xref /Index")
		}
	}
	field := func(row []byte, i int) int {
		o := 0
		for _, b := range row[:w[i]] {
			o = o<<8 | int(b)
		}
		return o
	}
	for k := 0; k+1 < len(index); k += 2 {
		for i := range index[k+1] {
			if len(data) < rowLen {
				return nil, nil, damaged("xref stream truncated")
			}
			row := data[:rowLen]
			data = data[rowLen:]
			typ := 1
			if w[0] > 0 {
				typ = field(row, 0)
			}
			f1 := field(row[w[0]:], 1)
			f2 := field(row[w[0]+w[1]:], 2)
			switch typ {
			case 0:
				set(index[k]+i, xrefEntry{kind: 0})
			case 1:
				set(index[k]+i, xrefEntry{kind: 1, a: f1, b: f2})
			case 2:
				set(index[k]+i, xrefEntry{kind: 2, a: f1, b: f2})
			}
		}
	}
	return s.Dict, entries, nil
}

// parseIndirect parses "N G obj ... endobj" at absolute position pos.
func (d *Doc) parseIndirect(pos, wantNum int) (int, any, error) {
	if pos < 0 || pos >= len(d.data) {
		return 0, nil, damaged("object offset out of range")
	}
	p := &parser{b: d.data, pos: pos}
	num, err := p.readInt()
	if err != nil {
		return 0, nil, damaged("no object at offset %d", pos-d.base)
	}
	if _, err := p.readInt(); err != nil {
		return 0, nil, damaged("no object at offset %d", pos-d.base)
	}
	p.skipSpace()
	if p.token() != "obj" {
		return 0, nil, damaged("no object at offset %d", pos-d.base)
	}
	if wantNum >= 0 && num != wantNum {
		return 0, nil, damaged("object %d not found at its offset", wantNum)
	}
	o, err := p.object(0)
	if err != nil {
		return 0, nil, damaged("object %d: %v", num, err)
	}
	dict, isDict := o.(Dict)
	if !isDict {
		return num, o, nil
	}
	p.skipSpace()
	if !p.hasPrefix("stream") {
		return num, o, nil
	}
	p.pos += len("stream")
	if p.pos < len(p.b) && p.b[p.pos] == '\r' {
		p.pos++
	}
	if p.pos < len(p.b) && p.b[p.pos] == '\n' {
		p.pos++
	}
	start := p.pos
	end := -1
	length, ok := toInt(dict["Length"])
	if r, isRef := dict["Length"].(Ref); isRef && d.depth < 4 {
		d.depth++
		if v, err := d.resolve(r); err == nil {
			length, ok = toInt(v)
		}
		d.depth--
	}
	if ok && length >= 0 && length <= len(d.data)-start {
		q := &parser{b: d.data, pos: start + length}
		q.skipSpace()
		if q.hasPrefix("endstream") {
			end = start + length
		}
	}
	if end < 0 {
		i := bytes.Index(d.data[start:], []byte("endstream"))
		if i < 0 {
			return 0, nil, damaged("object %d: unterminated stream", num)
		}
		end = start + i
		if end > start && d.data[end-1] == '\n' {
			end--
		}
		if end > start && d.data[end-1] == '\r' {
			end--
		}
	}
	return num, Stream{Dict: dict, Raw: d.data[start:end]}, nil
}

// Gen returns the current generation number of object num (0 if unknown).
func (d *Doc) gen(num int) int {
	if e, ok := d.xref[num]; ok && e.kind == 1 {
		return e.b
	}
	return 0
}

// live reports whether object num exists (is not free).
func (d *Doc) live(num int) bool {
	e, ok := d.xref[num]
	return ok && e.kind != 0
}

// Object fetches an indirect object; missing and free objects are null.
func (d *Doc) object(num int) (any, error) {
	if o, ok := d.cache[num]; ok {
		return o, nil
	}
	e, ok := d.xref[num]
	if !ok || e.kind == 0 {
		return nil, nil
	}
	var o any
	switch e.kind {
	case 1:
		_, v, err := d.parseIndirect(e.a+d.base, num)
		if err != nil {
			return nil, err
		}
		o = v
	case 2:
		v, err := d.fromObjStm(e.a, num, e.b)
		if err != nil {
			return nil, err
		}
		o = v
	}
	d.cache[num] = o
	return o, nil
}

// resolve follows references until a direct object is reached.
func (d *Doc) resolve(o any) (any, error) {
	for range 32 {
		r, ok := o.(Ref)
		if !ok {
			return o, nil
		}
		v, err := d.object(r.Num)
		if err != nil {
			return nil, err
		}
		o = v
	}
	return nil, damaged("reference chain too long")
}

func (d *Doc) fromObjStm(stmNum, num, idx int) (any, error) {
	st := d.stms[stmNum]
	if st == nil {
		e := d.xref[stmNum]
		if e.kind != 1 {
			return nil, damaged("object stream %d not found", stmNum)
		}
		_, v, err := d.parseIndirect(e.a+d.base, stmNum)
		if err != nil {
			return nil, err
		}
		s, ok := v.(Stream)
		if !ok {
			return nil, damaged("object %d is not a stream", stmNum)
		}
		data, err := d.decode(s)
		if err != nil {
			return nil, damaged("object stream %d: %v", stmNum, err)
		}
		n, ok1 := toInt(s.Dict["N"])
		first, ok2 := toInt(s.Dict["First"])
		if !ok1 || !ok2 || n < 0 || n > len(data) || first < 0 || first > len(data) {
			return nil, damaged("object stream %d: bad header", stmNum)
		}
		st = &objStm{data: data, first: first}
		hp := &parser{b: data}
		for range n {
			on, err1 := hp.readInt()
			oo, err2 := hp.readInt()
			if err1 != nil || err2 != nil {
				return nil, damaged("object stream %d: bad header", stmNum)
			}
			st.nums = append(st.nums, on)
			st.offs = append(st.offs, oo)
		}
		d.stms[stmNum] = st
	}
	if idx < 0 || idx >= len(st.nums) || st.nums[idx] != num {
		idx = -1
		for i, n := range st.nums {
			if n == num {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, damaged("object %d missing from object stream %d", num, stmNum)
		}
	}
	pos := st.first + st.offs[idx]
	if pos < 0 || pos >= len(st.data) {
		return nil, damaged("object %d: bad offset in object stream", num)
	}
	p := &parser{b: st.data, pos: pos}
	o, err := p.object(0)
	if err != nil {
		return nil, damaged("object %d: %v", num, err)
	}
	return o, nil
}

// decode applies the stream's filters. Only FlateDecode (with PNG/TIFF
// predictors) is supported, which covers xref and object streams.
func (d *Doc) decode(s Stream) ([]byte, error) {
	var filters, parms []any
	f, err := d.resolve(s.Dict["Filter"])
	if err != nil {
		return nil, err
	}
	switch v := f.(type) {
	case nil:
	case Name:
		filters = []any{v}
	case Array:
		filters = v
	default:
		return nil, errors.New("bad /Filter")
	}
	pm, err := d.resolve(s.Dict["DecodeParms"])
	if err != nil {
		return nil, err
	}
	switch v := pm.(type) {
	case nil:
	case Dict:
		parms = []any{v}
	case Array:
		parms = v
	}
	data := s.Raw
	for i, fo := range filters {
		fn, _ := fo.(Name)
		if fn != "FlateDecode" && fn != "Fl" {
			return nil, fmt.Errorf("unsupported filter %q", string(fn))
		}
		data, err = inflate(data)
		if err != nil {
			return nil, err
		}
		if i < len(parms) {
			pd, _ := d.resolveDict(parms[i])
			if pd != nil {
				data, err = unpredict(data, pd)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	return data, nil
}

func (d *Doc) resolveDict(o any) (Dict, error) {
	v, err := d.resolve(o)
	if err != nil {
		return nil, err
	}
	dd, _ := v.(Dict)
	return dd, nil
}

func inflate(b []byte) ([]byte, error) {
	zr, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	out, err := io.ReadAll(io.LimitReader(zr, maxInflate))
	if err != nil && !(errors.Is(err, io.ErrUnexpectedEOF) && len(out) > 0) {
		return nil, err
	}
	return out, nil
}

func unpredict(data []byte, p Dict) ([]byte, error) {
	pred, _ := toInt(p["Predictor"])
	if pred <= 1 {
		return data, nil
	}
	colors, ok := toInt(p["Colors"])
	if !ok {
		colors = 1
	}
	bpc, ok := toInt(p["BitsPerComponent"])
	if !ok {
		bpc = 8
	}
	cols, ok := toInt(p["Columns"])
	if !ok {
		cols = 1
	}
	if colors < 1 || cols < 1 || bpc < 1 || colors*bpc*cols > 1<<28 {
		return nil, errors.New("bad predictor parameters")
	}
	rowLen := (colors*bpc*cols + 7) / 8
	bpp := max(1, colors*bpc/8)
	if pred == 2 {
		if bpc != 8 {
			return nil, errors.New("unsupported TIFF predictor depth")
		}
		out := append([]byte(nil), data...)
		for r := 0; r+rowLen <= len(out); r += rowLen {
			for i := bpp; i < rowLen; i++ {
				out[r+i] += out[r+i-bpp]
			}
		}
		return out, nil
	}
	if pred < 10 {
		return nil, errors.New("unsupported predictor")
	}
	stride := rowLen + 1
	rows := len(data) / stride
	out := make([]byte, rows*rowLen)
	for r := range rows {
		ft := data[r*stride]
		src := data[r*stride+1 : (r+1)*stride]
		cur := out[r*rowLen : (r+1)*rowLen]
		var up []byte
		if r > 0 {
			up = out[(r-1)*rowLen : r*rowLen]
		}
		for i := range rowLen {
			var a, b, c byte
			if i >= bpp {
				a = cur[i-bpp]
			}
			if up != nil {
				b = up[i]
				if i >= bpp {
					c = up[i-bpp]
				}
			}
			switch ft {
			case 0:
				cur[i] = src[i]
			case 1:
				cur[i] = src[i] + a
			case 2:
				cur[i] = src[i] + b
			case 3:
				cur[i] = src[i] + byte((int(a)+int(b))/2)
			case 4:
				cur[i] = src[i] + paeth(a, b, c)
			default:
				return nil, errors.New("bad PNG predictor row")
			}
		}
	}
	return out, nil
}

func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	pa, pb, pc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	switch {
	case pa <= pb && pa <= pc:
		return a
	case pb <= pc:
		return b
	}
	return c
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// ---- page tree ----

type page struct {
	num       int
	dict      Dict
	resources any // own or inherited /Resources (unresolved)
}

// firstPage finds the first leaf of the page tree.
func (d *Doc) firstPage() (*page, error) {
	root, err := d.resolve(d.trailer["Root"])
	if err != nil {
		return nil, err
	}
	rd, ok := root.(Dict)
	if !ok {
		return nil, damaged("catalog is not a dictionary")
	}
	return d.findPage(rd["Pages"], nil, 0, map[int]bool{})
}

func (d *Doc) findPage(node, inherited any, depth int, seen map[int]bool) (*page, error) {
	ref, ok := node.(Ref)
	if !ok || depth > 64 || seen[ref.Num] {
		return nil, nil
	}
	seen[ref.Num] = true
	o, err := d.object(ref.Num)
	if err != nil {
		return nil, err
	}
	dict, ok := o.(Dict)
	if !ok {
		return nil, nil
	}
	res := inherited
	if r, has := dict["Resources"]; has {
		res = r
	}
	kids, err := d.resolve(dict["Kids"])
	if err != nil {
		return nil, err
	}
	if ka, isArr := kids.(Array); isArr {
		for _, k := range ka {
			pg, err := d.findPage(k, res, depth+1, seen)
			if err != nil || pg != nil {
				return pg, err
			}
		}
		return nil, nil
	}
	if t, _ := dict["Type"].(Name); t == "Pages" {
		return nil, nil
	}
	return &page{num: ref.Num, dict: dict, resources: res}, nil
}
