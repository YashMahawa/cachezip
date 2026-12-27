package engine

import "path/filepath"

// existingParent is path or its nearest ancestor that exists.
func existingParent(path string) string {
	for !exists(path) && path != filepath.Dir(path) {
		path = filepath.Dir(path)
	}
	return path
}

// inPlaceCapable reports whether path is on a filesystem where in-place
// operation is offered. Replaceable in tests.
var inPlaceCapable = platformInPlace

// InPlaceArchiveOffered reports whether in-place archiving exists for path.
// In-place restore exists everywhere.
func InPlaceArchiveOffered(path string) bool { return inPlaceCapable(existingParent(path)) }

// InPlaceArchiveFor says whether archiving path would free originals as it goes.
func (e Env) InPlaceArchiveFor(path string) bool {
	if !InPlaceArchiveOffered(path) {
		return false
	}
	if e.InPlaceArchive != nil {
		return *e.InPlaceArchive
	}
	c, err := e.Load()
	return err == nil && c.InPlaceArchive
}

// InPlaceRestoreFor says whether restoring path would free the archive as it goes.
func (e Env) InPlaceRestoreFor(path string) bool {
	if e.InPlaceRestore != nil {
		return *e.InPlaceRestore
	}
	c, err := e.Load()
	return err == nil && c.InPlaceRestore
}
