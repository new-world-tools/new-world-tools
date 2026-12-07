package main

import (
	"archive/zip"
	"fmt"
	"path/filepath"

	"github.com/new-world-tools/new-world-tools/pak"
)

// Filters choose texture families when conversion is enabled. Discover their
// names before extracting, since a header and its parts may live in later PAKs.
func selectTextureFamilies(archives []*pak.Pak) (map[string]bool, error) {
	selected := make(map[string]bool)
	if convertDdsTo == "" {
		return selected, nil
	}
	for _, archive := range archives {
		catalog, err := zip.OpenReader(archive.GetPath())
		if err != nil {
			return nil, err
		}
		for _, file := range catalog.File {
			if !match(file.Name) {
				continue
			}
			if family := textureFamily(relativeFilePath(archive.GetPath(), file.Name)); family != "" {
				selected[family] = true
			}
		}
		if err := catalog.Close(); err != nil {
			return nil, fmt.Errorf("close PAK catalog: %w", err)
		}
	}
	return selected, nil
}

func textureFamily(path string) string {
	match := textureNames.FindStringIndex(path)
	if match == nil {
		return ""
	}
	return filepath.Clean(path[:match[0]+4])
}
