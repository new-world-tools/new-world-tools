package dds

import (
	"fmt"
	"io"
	"os"
	"strings"
)

func (t *texture) part(number int) string {
	if strings.HasSuffix(strings.ToLower(t.path), ".dds.a") {
		return fmt.Sprintf("%s.%da", t.path[:len(t.path)-2], number)
	}
	return fmt.Sprintf("%s.%d", t.path, number)
}

func (t *texture) sources() []string {
	paths := []string{t.path}
	for n := 1; n <= t.streamed; n++ {
		paths = append(paths, t.part(n))
	}
	return paths
}

func (t *texture) persistentSize() int64 {
	var size int64
	for _, n := range t.sizes[t.streamed:] {
		size += n
	}
	return size
}

func (t *texture) validate() error {
	if err := exactSize(t.path, headerSize+t.persistentSize()); err != nil {
		return err
	}
	for mip, size := range t.sizes[:t.streamed] {
		if err := exactSize(t.part(t.streamed-mip), size); err != nil {
			return err
		}
	}
	return nil
}

func exactSize(path string, expected int64) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != expected {
		return fmt.Errorf("%s: expected %d bytes, got %d", path, expected, info.Size())
	}
	return nil
}

func copyRange(dst io.Writer, path string, offset, size int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.CopyN(dst, io.NewSectionReader(f, offset, size), size)
	return err
}

func (t *texture) write(path string, preview bool) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(t.normalized(preview)); err != nil {
		return err
	}
	for mip, size := range t.sizes[:t.streamed] {
		if err := copyRange(f, t.part(t.streamed-mip), 0, size); err != nil {
			return err
		}
	}
	if err := copyRange(f, t.path, headerSize, t.persistentSize()); err != nil {
		return err
	}
	return f.Close()
}
