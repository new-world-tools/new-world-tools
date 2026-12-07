package main

import (
	"bytes"
	"fmt"
	"log"
	"os"

	"github.com/new-world-tools/new-world-tools/asset"
)

func loadCatalog(path string) (map[string]*asset.AssetInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// Catalog references seek repeatedly and read strings a byte at a time.
	// A memory reader keeps the existing parser without per-byte file syscalls.
	reader := bytes.NewReader(data)
	log.Printf("Parsing the catalog...")
	catalog, err := asset.ParseAssetCatalog(reader)
	if err != nil {
		return nil, fmt.Errorf("parse catalog: %w", err)
	}
	assets := make(map[string]*asset.AssetInfo, catalog.AssetIdToInfoNumEntries)
	for _, reference := range catalog.AssetIdToInfo {
		info, err := reference.Load(reader, catalog)
		if err != nil {
			return nil, fmt.Errorf("load asset: %w", err)
		}
		assets[info.AssetId.String()] = info
	}
	return assets, nil
}
