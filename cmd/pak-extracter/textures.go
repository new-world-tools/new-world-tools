package main

import (
	"crypto/sha1"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/new-world-tools/new-world-tools/dds"
	"github.com/zelenin/go-texconv"
)

var textureNames = regexp.MustCompile(`(?i)\.dds(?:\.a|\.[0-9]+a?)?$`)
var textureParts = regexp.MustCompile(`(?i)\.dds\.([0-9]+)(a?)$`)
var textureInputs = struct {
	sync.Mutex
	paths map[string]string
}{paths: make(map[string]string)}

func rememberTexture(fullPath, relativePath string) {
	if convertDdsTo == "" || !textureNames.MatchString(fullPath) {
		return
	}
	textureInputs.Lock()
	defer textureInputs.Unlock()
	textureInputs.paths[filepath.Clean(fullPath)] = relativePath
}

// Conversion runs only after every extraction task has finished. Parent and
// attached-alpha inputs survive until both conversions and hashes succeed.
func convertTextures() int {
	finish, err := beginTextureConversion()
	if err != nil {
		log.Printf("Texture conversion: %s", err)
		return 1
	}
	defer finish()
	groups := make(map[string][]string)
	missing := make(map[string]bool)
	for path := range textureInputs.paths {
		lower := strings.ToLower(path)
		if strings.HasSuffix(lower, ".dds") || strings.HasSuffix(lower, ".dds.a") {
			key := path
			if strings.HasSuffix(lower, ".a") {
				key = path[:len(path)-2]
			}
			groups[key] = append(groups[key], path)
			continue
		}
		match := textureParts.FindStringSubmatchIndex(path)
		if match == nil {
			continue
		}
		header := path[:match[0]+4]
		if match[4] != match[5] {
			header += ".a"
		}
		if _, ok := textureInputs.paths[header]; !ok {
			missing[header] = true
		}
	}
	failures := len(missing)
	for header := range missing {
		log.Printf("Missing selected DDS header: %s", header)
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		sort.Strings(groups[key])
		if err := convertTextureGroup(groups[key], missing[key+".a"]); err != nil {
			log.Printf("Texture %s: %s", key, err)
			failures++
		}
	}
	return failures
}

func convertTextureGroup(paths []string, keepSources bool) error {
	var sources []string
	var firstError error
	for _, path := range paths {
		log.Printf("Converting: %s", textureInputs.paths[path])
		result, err := dds.Convert(path, convertDdsTo, func(args []string) (int, error) {
			return texconv.Texconv(args, false, false, true)
		})
		if err != nil {
			log.Printf("DDS %s: %s", path, err)
			if firstError == nil {
				firstError = err
			}
		}
		if result == nil {
			continue
		}
		if result.Notice != "" {
			log.Printf("DDS %s: %s", path, result.Notice)
		}
		for _, output := range result.Outputs {
			if err := hashTextureOutput(path, output); err != nil {
				if firstError == nil {
					firstError = err
				}
			}
		}
		sources = append(sources, result.Sources...)
	}
	if firstError != nil {
		return firstError
	}
	if keepSources {
		log.Printf("Keeping parent sources for orphan attached-alpha streams")
		return nil
	}
	// An unselected attached alpha still needs the parent header for recovery.
	for _, path := range paths {
		if strings.HasSuffix(strings.ToLower(path), ".dds") {
			alpha := path + ".a"
			if _, selected := textureInputs.paths[alpha]; !selected {
				if _, err := os.Stat(alpha); err == nil {
					log.Printf("Keeping DDS sources: attached alpha was not selected: %s", alpha)
					return nil
				} else if !os.IsNotExist(err) {
					return err
				}
			}
		}
	}
	for _, source := range sources {
		// Only clean files extracted in this pass; never remove an old sidecar.
		name, selected := textureInputs.paths[filepath.Clean(source)]
		if !selected {
			continue
		}
		if err := os.Remove(source); err != nil {
			return fmt.Errorf("remove source: %w", err)
		}
		if hashSumFile != "" {
			for hashRegistry.Remove(name) {
			}
		}
	}
	return nil
}

func hashTextureOutput(source, output string) error {
	if hashSumFile == "" {
		return nil
	}
	f, err := os.Open(output)
	if err != nil {
		return err
	}
	defer f.Close()
	hasher := sha1.New()
	if _, err := io.Copy(hasher, f); err != nil {
		return err
	}
	relative := filepath.Join(filepath.Dir(textureInputs.paths[source]), filepath.Base(output))
	name := filepath.ToSlash(relative)
	for hashRegistry.Remove(name) {
	}
	hashRegistry.Add(name, hasher.Sum(nil))
	return nil
}
