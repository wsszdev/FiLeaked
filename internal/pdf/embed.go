// Package pdf fingerprints PDF files without re-writing them.
//
// Embedding is an incremental update: the original bytes are kept untouched
// and a new revision is appended. Three layers are written:
//
//   - pdf.info:       a custom /FiLeaked entry in the document Info dictionary.
//   - pdf.annotation: a hidden, zero-size link annotation on the first page
//     whose /Contents carries the token.
//   - pdf.text:       an invisible (render mode 3) text run, placed far outside
//     the page so it is neither visible nor selectable, in the first page's content.
//
// Extraction does not need to understand the file: it scans the raw bytes and
// every inflated stream for the layer markers, so it still works on files that
// were re-saved, compressed or partially damaged.
package pdf

import (
	"bytes"
	"errors"
	"fmt"
	"sort"

	"github.com/wsszdev/fileaked/internal/token"
)

// Technique names reported in scan results.
const (
	TechInfo       = "pdf.info"
	TechAnnotation = "pdf.annotation"
	TechText       = "pdf.text"
)

// Layer markers prefix the encoded token wherever it is written.
const (
	markInfo       = "FLKi"
	markAnnotation = "FLKa"
	markText       = "FLKc"
	markLen        = 4
)

// Result is the outcome of Embed.
type Result struct {
	Data       []byte
	Techniques []string
	Warnings   []string
}

type newObject struct {
	num, gen int
	body     []byte
	stream   []byte // non-nil for stream objects
}

// Embed appends a revision to the PDF in data that carries tok.
func Embed(data, tok []byte) (*Result, error) {
	d, err := Open(data)
	if err != nil {
		return nil, err
	}
	enc := token.Encode(tok)
	res := &Result{}
	next := d.size
	alloc := func() int { next++; return next - 1 }
	var objs []newObject
	add := func(num, gen int, o any) error {
		b, err := serialise(o)
		if err != nil {
			return err
		}
		objs = append(objs, newObject{num: num, gen: gen, body: b})
		return nil
	}

	// --- Info dictionary ---
	info := Dict{}
	infoRef, hasInfo := d.trailer["Info"].(Ref)
	if hasInfo && d.live(infoRef.Num) {
		if o, err := d.resolve(infoRef); err == nil {
			if id, ok := o.(Dict); ok {
				info = copyDict(id)
			}
		}
	} else {
		hasInfo = false
		infoRef = Ref{alloc(), 0}
	}
	infoRef.Gen = d.gen(infoRef.Num)
	info["FiLeaked"] = String(markInfo + enc)
	if err := add(infoRef.Num, infoRef.Gen, info); err != nil {
		return nil, err
	}
	res.Techniques = append(res.Techniques, TechInfo)

	// --- first page: invisible text + hidden annotation ---
	pg, err := d.firstPage()
	if err != nil {
		return nil, fmt.Errorf("%w: page tree: %v", ErrDamaged, err)
	}
	if pg == nil {
		res.Warnings = append(res.Warnings, "PDF has no pages; only the metadata layer was written")
	} else if pageObjs, err := d.pageRevision(pg, enc, alloc); err != nil {
		res.Warnings = append(res.Warnings, "could not modify the first page ("+err.Error()+"); only the metadata layer was written")
	} else {
		objs = append(objs, pageObjs...)
		res.Techniques = append(res.Techniques, TechAnnotation, TechText)
	}

	// --- serialise the new revision ---
	out := make([]byte, 0, len(data)+4096)
	out = append(out, data...)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	type placed struct{ num, gen, off int }
	var placedObjs []placed
	for _, o := range objs {
		off := len(out) - d.base
		out = fmt.Appendf(out, "%d %d obj\n", o.num, o.gen)
		out = append(out, o.body...)
		if o.stream != nil {
			out = append(out, "\nstream\n"...)
			out = append(out, o.stream...)
			out = append(out, "\nendstream"...)
		}
		out = append(out, "\nendobj\n"...)
		placedObjs = append(placedObjs, placed{o.num, o.gen, off})
	}

	trailer := Dict{"Root": d.trailer["Root"], "Info": infoRef, "Prev": d.startXref}
	if id, ok := d.trailer["ID"]; ok {
		trailer["ID"] = id
	}

	xrefOff := len(out) - d.base
	if d.lastIsStm {
		xnum := alloc()
		placedObjs = append(placedObjs, placed{xnum, 0, xrefOff})
		sort.Slice(placedObjs, func(i, j int) bool { return placedObjs[i].num < placedObjs[j].num })
		var index Array
		var rows []byte
		for i := 0; i < len(placedObjs); {
			j := i
			for j+1 < len(placedObjs) && placedObjs[j+1].num == placedObjs[j].num+1 {
				j++
			}
			index = append(index, placedObjs[i].num, j-i+1)
			for _, p := range placedObjs[i : j+1] {
				if p.off < 0 || uint64(p.off) > 0xFFFFFFFF {
					return nil, errors.New("pdf: file too large for xref stream")
				}
				rows = append(rows, 1, byte(p.off>>24), byte(p.off>>16), byte(p.off>>8), byte(p.off), byte(p.gen>>8), byte(p.gen))
			}
			i = j + 1
		}
		trailer["Type"] = Name("XRef")
		trailer["Size"] = max(next, d.size)
		trailer["W"] = Array{1, 4, 2}
		trailer["Index"] = index
		trailer["Length"] = len(rows)
		b, err := serialise(trailer)
		if err != nil {
			return nil, err
		}
		out = fmt.Appendf(out, "%d 0 obj\n", xnum)
		out = append(out, b...)
		out = append(out, "\nstream\n"...)
		out = append(out, rows...)
		out = append(out, "\nendstream\nendobj\n"...)
	} else {
		sort.Slice(placedObjs, func(i, j int) bool { return placedObjs[i].num < placedObjs[j].num })
		out = append(out, "xref\n"...)
		for i := 0; i < len(placedObjs); {
			j := i
			for j+1 < len(placedObjs) && placedObjs[j+1].num == placedObjs[j].num+1 {
				j++
			}
			out = fmt.Appendf(out, "%d %d\n", placedObjs[i].num, j-i+1)
			for _, p := range placedObjs[i : j+1] {
				out = fmt.Appendf(out, "%010d %05d n \n", p.off, p.gen)
			}
			i = j + 1
		}
		trailer["Size"] = max(next, d.size)
		b, err := serialise(trailer)
		if err != nil {
			return nil, err
		}
		out = append(out, "trailer\n"...)
		out = append(out, b...)
		out = append(out, '\n')
	}
	out = fmt.Appendf(out, "startxref\n%d\n%%%%EOF\n", xrefOff)
	res.Data = out

	// The new revision must parse back with the fingerprint where we put it.
	if err := checkRevision(out, infoRef.Num, enc); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	return res, nil
}

