package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The test binary doubles as a fake docker.
func TestFakeDocker(t *testing.T) {
	dir := os.Getenv("FAKE_DOCKER")
	if dir == "" {
		t.Skip("helper")
	}
	args := os.Args[slices.Index(os.Args, "--")+1:]
	line := strings.Join(args, " ")
	log, _ := os.OpenFile(dir+"/log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	fmt.Fprintln(log, line)
	log.Close()
	switch {
	case strings.HasPrefix(line, "ps "):
		fmt.Println(`{"ID":"c1","Names":"old-db","State":"exited","Size":"5MB (virtual 1GB)","Platform":{"os":"linux"}}`)
		fmt.Println(`{"ID":"c2","Names":"web","State":"running","Size":"1MB"}`)
	case strings.HasPrefix(line, "inspect "):
		fmt.Println("sha256:inuse000000000000")
	case strings.HasPrefix(line, "image ls"):
		fmt.Println(`{"ID":"sha256:inuse000000000000","Repository":"web","Tag":"latest"}`)
		fmt.Println(`{"ID":"sha256:big000000000000","Repository":"builder","Tag":"v1","Size":"305MB"}`)
		fmt.Println(`{"ID":"sha256:dangling00000000","Repository":"<none>","Tag":"<none>"}`)
	case strings.HasPrefix(line, "image inspect --format {{.Size}}"):
		fmt.Println(200 << 20)
	case strings.HasPrefix(line, "system df"):
		fmt.Println(`{"Type":"Build Cache","Reclaimable":"2.5GB"}`)
	case strings.HasPrefix(line, "save "):
		os.Stdout.WriteString(strings.Repeat("layer data ", 100000))
	case line == "load":
		b, _ := io.ReadAll(os.Stdin)
		os.WriteFile(dir+"/loaded", b, 0o600)
	}
	os.Exit(0)
}

func fakeDocker(t *testing.T) string {
	dir := t.TempDir()
	old := dockerCommand
	dockerCommand = func(ctx context.Context, args ...string) *exec.Cmd {
		c := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestFakeDocker$", "--"}, args...)...)
		c.Env = append(os.Environ(), "FAKE_DOCKER="+dir)
		return c
	}
	t.Cleanup(func() { dockerCommand = old })
	return dir
}

func TestDocker(t *testing.T) {
	env, _ := fixture(t)
	dir := fakeDocker(t)
	list := func() map[string]Suggestion {
		out := map[string]Suggestion{}
		for _, s := range env.dockerSuggestions(ctx) {
			out[s.Kind+" "+s.Path] = s
		}
		return out
	}
	got := list()
	big := got["docker-image builder:v1"]
	if len(got) != 4 || !slices.Equal(big.Actions, []string{"compress", "delete"}) || got["docker-container old-db"].Size != 5e6 {
		t.Fatalf("%+v", got)
	}
	if big.Size != 305e6 {
		t.Fatal("disk usage ignored", big.Size)
	}
	if _, err := jsonLines("not json"); err == nil {
		t.Fatal("unreadable output accepted")
	}
	if _, err := env.CompressImage(ctx, got["docker-container old-db"].ID); err == nil {
		t.Fatal("compressed a container")
	}
	if _, err := env.CompressImage(ctx, big.ID); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(dir + "/log")
	if !strings.Contains(string(log), "image rm builder:v1") || strings.Contains(string(log), "volume") || strings.Contains(string(log), "--force builder:v1") {
		t.Fatalf("%s", log)
	}
	var archived Suggestion
	for _, s := range env.dockerSuggestions(ctx) {
		if s.Kind == "docker-archived" {
			archived = s
		}
	}
	if archived.Size == 0 || archived.Size > 10000 {
		t.Fatalf("%+v", archived)
	}
	if err := env.RestoreImage(ctx, archived.ID); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dir + "/loaded"); string(b) != strings.Repeat("layer data ", 100000) || len(env.dockerImages()) != 0 {
		t.Fatal("image not restored intact, or archive left")
	}
}
