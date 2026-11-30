package pdf

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/wsszdev/fileaked/internal/token"
)

func newToken(t *testing.T, rcp string) []byte {
	t.Helper()
	k, err := token.ParseKey(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := k.Seal(rcp, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func flate(b []byte) []byte {
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	w.Write(b)
	w.Close()
	return buf.Bytes()
}

func streamObj(dict string, data []byte) []byte {
	return []byte(fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data))
}

// classicPDF builds a PDF 1.4 file with a classic xref table. objs[i] is object i+1.
func classicPDF(objs [][]byte, trailerExtra string) []byte {
	out := []byte("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = len(out)
		out = append(out, fmt.Sprintf("%d 0 obj\n", i+1)...)
		out = append(out, o...)
		out = append(out, "\nendobj\n"...)
	}
	x := len(out)
	out = append(out, fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)...)
	for _, o := range offs {
		out = append(out, fmt.Sprintf("%010d 00000 n \n", o)...)
	}
	out = append(out, fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R %s >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, trailerExtra, x)...)
	return out
}

func simpleObjs() [][]byte {
	return [][]byte{
		[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
		[]byte("<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 200 200] /Resources << /Font << /F1 5 0 R >> >> >>"),
		[]byte("<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>"),
		streamObj("", []byte("BT /F1 12 Tf 10 100 Td (Hello) Tj ET")),
		[]byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"),
		[]byte("<< /Title (Quarterly \\(draft\\)) /Author <FEFF00410042> >>"),
	}
}

// objStmPDF builds a PDF 1.5 file: catalog, pages, page and info live inside a
// compressed object stream, and the xref is a Flate+PNG-predictor stream.
func objStmPDF() []byte {
	inner := [][]byte{
		[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
		[]byte("<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 200 200] >>"),
		[]byte("<< /Type /Page /Parent 2 0 R /Contents [4 0 R 5 0 R] /Annots [7 0 R] >>"),
		[]byte("<< /Title (Packed) >>"),
	}
	nums := []int{1, 2, 3, 6}
	var head, body bytes.Buffer
	for i, o := range inner {
		fmt.Fprintf(&head, "%d %d ", nums[i], body.Len())
		body.Write(o)
		body.WriteByte('\n')
	}
	stmData := flate(append(head.Bytes(), body.Bytes()...))

	out := []byte("%PDF-1.5\n")
	off := map[int]int{}
	put := func(n int, b []byte) {
		off[n] = len(out)
		out = append(out, fmt.Sprintf("%d 0 obj\n", n)...)
		out = append(out, b...)
		out = append(out, "\nendobj\n"...)
	}
	put(4, streamObj("", []byte("q 1 0 0 1 0 0 cm")))
	put(5, streamObj("", []byte("BT (x) Tj ET")))
	put(7, []byte("<< /Type /Annot /Subtype /Text /Rect [1 1 2 2] >>"))
	put(8, streamObj(fmt.Sprintf("/Type /ObjStm /N 4 /First %d /Filter /FlateDecode", head.Len()), stmData))

	// xref stream with objects 0..9, W [1 2 1], PNG "Up" predictor
	rows := [][]byte{{0, 0, 0, 0xFF}}
	for n := 1; n <= 7; n++ {
		switch n {
		case 1, 2, 3, 6:
			idx := map[int]int{1: 0, 2: 1, 3: 2, 6: 3}[n]
			rows = append(rows, []byte{2, 0, 8, byte(idx)})
		default:
			rows = append(rows, []byte{1, byte(off[n] >> 8), byte(off[n]), 0})
		}
	}
	rows = append(rows, []byte{1, byte(off[8] >> 8), byte(off[8]), 0})
	xoff := len(out)
	rows = append(rows, []byte{1, byte(xoff >> 8), byte(xoff), 0})
	var pred []byte
	prev := make([]byte, 4)
	for _, r := range rows {
		pred = append(pred, 2)
		for i := range r {
			pred = append(pred, r[i]-prev[i])
		}
		prev = r
	}
	xs := flate(pred)
	out = append(out, fmt.Sprintf("9 0 obj\n<< /Type /XRef /Size 10 /W [1 2 1] /Root 1 0 R /Info 6 0 R /Filter /FlateDecode /DecodeParms << /Predictor 12 /Columns 4 >> /Length %d >>\nstream\n", len(xs))...)
	out = append(out, xs...)
	out = append(out, fmt.Sprintf("\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n", xoff)...)
	return out
}

func requireAllLayers(t *testing.T, data, tok []byte) {
	t.Helper()
	found := map[string]bool{}
	for _, h := range Extract(data) {
		if bytes.Equal(h.Token, tok) {
			found[h.Technique] = true
		}
	}
	for _, want := range []string{TechInfo, TechAnnotation, TechText} {
		if !found[want] {
			t.Fatalf("layer %s not found (have %v)", want, found)
		}
	}
}

func TestEmbedClassic(t *testing.T) {
	src := classicPDF(simpleObjs(), "/Info 6 0 R /ID [<00112233> <00112233>]")
	tok := newToken(t, "alice")
	res, err := Embed(src, tok)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 0 || len(res.Techniques) != 3 {
		t.Fatalf("%+v", res)
	}
	if !bytes.HasPrefix(res.Data, src) {
		t.Fatal("original bytes were modified; the update must be append-only")
	}
	requireAllLayers(t, res.Data, tok)

	d, err := Open(res.Data)
	if err != nil {
		t.Fatal(err)
	}
	// Info keeps its previous entries
	o, _ := d.resolve(Ref{Num: 6})
	info := o.(Dict)
	if string(info["Title"].(String)) != "Quarterly (draft)" || string(info["Author"].(String)) != "\xfe\xff\x00A\x00B" {
		t.Fatalf("info entries lost: %v", info)
	}
	if _, ok := d.trailer["ID"]; !ok {
		t.Fatal("trailer /ID dropped")
	}
	// page: original content kept between wrappers, font inherited and extended
	pg, err := d.firstPage()
	if err != nil || pg == nil {
		t.Fatalf("page: %v", err)
	}
	contents := pg.dict["Contents"].(Array)
	if len(contents) != 3 || contents[1] != (Ref{4, 0}) {
		t.Fatalf("contents %v", contents)
	}
	fonts := pg.dict["Resources"].(Dict)["Font"].(Dict)
	if fonts["F1"] != (Ref{5, 0}) || fonts["FLKf"] == nil {
		t.Fatalf("fonts %v", fonts)
	}
	if len(pg.dict["Annots"].(Array)) != 1 {
		t.Fatalf("annots %v", pg.dict["Annots"])
	}
}

func TestEmbedObjectStreamsAndXRefStream(t *testing.T) {
	src := objStmPDF()
	if _, err := Open(src); err != nil {
		t.Fatalf("test fixture does not parse: %v", err)
	}
	tok := newToken(t, "bob")
	res, err := Embed(src, tok)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(res.Data, src) {
		t.Fatal("original bytes were modified")
	}
	requireAllLayers(t, res.Data, tok)
	d, err := Open(res.Data)
	if err != nil {
		t.Fatal(err)
	}
	if !d.lastIsStm {
		t.Fatal("update to an xref-stream file must use an xref stream")
	}
	o, _ := d.resolve(d.trailer["Info"])
	if string(o.(Dict)["Title"].(String)) != "Packed" {
		t.Fatalf("info from object stream lost: %v", o)
	}
	pg, _ := d.firstPage()
	if c := pg.dict["Contents"].(Array); len(c) != 4 {
		t.Fatalf("contents %v", c)
	}
	if a := pg.dict["Annots"].(Array); len(a) != 2 || a[0] != (Ref{7, 0}) {
		t.Fatalf("existing annotation lost: %v", a)
	}
}

func TestEmbedWithoutInfoCreatesOne(t *testing.T) {
	objs := simpleObjs()[:5]
	src := classicPDF(objs, "")
	tok := newToken(t, "carol")
	res, err := Embed(src, tok)
	if err != nil {
		t.Fatal(err)
	}
	requireAllLayers(t, res.Data, tok)
	d, err := Open(res.Data)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := d.trailer["Info"].(Ref); !ok {
		t.Fatal("no /Info in new trailer")
	}
}

func TestEmbedTwiceKeepsBothRevisionsParsable(t *testing.T) {
	src := classicPDF(simpleObjs(), "/Info 6 0 R")
	a := newToken(t, "one")
	r1, err := Embed(src, a)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := Embed(r1.Data, newToken(t, "two"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(r2.Data); err != nil {
		t.Fatal(err)
	}
	if len(Extract(r2.Data)) != 6 {
		t.Fatalf("want markers of both revisions, got %d", len(Extract(r2.Data)))
	}
}

func TestEmbedNoPagesStillWritesInfo(t *testing.T) {
	objs := [][]byte{
		[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
		[]byte("<< /Type /Pages /Kids [] /Count 0 >>"),
	}
	res, err := Embed(classicPDF(objs, ""), newToken(t, "x"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Techniques) != 1 || res.Techniques[0] != TechInfo || len(res.Warnings) != 1 {
		t.Fatalf("%+v", res)
	}
}

func TestEmbedRejectsBadFiles(t *testing.T) {
	tok := newToken(t, "x")
	if _, err := Embed([]byte("hello"), tok); err != ErrNotPDF {
		t.Fatalf("got %v", err)
	}
	good := classicPDF(simpleObjs(), "")
	if _, err := Embed(good[:len(good)-40], tok); err == nil {
		t.Fatal("truncated PDF accepted")
	}
	enc := classicPDF(simpleObjs(), "/Encrypt << /Filter /Standard >>")
	if _, err := Embed(enc, tok); err != ErrEncrypted {
		t.Fatalf("got %v", err)
	}
	broken := bytes.Replace(good, []byte("3 0 obj"), []byte("9 0 obj"), 1)
	if _, err := Embed(broken, tok); err == nil {
		t.Fatal("PDF with a corrupt xref accepted")
	}
}

func TestExtractFindsMarkersInCompressedStreamsAndHexStrings(t *testing.T) {
	tok := newToken(t, "dave")
	enc := token.Encode(tok)

	pad := strings.Repeat("0 0 m 10 10 l S\n", 400) // makes deflate Huffman-code the marker instead of storing it
	inStream := []byte("%PDF-1.5\n1 0 obj\n" + string(streamObj("/Filter /FlateDecode", flate([]byte(pad+"BT (FLKc"+enc+") Tj ET")))) + "\nendobj\n")
	if len(scanMarkers(inStream)) != 0 {
		t.Fatal("fixture leaks the marker in plain bytes")
	}
	if got := Extract(inStream); len(got) != 1 || got[0].Technique != TechText {
		t.Fatalf("stream: %+v", got)
	}

	utf16 := "\xfe\xff"
	for _, c := range "FLKi" + enc {
		utf16 += string([]byte{0, byte(c)})
	}
	hexForm := []byte("%PDF-1.4\n<< /FiLeaked <" + strings.ToUpper(hex.EncodeToString([]byte(utf16))) + "> >>")
	if got := Extract(hexForm); len(got) == 0 || got[0].Technique != TechInfo {
		t.Fatalf("hex string: %+v", got)
	}

	raw16 := []byte("%PDF-1.4\n(" + utf16 + ")")
	if got := Extract(raw16); len(got) == 0 {
		t.Fatal("raw UTF-16 string not found")
	}

	image := []byte("%PDF-1.5\n1 0 obj\n" + string(streamObj("/Subtype /Image /Filter /FlateDecode", flate([]byte(pad+"FLKc"+enc)))) + "\nendobj\n")
	if got := Extract(image); len(got) != 0 {
		t.Fatal("image streams should be skipped")
	}
	if got := Extract([]byte("%PDF-1.4 FLKcshort")); len(got) != 0 {
		t.Fatal("short marker produced a hit")
	}
}

func TestParserBasics(t *testing.T) {
	p := &parser{b: []byte("<< /A [1 2.5 -3 (a\\)b\\101) <4142> /N#20x true null 7 0 R] /B << >> >>")}
	o, err := p.object(0)
	if err != nil {
		t.Fatal(err)
	}
	d := o.(Dict)
	a := d["A"].(Array)
	if a[0] != 1 || a[1] != 2.5 || a[2] != -3 || string(a[3].(String)) != "a)bA" || string(a[4].(String)) != "AB" ||
		a[5] != Name("N x") || a[6] != true || a[7] != nil || a[8] != (Ref{7, 0}) {
		t.Fatalf("parsed %#v", a)
	}
	var buf bytes.Buffer
	if err := write(&buf, d); err != nil {
		t.Fatal(err)
	}
	p2 := &parser{b: buf.Bytes()}
	o2, err := p2.object(0)
	if err != nil {
		t.Fatalf("re-parse %q: %v", buf.String(), err)
	}
	var buf2 bytes.Buffer
	write(&buf2, o2)
	if buf.String() != buf2.String() {
		t.Fatalf("serialisation not stable:\n%s\n%s", buf.String(), buf2.String())
	}
	for _, bad := range []string{"<< /A", "[1 2", "(abc", "<4g>", ">>", strings.Repeat("[", 500)} {
		if _, err := (&parser{b: []byte(bad)}).object(0); err == nil {
			t.Errorf("%q parsed without error", bad)
		}
	}
}
