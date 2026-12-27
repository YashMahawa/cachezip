package engine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"

	"github.com/klauspost/compress/zlib"
	"golang.org/x/sys/unix"
)

// macOS reads files compressed in its own format like any other, on APFS and
// HFS+. ditto writes that format only for files above some 16 KB, which leaves
// out most of node_modules, so it is written here.
//
// A small file fits, after a header, in the extended attribute. A larger one is
// cut into 64 KB blocks in the resource fork, behind a table of their places.

const (
	decmpfsAttr   = "com.apple.decmpfs"
	decmpfsBlock  = 64 << 10
	decmpfsInline = 3802 // the most an attribute may hold
	forkData      = 256  // where the data starts in the resource fork
)

var errNoGain = errors.New("does not get smaller")

func decmpfsHeader(kind uint32, size int64) []byte {
	h := make([]byte, 16)
	copy(h, "fpmc")
	binary.LittleEndian.PutUint32(h[4:], kind)
	binary.LittleEndian.PutUint64(h[8:], uint64(size))
	return h
}

// squeeze compresses one block, or marks it as stored when that is shorter.
func squeeze(zw *zlib.Writer, buf *bytes.Buffer, block []byte) ([]byte, error) {
	buf.Reset()
	zw.Reset(buf)
	if _, err := zw.Write(block); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > len(block) {
		buf.Reset()
		buf.WriteByte(0xff)
		buf.Write(block)
	}
	return buf.Bytes(), nil
}

// writeCompressed makes a new file at dest that reads the same as src. Whoever
// calls it checks that before using it.
func writeCompressed(src, dest string, size int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	zw, err := zlib.NewWriterLevel(io.Discard, 6)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	block := make([]byte, min(size, decmpfsBlock))
	next := func(left int64) ([]byte, error) {
		b := block[:min(left, decmpfsBlock)]
		if _, err := io.ReadFull(in, b); err != nil {
			return nil, err
		}
		return squeeze(zw, &buf, b)
	}

	if size <= decmpfsBlock {
		b, err := next(size)
		if err != nil {
			return err
		}
		if len(b)+16 <= decmpfsInline {
			return seal(dest, append(decmpfsHeader(3, size), b...))
		}
		if _, err := in.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}

	fork, err := os.OpenFile(dest+"/..namedfork/rsrc", os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer fork.Close()
	blocks := int((size + decmpfsBlock - 1) / decmpfsBlock)
	table := make([]byte, 4+8*blocks)
	binary.LittleEndian.PutUint32(table, uint32(blocks))
	at := int64(len(table))
	for i := range blocks {
		b, err := next(size - int64(i)*decmpfsBlock)
		if err != nil {
			return err
		}
		binary.LittleEndian.PutUint32(table[4+8*i:], uint32(at))
		binary.LittleEndian.PutUint32(table[8+8*i:], uint32(len(b)))
		if _, err := fork.WriteAt(b, forkData+4+at); err != nil {
			return err
		}
		at += int64(len(b))
		if (at+4095)/4096 >= (size+4095)/4096 {
			return errNoGain
		}
	}
	// The resource fork's own header, and the map that must follow its data.
	head := make([]byte, forkData+4)
	for i, v := range []uint32{forkData, uint32(forkData + 4 + at), uint32(4 + at), 50} {
		binary.BigEndian.PutUint32(head[4*i:], v)
	}
	binary.BigEndian.PutUint32(head[forkData:], uint32(at))
	tail := make([]byte, 50)
	copy(tail[24:], "\x00\x1c\x00\x32\x00\x00cmpf\x00\x00\x00\x0a\x00\x01\xff\xff")
	for _, part := range []struct {
		b  []byte
		at int64
	}{{head, 0}, {table, forkData + 4}, {tail, forkData + 4 + at}} {
		if _, err := fork.WriteAt(part.b, part.at); err != nil {
			return err
		}
	}
	if err := fork.Close(); err != nil {
		return err
	}
	return seal(dest, decmpfsHeader(4, size))
}

// seal tells the system that the file is compressed.
func seal(path string, attr []byte) error {
	if err := unix.Setxattr(path, decmpfsAttr, attr, 0); err != nil {
		return err
	}
	return unix.Chflags(path, ufCompressed)
}

// plainAttrs reports that a file has nothing that a new copy would lose.
func plainAttrs(path string) bool {
	buf := make([]byte, 4096)
	n, err := unix.Listxattr(path, buf)
	if err != nil {
		return false
	}
	for _, name := range bytes.Split(buf[:n], []byte{0}) {
		if s := string(name); s != "" && s != "com.apple.provenance" {
			return false
		}
	}
	return true
}
