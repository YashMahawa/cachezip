// Package mcp serves cachezip to AI agents over stdio (Model Context Protocol).
// It is written against the wire format to avoid an SDK dependency.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/YashMahawa/cachezip/internal/engine"
)

type args struct {
	Path     string   `json:"path"`
	Mode     string   `json:"mode"`
	Dir      string   `json:"dir"`
	Command  []string `json:"command"`
	Key      string   `json:"key"`
	Action   string   `json:"action"`
	Value    string   `json:"value"`
	ID       string   `json:"id"`
	Cached   bool     `json:"cached"`
	Fresh    bool     `json:"fresh"`
	Unproven bool     `json:"unproven"`
	InPlace  *bool    `json:"in_place"`
	Confirm  bool     `json:"confirm"`
}

type tool struct {
	name, about      string
	params           map[string]string // name -> "type: description"
	required         []string
	readOnly, danger bool
	run              func(context.Context, engine.Env, args) (any, error)
}

var errConfirm = errors.New("this removes files or installs a job: ask the user, then call again with confirm=true")

var tools = []tool{
	{name: "list_caches", about: "Find build caches with size, expected saving, last use and chosen mode.", readOnly: true,
		params: map[string]string{"cached": "boolean: only return the last scan", "fresh": "boolean: measure everything again; normally only caches that changed are"},
		run: func(ctx context.Context, e engine.Env, a args) (any, error) {
			if a.Cached {
				items, _ := e.Cached()
				return items, nil
			}
			if a.Fresh {
				return e.Rescan(ctx, nil)
			}
			return e.Scan(ctx, nil)
		}},
	{name: "list_compressed", about: "Everything that is compressed now, its size once unpacked, whether that fits, and the free space left after. Look here before restore.", readOnly: true,
		run: func(ctx context.Context, e engine.Env, _ args) (any, error) { return e.Compressed(ctx) }},
	{name: "check_busy", about: "Say whether a build or program is using a cache.", readOnly: true,
		params: map[string]string{"path": "string: cache folder"}, required: []string{"path"},
		run: func(_ context.Context, e engine.Env, a args) (any, error) {
			c, err := e.Lookup(a.Path)
			if err != nil {
				return nil, err
			}
			why := engine.BusyReason(c)
			return map[string]any{"busy": why != "", "reason": why}, nil
		}},
	{name: "advice", about: "The action that suits a cache best, and what the user should know before each action.", readOnly: true,
		params: map[string]string{"path": "string: cache folder"}, required: []string{"path"},
		run: func(ctx context.Context, e engine.Env, a args) (any, error) {
			it, err := e.Inspect(ctx, a.Path)
			if err != nil {
				return nil, err
			}
			know := map[string][]string{}
			for _, action := range []string{"compress", "archive", "idle", "clean"} {
				know[action] = e.Advice(it, action)
			}
			return map[string]any{"suggested": e.Suggested(it), "know_first": know}, nil
		}},
	{name: "disk", about: "How this disk can save space, and which packages would improve it.", readOnly: true,
		run: func(_ context.Context, e engine.Env, _ args) (any, error) { return e.Disk(e.Home), nil }},
	{name: "free_space", about: "Everything worth doing in one go: compresses or archives what suits, never deletes, skips what is in use. Without confirm it only returns the plan.", danger: true,
		params: map[string]string{"confirm": "boolean: the user agreed to the plan"},
		run: func(ctx context.Context, e engine.Env, a args) (any, error) {
			items, err := e.Scan(ctx, nil)
			if err != nil {
				return nil, err
			}
			now, later := e.Plan(items)
			if !a.Confirm {
				return map[string]any{"now": now, "later": later}, nil
			}
			var freed int64
			var results []map[string]any
			for _, s := range now {
				n, err := e.Do(ctx, s)
				r := map[string]any{"path": s.Path, "action": s.Action, "freed_bytes": n}
				if err != nil {
					r["why_not"] = err.Error()
				}
				freed += n
				results = append(results, r)
			}
			return map[string]any{"results": results, "freed_bytes": freed}, nil
		}},
	{name: "mount_all", about: "Mount compressed caches again, as after a restart.",
		run: func(ctx context.Context, e engine.Env, _ args) (any, error) {
			paths, err := e.MountAll(ctx)
			return map[string]any{"mounted": paths}, err
		}},
	{name: "set_mode", about: "Remember how a cache should be treated. Changes no cache files.",
		params: map[string]string{"path": "string: cache folder", "mode": "string: compress, archive or leave"}, required: []string{"path", "mode"},
		run: func(_ context.Context, e engine.Env, a args) (any, error) {
			return map[string]string{"path": a.Path, "mode": a.Mode}, e.SetMode(a.Path, a.Mode)
		}},
	{name: "compress", about: "Keep a cache usable but compressed; run again for new files. Uses the disk's own compression, or on other Linux disks a compressed mount.",
		params: map[string]string{"path": "string: cache folder", "confirm": "boolean: needed the first time where a mount is used; see advice"}, required: []string{"path"},
		run: func(ctx context.Context, e engine.Env, a args) (any, error) {
			c, err := e.Lookup(a.Path)
			if err != nil {
				return nil, err
			}
			if engine.UsesMount(c.Path) && !e.IsLive(c.Path) && !a.Confirm {
				return nil, errConfirm
			}
			return e.Compress(ctx, c, nil)
		}},
	{name: "archive", about: "Pack a cache, verify it, then permanently remove the folder. Restore brings it back.", danger: true,
		params: map[string]string{"path": "string: cache folder", "unproven": "boolean: allow a folder not proven rebuildable",
			"in_place": "boolean: free space while packing", "confirm": "boolean: the user agreed"},
		required: []string{"path", "confirm"},
		run: func(ctx context.Context, e engine.Env, a args) (any, error) {
			if !a.Confirm {
				return nil, errConfirm
			}
			c, err := e.Lookup(a.Path)
			if err != nil {
				return nil, err
			}
			e.InPlaceArchive = a.InPlace
			m, err := e.Archive(ctx, c, a.Unproven)
			return map[string]any{"path": c.Path, "bytes": m.Bytes, "packed_bytes": m.Packed}, err
		}},
	{name: "restore", about: "Decompress: bring back an archived cache, or turn a folder kept compressed into a plain one.",
		params: map[string]string{"path": "string: archived folder", "in_place": "boolean: shrink the archive while unpacking"}, required: []string{"path"},
		run: func(ctx context.Context, e engine.Env, a args) (any, error) {
			e.InPlaceRestore = a.InPlace
			return map[string]string{"restored": a.Path}, e.RestoreAndMark(ctx, a.Path)
		}},
	{name: "restore_for", about: "Restore whatever a build command needs. Call this before running the command yourself.",
		params:   map[string]string{"dir": "string: absolute folder the command will run in", "command": "array: the command and its arguments"},
		required: []string{"dir", "command"},
		run: func(ctx context.Context, e engine.Env, a args) (any, error) {
			if !filepath.IsAbs(a.Dir) {
				return nil, errors.New("dir must be absolute")
			}
			if err := e.Recover(); err != nil {
				return nil, err
			}
			done := []string{}
			for _, p := range e.Needed(a.Dir, a.Command, "") {
				if err := e.RestoreAndMark(ctx, p); err != nil {
					return nil, fmt.Errorf("restoring %s: %w", p, err)
				}
				done = append(done, p)
			}
			return map[string]any{"restored": done}, nil
		}},
	{name: "clean", about: "Permanently delete a cache that is proven rebuildable.", danger: true,
		params: map[string]string{"path": "string: cache folder", "confirm": "boolean: the user agreed"}, required: []string{"path", "confirm"},
		run: func(_ context.Context, e engine.Env, a args) (any, error) {
			if !a.Confirm {
				return nil, errConfirm
			}
			c, err := e.Lookup(a.Path)
			if err != nil {
				return nil, err
			}
			return map[string]string{"deleted": c.Path}, e.Clean(c)
		}},
	{name: "suggest", about: "List superseded builds and duplicate caches that could be removed, with reasons.", readOnly: true,
		run: func(ctx context.Context, e engine.Env, _ args) (any, error) { return e.Suggest(ctx) }},
	{name: "remove_suggestion", about: "Permanently delete one item from suggest (files, or a Docker image, stopped container or build cache; never volumes).", danger: true,
		params: map[string]string{"id": "string: id from suggest", "confirm": "boolean: the user agreed to this item"}, required: []string{"id", "confirm"},
		run: func(ctx context.Context, e engine.Env, a args) (any, error) {
			if !a.Confirm {
				return nil, errConfirm
			}
			return e.RemoveSuggestion(ctx, a.ID)
		}},
	{name: "compress_image", about: "Docker: save an unused image (from suggest) to a verified zstd archive, then remove it from Docker.", danger: true,
		params: map[string]string{"id": "string: id from suggest", "confirm": "boolean: the user agreed"}, required: []string{"id", "confirm"},
		run: func(ctx context.Context, e engine.Env, a args) (any, error) {
			if !a.Confirm {
				return nil, errConfirm
			}
			return e.CompressImage(ctx, a.ID)
		}},
	{name: "restore_image", about: "Docker: load an archived image back, then delete the archive.",
		params: map[string]string{"id": "string: id of a docker-archived suggestion"}, required: []string{"id"},
		run: func(ctx context.Context, e engine.Env, a args) (any, error) {
			return map[string]string{"restored": a.ID}, e.RestoreImage(ctx, a.ID)
		}},
	{name: "run_auto", about: "Apply the chosen modes now, as the background job does. May archive idle caches set to archive.", danger: true,
		params: map[string]string{"confirm": "boolean: the user agreed"}, required: []string{"confirm"},
		run: func(ctx context.Context, e engine.Env, a args) (any, error) {
			if !a.Confirm {
				return nil, errConfirm
			}
			return e.Auto(ctx)
		}},
	{name: "get_settings", about: "All preferences with their values and choices.", readOnly: true,
		run: func(_ context.Context, e engine.Env, _ args) (any, error) { return e.Settings() }},
	{name: "set_setting", about: "Change one preference. For lists give action add or remove. The list \"agents\" installs the cachezip skill for an AI agent (or all).",
		params: map[string]string{"key": "string: setting key", "value": "string: new value, folder or agent",
			"action": "string: add or remove, for lists", "confirm": "boolean: required to turn the background job on"},
		required: []string{"key", "value"},
		run: func(_ context.Context, e engine.Env, a args) (any, error) {
			if a.Key == "background" && a.Value == "on" && !a.Confirm {
				return nil, errConfirm
			}
			return map[string]string{"key": a.Key, "value": a.Value}, e.Set(a.Key, a.Action, a.Value)
		}},
}