// pageRevision builds the replacement first-page object and its helper objects.
func (d *Doc) pageRevision(pg *page, enc string, alloc func() int) ([]newObject, error) {
	// existing content streams
	var contents Array
	switch c := pg.dict["Contents"].(type) {
	case nil:
	case Ref:
		o, err := d.object(c.Num)
		if err != nil {
			return nil, err
		}
		if arr, ok := o.(Array); ok {
			contents = append(contents, arr...)
		} else {
			contents = append(contents, c)
		}
	case Array:
		contents = append(contents, c...)
	default:
		return nil, errors.New("unsupported /Contents")
	}
	for _, c := range contents {
		if _, ok := c.(Ref); !ok {
			return nil, errors.New("unsupported /Contents entry")
		}
	}

	// resources: own or inherited, copied with our font added
	res := Dict{}
	if pg.resources != nil {
		r, err := d.resolveDict(pg.resources)
		if err != nil {
			return nil, err
		}
		if r == nil {
			return nil, errors.New("unsupported /Resources")
		}
		res = copyDict(r)
	}
	fonts := Dict{}
	if f, ok := res["Font"]; ok {
		fd, err := d.resolveDict(f)
		if err != nil {
			return nil, err
		}
		if fd == nil {
			return nil, errors.New("unsupported /Font resources")
		}
		fonts = copyDict(fd)
	}

	// annotations
	var annots Array
	if a, ok := pg.dict["Annots"]; ok {
		v, err := d.resolve(a)
		if err != nil {
			return nil, err
		}
		arr, isArr := v.(Array)
		if !isArr && v != nil {
			return nil, errors.New("unsupported /Annots")
		}
		annots = append(annots, arr...)
	}

	qNum, textNum, fontNum, annotNum := alloc(), alloc(), alloc(), alloc()
	fonts["FLKf"] = Ref{fontNum, 0}
	res["Font"] = fonts
	annots = append(annots, Ref{annotNum, 0})

	newContents := Array{Ref{qNum, 0}}
	newContents = append(newContents, contents...)
	newContents = append(newContents, Ref{textNum, 0})
	np := copyDict(pg.dict)
	np["Contents"] = newContents
	np["Resources"] = res
	np["Annots"] = annots

	var objs []newObject
	body, err := serialise(np)
	if err != nil {
		return nil, err
	}
	objs = append(objs, newObject{num: pg.num, gen: d.gen(pg.num), body: body})

	text := "Q\nq\nBT\n3 Tr\n/FLKf 1 Tf\n-20000 -20000 Td\n(" + markText + enc + ") Tj\nET\nQ\n"
	font := Dict{"Type": Name("Font"), "Subtype": Name("Type1"), "BaseFont": Name("Helvetica"), "Encoding": Name("WinAnsiEncoding")}
	annot := Dict{
		"Type": Name("Annot"), "Subtype": Name("Link"),
		"Rect": Array{0, 0, 0, 0}, "Border": Array{0, 0, 0}, "F": 2,
		"P": Ref{pg.num, d.gen(pg.num)}, "Contents": String(markAnnotation + enc),
	}
	for _, o := range []struct {
		num int
		v   any
	}{{fontNum, font}, {annotNum, annot}} {
		b, err := serialise(o.v)
		if err != nil {
			return nil, err
		}
		objs = append(objs, newObject{num: o.num, body: b})
	}
	for _, s := range []struct {
		num     int
		content string
	}{{qNum, "q\n"}, {textNum, text}} {
		b, err := serialise(Dict{"Length": len(s.content)})
		if err != nil {
			return nil, err
		}
		objs = append(objs, newObject{num: s.num, body: b, stream: []byte(s.content)})
	}
	return objs, nil
}

// checkRevision re-opens the output and confirms the revision is coherent.
func checkRevision(out []byte, infoNum int, enc string) error {
	d, err := Open(out)
	if err != nil {
		return fmt.Errorf("revision does not parse: %v", err)
	}
	o, err := d.resolve(Ref{Num: infoNum})
	if err != nil {
		return fmt.Errorf("revision info: %v", err)
	}
	info, _ := o.(Dict)
	if s, _ := info["FiLeaked"].(String); !bytes.Equal(s, []byte(markInfo+enc)) {
		return errors.New("revision info does not carry the fingerprint")
	}
	if _, ok := d.trailer["Info"].(Ref); !ok {
		return errors.New("revision trailer lost /Info")
	}
	if _, err := d.firstPage(); err != nil {
		return fmt.Errorf("revision page tree: %v", err)
	}
	return nil
}
