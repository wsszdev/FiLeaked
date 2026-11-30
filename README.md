# FiLeaked

**Give every recipient their own invisibly fingerprinted copy of a file. If it leaks, find out who it came from.**

Supports **PDF**, **PNG** and **text** files. Written in Go. Runs **entirely in the browser** (Go compiled to WebAssembly), so it deploys as a plain static site on **GitHub Pages**: no server, no database, no upload. A command-line build of the same engine is included.

## How it works

1. **Distribute** – choose a file and list the recipients. FiLeaked produces one copy per recipient. Each copy carries a unique, encrypted token.
2. **A copy leaks** – you get hold of the suspicious file.
3. **Trace** – drop it into FiLeaked. It reads the token, authenticates it with your key and shows who the copy was issued to.

The recipient's name lives *inside* the token (AES-256-GCM), so tracing needs only your key: nothing to look up, nothing to lose except the key.

## Use it

### Web app (GitHub Pages)

1. Fork or push this repo to GitHub.
2. **Settings → Pages → Build and deployment → Source: GitHub Actions.**
3. Push to `main`. The workflow in `.github/workflows/pages.yml` tests, builds and publishes the site at `https://<user>.github.io/<repo>/`.

On first visit the app creates a random key and stores it in your browser. **Click “Backup” and keep the file**: without the key a leaked file cannot be traced. You can also paste a key you already have (64 hex characters, or a passphrase of 12+ characters).

Files are processed in a Web Worker on your device. Nothing is uploaded. The UI is available in English and French.

Run it locally: `make serve` → <http://localhost:8080>.

### Command line

```bash
make cli                                   # builds bin/fileaked
export FILEAKED_KEY=$(bin/fileaked keygen) # or -key / -key-file

bin/fileaked distribute -o out report.pdf alice@example.com bob@example.com
bin/fileaked scan suspicious.pdf           # exit 0 = found, 1 = not found, 2 = error
bin/fileaked scan -json suspicious.pdf
```

The CLI and the web app share the same keys and file format: copies made in one can be traced in the other.

## What is written into each file

Every layer carries the same token. Tracing reads all of them, so one surviving layer is enough.

| Format | Layer | Survives |
| --- | --- | --- |
| PDF | `pdf.info` – custom `/FiLeaked` entry in the Info dictionary | forwarding, renaming, most re-saves |
| PDF | `pdf.annotation` – hidden zero-size link annotation on page 1 | tools that keep annotations |
| PDF | `pdf.text` – invisible text (render mode 3) far outside page 1 | tools that keep page content (qpdf, Acrobat save, merging) |
| PNG | `png.metadata` – `tEXt` chunk | anything that keeps ancillary chunks |
| PNG | `png.lsb` – token repeated in the low bit of the colour channels of every opaque pixel, recovered by per-bit majority vote | metadata stripping, lossless re-encoding, light bit noise |
| Text | `txt.zerowidth` – up to 8 copies as zero-width characters at line ends | copying the file or whole lines |

PDFs are updated *incrementally*: your original bytes are untouched and a new revision is appended, so a PDF can never be corrupted by being re-written, and page rendering is identical. Existing Info entries are preserved.

### Limits (read this)

FiLeaked catches careless leaks. It cannot stop someone who retypes, photographs or screenshots a document, and a determined attacker who knows the technique can remove marks.

- **PDF**: lost when printed to PDF, rasterised or converted to images. Encrypted PDFs are rejected.
- **PNG**: lost on JPEG conversion, resizing, cropping, screenshots. Images with fewer than ~300 opaque pixels only get the metadata layer (shown as a warning). Animated PNGs are rejected. Re-encoding drops colour-type-specific chunks (palette, tRNS, bKGD, sBIT) because pixels are stored as RGBA; colour profiles, gamma, DPI and text chunks are kept.
- **Text**: UTF-8 only. Lost when retyped or when an app strips zero-width characters. Do not use it on files where an extra invisible character matters (CSV, source code).
- **Collusion**: if recipients compare their copies, the differences reveal the marks. Tell recipients that files are fingerprinted; that alone is a strong deterrent.
- A file that already carries a fingerprint from your key is refused: distribute the original instead.

## Reliability

- **Self-check**: every copy is read back with the real extractor before it is returned; if any layer fails to read back, no file is produced.
- **Atomic batches**: all recipients succeed or none do.
- **Authenticated tokens**: forged, truncated or tampered markers fail GCM authentication and are never reported as a match. Markers readable by *another* key are reported as “present but unreadable with this key”.
- **No panics in the browser**: failures come back as coded errors; damaged PDFs/PNGs are rejected instead of guessed at.
- Tests include mutation-fuzzing of the PDF and PNG parsers. The PDF writer was also checked against `qpdf --check` and Poppler on 150 real-world PDFs (classic xref, xref streams, object streams, linearised), with page renders pixel-identical.

## Security design

- Key: 256-bit random (64 hex) or a passphrase stretched with PBKDF2-HMAC-SHA256 (200k iterations); an HKDF-derived AES-256-GCM key seals tokens. The “Key ID” shown in the UI is a separate HKDF output and reveals nothing about the key.
- Token (110 bytes): version, random 96-bit nonce, GCM ciphertext of {random copy ID, issue time, recipient (≤ 64 bytes)}. Fixed length so copies can be located and voted on.
- The key is stored in the browser’s `localStorage`; anyone with access to your browser profile can read it. Use a dedicated browser profile for sensitive work, or paste the key in each session.
- A strong random key is recommended over a passphrase: a leaked file lets an attacker test passphrase guesses offline.

## Project layout

```
cmd/wasm/            browser entry point (syscall/js), runs inside a Web Worker
cmd/fileaked/        command-line tool
internal/token/      key handling, token seal/open, bit frames
internal/core/       distribute / scan orchestration, self-check, file naming
internal/pdf/        PDF reader, incremental writer, marker extractor
internal/png/        PNG metadata + LSB layers
internal/txt/        zero-width text layer
web/                 static UI (index.html, app.js, i18n.js, worker.js, style.css)
.github/workflows/   test + deploy to GitHub Pages
```

## Develop

Requires Go 1.24+.

```bash
make test    # vet (native + wasm) and unit tests
make site    # build ./site (what Pages serves)
make serve   # build and serve on :8080
```

`FILEAKED_FUZZ_N=500000 go test ./internal/pdf -run Damaged` runs a long mutation soak.

## Migrating from the Python version

The FastAPI/Postgres service has been replaced. There is no server, API key or database any more; the HTTP API (`/api/distribute`, `/api/scan`, `/admin/...`) is gone. Fingerprints made by the old version are not readable by this one (different token format).

## License

See [LICENSE](LICENSE).