func describe() []map[string]any {
	var out []map[string]any
	for _, t := range tools {
		props := map[string]any{}
		for name, spec := range t.params {
			kind, about := spec, ""
			for i := range spec {
				if spec[i] == ':' {
					kind, about = spec[:i], spec[i+2:]
					break
				}
			}
			p := map[string]any{"type": kind, "description": about}
			if kind == "array" {
				p["items"] = map[string]string{"type": "string"}
			}
			props[name] = p
		}
		schema := map[string]any{"type": "object", "properties": props}
		if t.required != nil {
			schema["required"] = t.required
		}
		out = append(out, map[string]any{"name": t.name, "description": t.about, "inputSchema": schema,
			"annotations": map[string]bool{"readOnlyHint": t.readOnly, "destructiveHint": t.danger}})
	}
	return out
}

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		Protocol  string          `json:"protocolVersion"`
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"params"`
}

// Serve answers newline-delimited JSON-RPC until the input closes.
func Serve(ctx context.Context, env engine.Env, in io.Reader, out io.Writer) error {
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 64<<10), 4<<20)
	enc := json.NewEncoder(out)
	reply := func(id json.RawMessage, key string, v any) error {
		return enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, key: v})
	}
	fail := func(id json.RawMessage, code int, msg string) error {
		return reply(id, "error", map[string]any{"code": code, "message": msg})
	}
	for lines.Scan() {
		var r request
		if err := json.Unmarshal(lines.Bytes(), &r); err != nil {
			if err := fail(json.RawMessage("null"), -32700, "parse error"); err != nil {
				return err
			}
			continue
		}
		if r.ID == nil {
			continue // notifications need no answer
		}
		var err error
		switch r.Method {
		case "initialize":
			version := r.Params.Protocol
			if version == "" {
				version = "2025-06-18"
			}
			err = reply(r.ID, "result", map[string]any{"protocolVersion": version, "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]string{"name": "cachezip", "version": engine.Version}})
		case "ping":
			err = reply(r.ID, "result", map[string]any{})
		case "tools/list":
			err = reply(r.ID, "result", map[string]any{"tools": describe()})
		case "tools/call":
			result, callErr := call(ctx, env, r.Params.Name, r.Params.Arguments)
			err = reply(r.ID, "result", map[string]any{"content": []map[string]string{{"type": "text", "text": result}}, "isError": callErr})
		default:
			err = fail(r.ID, -32601, "unknown method")
		}
		if err != nil {
			return err
		}
	}
	return lines.Err()
}

func call(ctx context.Context, env engine.Env, name string, raw json.RawMessage) (string, bool) {
	for _, t := range tools {
		if t.name != name {
			continue
		}
		var a args
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &a); err != nil {
				return "bad arguments: " + err.Error(), true
			}
		}
		v, err := t.run(ctx, env, a)
		if err != nil {
			return err.Error(), true
		}
		b, err := json.Marshal(v)
		if err != nil {
			return err.Error(), true
		}
		return string(b), false
	}
	return "unknown tool " + name, true
}
