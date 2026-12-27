package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Real APFS compression, with afsctool when installed and with ditto.
func TestAPFSCompression(t *testing.T) {
	for _, tool := range []string{"default", "ditto"} {
		t.Run(tool, func(t *testing.T) {
			env, c := fixture(t)
			worthListing = 1
			defer func() { worthListing = 1 << 20 }()
			if tool == "ditto" {
				old := backendFor
				backendFor = func(string) (backend, error) { return apfs{}, nil }
				defer func() { backendFor = old }()
			}
			if err := os.Link(filepath.Join(c.Path, "debug", "app"), filepath.Join(c.Path, "debug", "app-hard")); err != nil {
				t.Fatal(err)
			}
			want, skipped := 2, 0
			if b, _ := backendFor(c.Path); !b.InPlace() {
				want, skipped = 1, 2 // ditto must leave linked files alone
			}
			before := describe(t, c.Path)
			r, err := env.Compress(ctx, c, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%+v", r)
			if r.Files != want || r.Skipped != skipped || r.Failed != 0 || r.After >= r.Before {
				t.Fatalf("%+v", r)
			}
			// Contents, modes and nanosecond times are unchanged.
			if after := describe(t, c.Path); !slices.Equal(filesOnly(before), filesOnly(after)) {
				t.Fatalf("%v\n%v", before, after)
			}
			out, err := exec.Command("/bin/ls", "-lO", filepath.Join(c.Path, "debug", "deps", "lib.rlib")).Output()
			if err != nil || !strings.Contains(string(out), "compressed") {
				t.Fatalf("no compressed flag: %s", out)
			}
			again, err := env.Compress(ctx, c, nil)
			if err != nil || again.Files != 0 {
				t.Fatalf("second run: %+v %v", again, err)
			}
			// And back: listed, forecast, then plain files with the same contents.
			list, err := env.Compressed(ctx)
			if err != nil || len(list) != 1 || list[0].How != "disk" || !list[0].Fits || list[0].Unpacked <= list[0].Now {
				t.Fatalf("%+v %v", list, err)
			}
			if err := env.Restore(ctx, c.Path); err != nil {
				t.Fatal(err)
			}
			if after := describe(t, c.Path); !slices.Equal(filesOnly(before), filesOnly(after)) {
				t.Fatalf("decompressing changed files: %v\n%v", before, after)
			}
			if list, _ := env.Compressed(ctx); len(list) != 0 {
				t.Fatalf("still compressed: %+v", list)
			}
		})
	}
}

// Folder times move when ditto swaps a file in; files must be identical.
func filesOnly(d []string) []string {
	return slices.DeleteFunc(slices.Clone(d), func(s string) bool { return !strings.Contains(s, "links=") })
}
