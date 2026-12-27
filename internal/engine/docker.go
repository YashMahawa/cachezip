package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Volumes hold real data and are never listed or touched. Nothing is forced:
// Docker itself refuses to remove an image or container that is in use.

// dockerCommand builds a docker invocation; tests replace it.
var dockerCommand = func(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "docker", args...)
}

// worthPacking is the smallest image offered for compression.
const worthPacking = 100 << 20

// dockerImage records an image saved to a zstd archive and removed from Docker.
type dockerImage struct {
	ID     string   `json:"id"`
	Tags   []string `json:"tags"`
	Bytes  int64    `json:"bytes"`
	Disk   int64    `json:"disk_bytes"` // what the image took in Docker
	Packed int64    `json:"packed_bytes"`
	SHA256 string   `json:"sha256"` // of the uncompressed stream
}

func docker(ctx context.Context, args ...string) (string, error) {
	out, err := dockerCommand(ctx, args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return "", fmt.Errorf("docker: %s", strings.TrimSpace(string(exit.Stderr)))
	}
	return strings.TrimSpace(string(out)), err
}

// jsonLines reads one object per line. A line it cannot read is an error, so
// that nothing is ever called unused because a container was overlooked.
func jsonLines(s string) ([]map[string]string, error) {
	var out []map[string]string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var raw map[string]any // newer Docker nests objects, such as Platform
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			return nil, fmt.Errorf("unreadable docker output: %w", err)
		}
		m := map[string]string{}
		for k, v := range raw {
			m[k], _ = v.(string)
		}
		out = append(out, m)
	}
	return out, nil
}

// parseSize reads docker's decimal sizes such as "1.2GB (40%)".
func parseSize(s string) int64 {
	s, _, _ = strings.Cut(strings.TrimSpace(s), " ")
	i := strings.IndexFunc(s, func(r rune) bool { return r != '.' && (r < '0' || r > '9') })
	if i < 0 {
		return 0
	}
	n, _ := strconv.ParseFloat(s[:i], 64)
	mult := map[string]float64{"B": 1, "kB": 1e3, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12}[s[i:]]
	return int64(n * mult)
}

func dockerID(kind, ref string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + ref))
	return hex.EncodeToString(sum[:4])
}

func (e Env) dockerDir() string { return filepath.Join(e.StateDir, "docker") }

func (e Env) dockerImages() []dockerImage {
	files, _ := filepath.Glob(filepath.Join(e.dockerDir(), "*.json"))
	var out []dockerImage
	for _, f := range files {
		var d dockerImage
		if readJSON(f, &d) == nil && d.ID != "" {
			out = append(out, d)
		}
	}
	return out
}

