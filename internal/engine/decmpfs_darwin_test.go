package engine

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Every size around the edges of the format must read back the same.
func TestDecmpfs(t *testing.T) {
	dir := t.TempDir()
	rnd := rand.New(rand.NewSource(1))
	when := time.Unix(1600000000, 123456789)
	for _, size := range []int{4097, 30000, 65535, 65536, 65537, 131072, 131073, 1 << 20, 5<<20 + 17} {
		for _, kind := range []string{"text", "mixed", "random"} {
			data := bytes.Repeat([]byte("const answer = 42; // a line of source\n"), size/39+1)[:size]
			if kind != "text" {
				from := 0
				if kind == "mixed" {
					from = size / 2
				}
				rnd.Read(data[from:])
			}
			p := filepath.Join(dir, fmt.Sprint(kind, size))
			if err := os.WriteFile(p, data, 0o755); err != nil {
				t.Fatal(err)
			}
			os.Chtimes(p, when, when)
			err := shrink(ctx, p)
			info, _ := os.Lstat(p)
			st := statFile(p, info)
			if kind == "text" && (err != nil || !st.compressed || st.allocated > int64(size)/2) {
				t.Errorf("%s: %v %+v", p, err, st)
			}
			if kind == "random" && err == nil {
				t.Errorf("%s: compressed without a gain", p)
			}
			if b, err := os.ReadFile(p); err != nil || !bytes.Equal(b, data) || info.Mode().Perm() != 0o755 || !info.ModTime().Equal(when) {
				t.Errorf("%s changed: %v", p, err)
			}
			// Reading from the middle uses the table of blocks.
			f, _ := os.Open(p)
			part := make([]byte, 100)
			if _, err := f.ReadAt(part, int64(size)-100); err != nil || !bytes.Equal(part, data[size-100:]) {
				t.Errorf("%s: the end reads wrong: %v", p, err)
			}
			f.Close()
			// Tools may write to it; the system then expands it.
			if f, err = os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0); err != nil {
				t.Fatal(err)
			}
			f.WriteString("more")
			f.Close()
			if b, _ := os.ReadFile(p); !bytes.Equal(b, append(bytes.Clone(data), "more"...)) {
				t.Errorf("%s: wrong after appending", p)
			}
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".cachezip-*")); len(left) > 0 {
		t.Error("left behind", left)
	}
}
