// Command fileaked is the command-line twin of the web app: same engine,
// same keys, same fingerprints.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wsszdev/fileaked/internal/core"
	"github.com/wsszdev/fileaked/internal/token"
)

const usage = `FiLeaked - trace leaked files back to the recipient they were issued to.

Usage:
  fileaked keygen
  fileaked distribute [-key KEY | -key-file FILE] [-o DIR] FILE RECIPIENT...
  fileaked scan       [-key KEY | -key-file FILE] [-json] FILE...

The key can also be given in the FILEAKED_KEY environment variable.
It is shared with the web app: files fingerprinted in one can be scanned in the other.

Exit status of scan: 0 fingerprint found, 1 none found, 2 error.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "keygen":
		k, err := token.GenerateKey()
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 2
		}
		fmt.Fprintln(stdout, k)
		return 0
	case "distribute":
		return distribute(args[1:], stdout, stderr)
	case "scan":
		return scan(args[1:], stdout, stderr)
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
	return 2
}

func loadKey(inline, file string) (*token.Key, error) {
	s := inline
	if s == "" && file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		s = string(b)
	}
	if s == "" {
		s = os.Getenv("FILEAKED_KEY")
	}
	if strings.TrimSpace(s) == "" {
		return nil, fmt.Errorf("no key: use -key, -key-file or FILEAKED_KEY (create one with `fileaked keygen`)")
	}
	return token.ParseKey(s)
}

func distribute(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("distribute", flag.ContinueOnError)
	fs.SetOutput(stderr)
	keyFlag := fs.String("key", "", "key (64 hex characters or passphrase)")
	keyFile := fs.String("key-file", "", "file containing the key")
	outDir := fs.String("o", ".", "output directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 2 {
		fmt.Fprint(stderr, "need a FILE and at least one RECIPIENT\n\n", usage)
		return 2
	}
	key, err := loadKey(*keyFlag, *keyFile)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	src := fs.Arg(0)
	data, err := os.ReadFile(src)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	copies, err := core.Distribute(key, src, data, fs.Args()[1:], time.Now())
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	for _, c := range copies {
		dst := filepath.Join(*outDir, c.Filename)
		if err := os.WriteFile(dst, c.Data, 0o644); err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 2
		}
		fmt.Fprintf(stdout, "%s -> %s  [%s]\n", c.Recipient, dst, strings.Join(c.Techniques, ", "))
		for _, w := range c.Warnings {
			fmt.Fprintf(stderr, "warning: %s: %s\n", c.Filename, w)
		}
	}
	return 0
}

func scan(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	keyFlag := fs.String("key", "", "key (64 hex characters or passphrase)")
	keyFile := fs.String("key-file", "", "file containing the key")
	asJSON := fs.Bool("json", false, "print one JSON object per file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprint(stderr, "need at least one FILE\n\n", usage)
		return 2
	}
	key, err := loadKey(*keyFlag, *keyFile)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	status := 1
	for _, f := range fs.Args() {
		data, err := os.ReadFile(f)
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 2
		}
		res, err := core.Scan(key, f, data)
		if err != nil {
			fmt.Fprintf(stderr, "error: %s: %v\n", f, err)
			return 2
		}
		if len(res.Matches) > 0 && status == 1 {
			status = 0
		}
		if *asJSON {
			printJSON(stdout, f, res)
			continue
		}
		if len(res.Matches) == 0 {
			msg := "no fingerprint found"
			if res.Foreign > 0 {
				msg += fmt.Sprintf(" (%d marker(s) present but not readable with this key)", res.Foreign)
			}
			fmt.Fprintf(stdout, "%s: %s\n", f, msg)
			continue
		}
		for i, m := range res.Matches {
			label := "LEAK SOURCE"
			if i > 0 {
				label = "earlier copy"
			}
			fmt.Fprintf(stdout, "%s: %s: %s  copy %s  issued %s  [%s]\n", f, label, m.Recipient, m.ID,
				m.Time.Format(time.RFC3339), strings.Join(m.Techniques, ", "))
		}
	}
	return status
}