// dockerSuggestions lists unused images, stopped containers, build cache and
// images already archived. No docker, or a stopped daemon, just means none.
func (e Env) dockerSuggestions(ctx context.Context) []Suggestion {
	var out []Suggestion
	for _, d := range e.dockerImages() {
		name := strings.Join(d.Tags, ", ")
		out = append(out, Suggestion{ID: dockerID("archived", d.ID), Kind: "docker-archived", Path: name, Size: d.Packed,
			Why: "archived image; takes " + Bytes(d.Disk) + " once restored", Risk: riskCheck, Actions: []string{"restore"}, ref: d.ID})
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	containers, err := docker(ctx, "ps", "--all", "--size", "--no-trunc", "--format", "{{json .}}")
	if err != nil {
		return out
	}
	list, err := jsonLines(containers)
	if err != nil {
		return out
	}
	used := map[string]bool{}
	for _, c := range list {
		if img, err := docker(ctx, "inspect", "--type", "container", "--format", "{{.Image}}", c["ID"]); err == nil {
			used[img] = true
		} else {
			return out // without this, unused images cannot be told apart
		}
		if c["State"] != "exited" && c["State"] != "dead" && c["State"] != "created" {
			continue
		}
		if size := parseSize(c["Size"]); size > 0 {
			out = append(out, Suggestion{ID: dockerID("container", c["ID"]), Kind: "docker-container", Path: c["Names"], Size: size,
				Why: "stopped container; anything written inside it is lost", Risk: riskCheck, Actions: []string{"delete"}, ref: c["ID"]})
		}
	}
	images, err := docker(ctx, "image", "ls", "--no-trunc", "--format", "{{json .}}")
	if err != nil {
		return out
	}
	listed, err := jsonLines(images)
	if err != nil {
		return out
	}
	tags := map[string][]string{}
	// With the containerd store, inspect reports only the compressed content;
	// the listing includes the unpacked copy too.
	onDisk := map[string]int64{}
	var order []string
	for _, img := range listed {
		id := img["ID"]
		onDisk[id] = max(onDisk[id], parseSize(img["Size"]))
		if _, seen := tags[id]; !seen {
			order = append(order, id)
			tags[id] = nil
		}
		if img["Repository"] != "<none>" && img["Tag"] != "<none>" {
			tags[id] = append(tags[id], img["Repository"]+":"+img["Tag"])
		}
	}
	for _, id := range order {
		if used[id] {
			continue
		}
		raw, err := docker(ctx, "image", "inspect", "--format", "{{.Size}}", id)
		size, _ := strconv.ParseInt(raw, 10, 64)
		size = max(size, onDisk[id])
		if err != nil || size == 0 {
			continue
		}
		s := Suggestion{ID: dockerID("image", id), Kind: "docker-image", Path: strings.Join(tags[id], ", "), Size: size, ref: id,
			Why: "no container uses it (shared layers may free less)", Risk: riskCheck, Actions: []string{"delete"}}
		switch {
		case len(tags[id]) == 0:
			s.Path, s.Why = "untagged "+strings.TrimPrefix(id, "sha256:")[:min(12, len(strings.TrimPrefix(id, "sha256:")))], "left over from an earlier build"
			s.Risk = riskRebuild
		case size >= worthPacking:
			s.Actions = []string{"compress", "delete"}
		}
		out = append(out, s)
	}
	if usage, err := docker(ctx, "system", "df", "--format", "{{json .}}"); err == nil {
		rows, _ := jsonLines(usage)
		for _, u := range rows {
			if size := parseSize(u["Reclaimable"]); u["Type"] == "Build Cache" && size > 0 {
				out = append(out, Suggestion{ID: dockerID("build", "cache"), Kind: "docker-build-cache", Path: "Docker build cache", Size: size,
					Why: "unused build cache; the next build recreates it", Risk: riskRebuild, Actions: []string{"delete"}})
			}
		}
	}
	return out
}

func (e Env) removeDocker(ctx context.Context, s Suggestion) error {
	switch s.Kind {
	case "docker-container":
		_, err := docker(ctx, "rm", s.ref)
		return err
	case "docker-build-cache":
		_, err := docker(ctx, "builder", "prune", "--force")
		return err
	case "docker-image":
		return removeImage(ctx, s.ref, strings.Split(s.Path, ", "), strings.HasPrefix(s.Path, "untagged "))
	}
	return errors.New("this one cannot be deleted")
}

func removeImage(ctx context.Context, id string, tags []string, untagged bool) error {
	if untagged {
		tags = []string{id}
	}
	_, err := docker(ctx, append([]string{"image", "rm"}, tags...)...)
	return err
}

// CompressImage saves an unused image to a zstd archive, reads the archive back
// to check it, and only then removes the image from Docker.
func (e Env) CompressImage(ctx context.Context, id string) (string, error) {
	s, err := e.suggestion(ctx, id)
	if err != nil {
		return "", err
	}
	if s.Kind != "docker-image" || !slices.Contains(s.Actions, "compress") {
		return "", errors.New("only an unused, tagged image of some size can be compressed")
	}
	conf, err := e.Load()
	if err != nil {
		return "", err
	}
	unlock, err := e.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := os.MkdirAll(e.dockerDir(), 0o700); err != nil {
		return "", err
	}
	if free, err := freeSpace(e.dockerDir()); err != nil {
		return "", err
	} else if free < s.Size+margin {
		return "", fmt.Errorf("not enough free space: need up to %s, have %s", Bytes(s.Size+margin), Bytes(free))
	}
	d := dockerImage{Disk: s.Size, ID: s.ref, Tags: strings.Split(s.Path, ", ")}
	base := filepath.Join(e.dockerDir(), dockerID("archived", s.ref))
	part := base + ".part"
	defer os.Remove(part)
	f, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	zw, err := zstd.NewWriter(f, encoderOptions(conf.Strength)...)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	count := &counter{}
	save := dockerCommand(ctx, append([]string{"save"}, d.Tags...)...)
	save.Stdout = io.MultiWriter(zw, sum, count)
	if err := save.Run(); err != nil {
		return "", fmt.Errorf("docker save: %w", err)
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	// Closed before the rename: Windows will not rename an open file.
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return "", err
	}
	d.Bytes, d.SHA256 = count.n, hex.EncodeToString(sum.Sum(nil))
	if err := readBack(part, d.SHA256, io.Discard); err != nil {
		return "", fmt.Errorf("verifying: %w", err)
	}
	info, err := os.Stat(part)
	if err != nil {
		return "", err
	}
	d.Packed = info.Size()
	if d.Packed > s.Size*7/10 {
		return "", fmt.Errorf("left as it is: compressing would only take it from %s to %s", Bytes(s.Size), Bytes(d.Packed))
	}
	if err := os.Rename(part, base+".tar.zst"); err != nil {
		return "", err
	}
	syncDir(e.dockerDir())
	if err := writeJSON(base+".json", d); err != nil {
		return "", err
	}
	if err := removeImage(ctx, d.ID, d.Tags, false); err != nil {
		// Drop the archive only if Docker still has everything.
		for _, tag := range d.Tags {
			if _, gone := docker(ctx, "image", "inspect", "--format", "{{.Id}}", tag); gone != nil {
				return "", fmt.Errorf("%w; some names were removed, so the archive is kept", err)
			}
		}
		os.Remove(base + ".json")
		os.Remove(base + ".tar.zst")
		return "", err
	}
	return fmt.Sprintf("Archived in %s, freeing about %s", Bytes(d.Packed), Bytes(d.Disk-d.Packed)), nil
}

type counter struct{ n int64 }

func (c *counter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

func readBack(path, want string, to io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
	if err != nil {
		return err
	}
	defer zr.Close()
	sum := sha256.New()
	if _, err := io.Copy(io.MultiWriter(to, sum), zr); err != nil {
		return err
	}
	if hex.EncodeToString(sum.Sum(nil)) != want {
		return errors.New("archive does not match its checksum")
	}
	return nil
}

// RestoreImage loads an archived image back into Docker, then deletes the archive.
func (e Env) RestoreImage(ctx context.Context, id string) error {
	unlock, err := e.lock()
	if err != nil {
		return err
	}
	defer unlock()
	for _, d := range e.dockerImages() {
		base := filepath.Join(e.dockerDir(), dockerID("archived", d.ID))
		if id != dockerID("archived", d.ID) {
			continue
		}
		// Check the whole archive before Docker sees any of it.
		if err := readBack(base+".tar.zst", d.SHA256, io.Discard); err != nil {
			return err
		}
		load := dockerCommand(ctx, "load")
		in, err := load.StdinPipe()
		if err != nil {
			return err
		}
		var msg strings.Builder
		load.Stderr = &msg
		if err := load.Start(); err != nil {
			return err
		}
		copyErr := readBack(base+".tar.zst", d.SHA256, in)
		in.Close()
		if err := errors.Join(load.Wait(), copyErr); err != nil {
			return fmt.Errorf("docker load: %w %s", err, msg.String())
		}
		for _, tag := range d.Tags {
			if _, err := docker(ctx, "image", "inspect", "--format", "{{.Id}}", tag); err != nil {
				return fmt.Errorf("%s did not appear after loading; the archive is kept", tag)
			}
		}
		os.Remove(base + ".json")
		return os.Remove(base + ".tar.zst")
	}
	return errors.New("no archived image with that id")
}
