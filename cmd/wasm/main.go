//go:build js && wasm

// Command wasm exposes the FiLeaked engine to the browser as the global
// object `FiLeaked`. It is meant to run inside a Web Worker (see web/worker.js).
//
// Every call is synchronous and returns a plain object:
//
//	{ok: true, ...}  or  {ok: false, code: "...", error: "..."}
//
// A panic inside the engine is turned into an error result instead of
// killing the WebAssembly instance.
package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"syscall/js"
	"time"

	"github.com/wsszdev/fileaked/internal/core"
	"github.com/wsszdev/fileaked/internal/token"
)

const maxInput = 512 << 20

var cached struct {
	raw string
	key *token.Key
}

func parseKey(s string) (*token.Key, error) {
	if cached.key != nil && cached.raw == s {
		return cached.key, nil
	}
	k, err := token.ParseKey(s)
	if err != nil {
		return nil, &core.Error{Code: "bad_key", Err: err}
	}
	cached.raw, cached.key = s, k
	return k, nil
}

func fail(err error) any {
	var ce *core.Error
	code := core.CodeInternal
	if errors.As(err, &ce) {
		code = ce.Code
	}
	return map[string]any{"ok": false, "code": code, "error": err.Error()}
}

// guard wraps a handler: converts panics and errors into result objects.
func guard(fn func(args []js.Value) (map[string]any, error)) js.Func {
	return js.FuncOf(func(_ js.Value, args []js.Value) (ret any) {
		defer func() {
			if r := recover(); r != nil {
				ret = fail(fmt.Errorf("internal error: %v", r))
			}
		}()
		out, err := fn(args)
		if err != nil {
			return fail(err)
		}
		out["ok"] = true
		return out
	})
}

func bytesArg(v js.Value) ([]byte, error) {
	if v.Type() != js.TypeObject || v.Get("byteLength").IsUndefined() {
		return nil, &core.Error{Code: core.CodeInvalidFile, Err: errors.New("expected a byte array")}
	}
	n := v.Get("byteLength").Int()
	if n > maxInput {
		return nil, &core.Error{Code: core.CodeInvalidFile, Err: errors.New("file is too large (limit 512 MB)")}
	}
	b := make([]byte, n)
	js.CopyBytesToGo(b, v)
	return b, nil
}

func toJSBytes(b []byte) js.Value {
	a := js.Global().Get("Uint8Array").New(len(b))
	js.CopyBytesToJS(a, b)
	return a
}

func strList(v js.Value) []string {
	out := make([]string, v.Length())
	for i := range out {
		out[i] = v.Index(i).String()
	}
	return out
}

func strsToAny(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func main() {
	api := map[string]any{
		"version": "1",

		// generateKey() -> {key}
		"generateKey": guard(func([]js.Value) (map[string]any, error) {
			k, err := token.GenerateKey()
			return map[string]any{"key": k}, err
		}),

		// checkKey(key) -> {keyId}
		"checkKey": guard(func(a []js.Value) (map[string]any, error) {
			k, err := parseKey(a[0].String())
			if err != nil {
				return nil, err
			}
			return map[string]any{"keyId": k.ID()}, nil
		}),

		// distribute(key, fileName, bytes, recipients[]) -> {files[], zip?}
		"distribute": guard(func(a []js.Value) (map[string]any, error) {
			k, err := parseKey(a[0].String())
			if err != nil {
				return nil, err
			}
			data, err := bytesArg(a[2])
			if err != nil {
				return nil, err
			}
			copies, err := core.Distribute(k, a[1].String(), data, strList(a[3]), time.Now())
			if err != nil {
				return nil, err
			}
			files := make([]any, len(copies))
			for i, c := range copies {
				files[i] = map[string]any{
					"name":       c.Filename,
					"data":       toJSBytes(c.Data),
					"recipient":  c.Recipient,
					"id":         c.ID,
					"issuedAt":   c.Time.Format(time.RFC3339),
					"techniques": strsToAny(c.Techniques),
					"warnings":   strsToAny(c.Warnings),
				}
			}
			out := map[string]any{"files": files}
			if len(copies) > 1 {
				z, err := zipCopies(copies)
				if err != nil {
					return nil, err
				}
				out["zip"] = toJSBytes(z)
			}
			return out, nil
		}),

		// scan(key, fileName, bytes) -> {kind, matches[], foreign}
		"scan": guard(func(a []js.Value) (map[string]any, error) {
			k, err := parseKey(a[0].String())
			if err != nil {
				return nil, err
			}
			data, err := bytesArg(a[2])
			if err != nil {
				return nil, err
			}
			res, err := core.Scan(k, a[1].String(), data)
			if err != nil {
				return nil, err
			}
			matches := make([]any, len(res.Matches))
			for i, m := range res.Matches {
				matches[i] = map[string]any{
					"id":         m.ID,
					"recipient":  m.Recipient,
					"issuedAt":   m.Time.Format(time.RFC3339),
					"techniques": strsToAny(m.Techniques),
				}
			}
			return map[string]any{"kind": string(res.Kind), "matches": matches, "foreign": res.Foreign}, nil
		}),
	}
	js.Global().Set("FiLeaked", js.ValueOf(api))
	if ready := js.Global().Get("fileakedReady"); ready.Type() == js.TypeFunction {
		ready.Invoke()
	}
	select {} // keep the runtime alive for callbacks
}

func zipCopies(copies []core.Copy) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, c := range copies {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: c.Filename, Method: zip.Deflate, Modified: c.Time})
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(c.Data); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
