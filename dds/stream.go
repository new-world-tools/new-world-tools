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
	parts := t.streamed
	if t.topLevelPart != "" {
		parts = t.alphaParts
	}
	for n := 1; n <= parts; n++ {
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
	if err := exactSize(t.path, headerSize+t.persistentSize()*int64(t.faces)); err != nil {
		return err
	}
	if t.topLevelPart != "" {
		for mip := 0; mip < t.alphaParts; mip++ {
			if err := exactSize(t.part(t.alphaParts-mip), t.sizes[mip]); err != nil {
				return err
			}
		}
		return nil
	}
	for mip, size := range t.sizes[:t.streamed] {
		if err := exactSize(t.part(t.streamed-mip), size*int64(t.faces)); err != nil {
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

func (t *texture) write(path string, face int, preview bool) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(t.normalized(preview, face >= 0)); err != nil {
		return err
	}
	if t.topLevelPart != "" {
		if err := copyRange(f, t.topLevelPart, 0, t.sizes[0]); err != nil {
			return err
		}
		return f.Close()
	}
	first, count := 0, t.faces
	if face >= 0 {
		first, count = face, 1
	}
	for current := first; current < first+count; current++ {
		for mip, size := range t.sizes[:t.streamed] {
			if err := copyRange(f, t.part(t.streamed-mip), int64(current)*size, size); err != nil {
				return err
			}
		}
		tail := t.persistentSize()
		if err := copyRange(f, t.path, headerSize+int64(current)*tail, tail); err != nil {
			return err
		}
	}
	return f.Close()
}
