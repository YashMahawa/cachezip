package engine

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Archive records list every file, so they are written and read one entry at a
// time: building the whole text first took most of the memory.

func writeRecord(path string, m Manifest) error {
	return writeFile(path, func(w io.Writer) error {
		entries := m.Entries
		m.Entries = nil
		head, err := json.Marshal(m)
		if err != nil {
			return err
		}
		// Entries is the last field, so the head ends in `"entries":null}`.
		const tail = "null}"
		if len(head) < len(tail) || string(head[len(head)-len(tail):]) != tail {
			return errors.New("unexpected record layout")
		}
		if _, err := w.Write(append(head[:len(head)-len(tail)], '[')); err != nil {
			return err
		}
		enc := json.NewEncoder(w)
		for i := range entries {
			if i > 0 {
				if _, err := io.WriteString(w, ","); err != nil {
					return err
				}
			}
			if err := enc.Encode(&entries[i]); err != nil {
				return err
			}
		}
		_, err = io.WriteString(w, "]}\n")
		return err
	})
}

func readRecord(path string) (Manifest, error) {
	var m Manifest
	err := eachEntry(path, &m, func(en Entry) { m.Entries = append(m.Entries, en) })
	return m, err
}

// eachEntry reads the fields of a record into m, but hands over its entries.
func eachEntry(path string, m *Manifest, do func(Entry)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(bufio.NewReaderSize(f, 64<<10))
	bad := func(err error) error { return fmt.Errorf("%s is damaged: %w", filepath.Base(path), err) }
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return bad(errors.Join(err, errors.New("not a record")))
	}
	rest := map[string]json.RawMessage{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return bad(err)
		}
		if key != "entries" {
			var v json.RawMessage
			if err := dec.Decode(&v); err != nil {
				return bad(err)
			}
			rest[key.(string)] = v
			continue
		}
		if t, err := dec.Token(); err != nil || t != json.Delim('[') {
			if t == nil && err == nil { // null: an empty folder
				continue
			}
			return bad(errors.Join(err, errors.New("no list of files")))
		}
		for dec.More() {
			var en Entry
			if err := dec.Decode(&en); err != nil {
				return bad(err)
			}
			do(en)
		}
		if _, err := dec.Token(); err != nil {
			return bad(err)
		}
	}
	// A record cut short must never pass for a shorter one.
	if _, err := dec.Token(); err != nil {
		return bad(err)
	}
	b, err := json.Marshal(rest)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, m)
}
