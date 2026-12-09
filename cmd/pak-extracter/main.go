package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-ole/go-ole"
	"github.com/new-world-tools/new-world-tools/dds"
	"github.com/new-world-tools/new-world-tools/hash"
	"github.com/new-world-tools/new-world-tools/pak"
	"github.com/new-world-tools/new-world-tools/profiler"
	"github.com/new-world-tools/new-world-tools/reader"
	"github.com/new-world-tools/new-world-tools/reader/azcs"
	"github.com/xypwn/filediver/wwise"
	"github.com/zelenin/go-texconv"
	workerpool "github.com/zelenin/go-worker-pool"
)

var rePak = regexp.MustCompile(`.pak$`)

const (
	defaultThreads int64 = 3
	maxThreads     int64 = 10
)

var (
	pool           *workerpool.Pool
	inputPath      string
	outputDir      string
	hashSumFile    string
	decompressAzcs bool
	convertDdsTo   string
	extractWem     bool
	fixLuac        bool
	hashRegistry   *hash.Registry
	pr             *profiler.Profiler
)

var (
	excludeRe       *regexp.Regexp
	includeRe       *regexp.Regexp
	includePriority bool
)

var supportedFormatsForDdsConverting = map[string]bool{
	"jpg": true,
	"png": true,
	//"webp": true,
}

func main() {
	pr = profiler.New()

	var err error

	inputPathPtr := flag.String("input", "", "directory or .pak path")
	outputDirPtr := flag.String("output", "./extract", "directory path")
	threadsPtr := flag.Int64("threads", defaultThreads, fmt.Sprintf("1-%d", maxThreads))
	hashSumFilePtr := flag.String("hash", "", "hash sum path")
	decompressAzcsPtr := flag.Bool("decompress-azcs", false, "decompress AZCS (Amazon Object Stream)")
	convertDdsToPtr := flag.String("convert-dds-to", "", "convert .dds to (supported formats: jpg, png)")
	extractWemPtr := flag.Bool("extract-wem", false, "extract WEM from BNK")
	fixLuacPtr := flag.Bool("fix-luac", false, "fix .luac header for unluac")
	excludePtr := flag.String("exclude", "", "regexp")
	includePtr := flag.String("include", "", "regexp")
	includePriorityPtr := flag.Bool("include-priority", false, "include flag priority")
	flag.Parse()

	if *excludePtr != "" {
		re, err := regexp.Compile(*excludePtr)
		if err != nil {
			log.Fatalf("regexp.Compile: %s", err)
		}
		excludeRe = re
	}
	if *includePtr != "" {
		re, err := regexp.Compile(*includePtr)
		if err != nil {
			log.Fatalf("regexp.Compile: %s", err)
		}
		includeRe = re
	}
	includePriority = *includePriorityPtr

	inputPath = *inputPathPtr

	inputPath, err = filepath.Abs(filepath.Clean(inputPath))
	if err != nil {
		log.Fatalf("filepath.Abs: %s", err)
	}

	fi, err := os.Stat(inputPath)
	if os.IsNotExist(err) {
		log.Fatalf("'%s' does not exist", inputPath)
	}

	isDir := fi.IsDir()

	outputDir, err = filepath.Abs(filepath.Clean(*outputDirPtr))
	if err != nil {
		log.Fatalf("filepath.Abs: %s", err)
	}

	threads := *threadsPtr
	if threads < 1 || threads > maxThreads {
		threads = defaultThreads
	}
	log.Printf("The number of threads is set to %d", threads)

	hashSumFile = *hashSumFilePtr
	if hashSumFile != "" {
		hashSumFile, err = filepath.Abs(filepath.Clean(hashSumFile))
		if err != nil {
			log.Fatalf("filepath.Abs: %s", err)
		}
		hashRegistry = hash.NewRegistry()
	}

	decompressAzcs = *decompressAzcsPtr
	convertDdsTo = *convertDdsToPtr
	if convertDdsTo != "" && !supportedFormatsForDdsConverting[convertDdsTo] {
		log.Fatalf("Unsupported format for converting: %s", convertDdsTo)
	}
	extractWem = *extractWemPtr
	fixLuac = *fixLuacPtr

	err = os.MkdirAll(outputDir, 0755)
	if err != nil {
		log.Fatalf("MkdirAll: %s", err)
	}

	var pakFiles []*pak.Pak
	if isDir {
		pakFiles, err = pak.FindAll(inputPath)
		if err != nil {
			log.Fatalf("pak.FindAll: %s", err)
		}
	} else {
		if !rePak.MatchString(inputPath) {
			log.Fatalf("Not valid .pak: %s", inputPath)
		}
		pakFiles = []*pak.Pak{pak.NewPak(inputPath)}
	}

	textureFamilies, err := selectTextureFamilies(pakFiles)
	if err != nil {
		log.Fatalf("Texture discovery: %s", err)
	}

	pool = workerpool.NewPool(threads, 1000)

	extractionErrors := 0
	errorsDone := make(chan struct{})
	go func() {
		defer close(errorsDone)
		errorChan := pool.Errors()

		for {
			err, ok := <-errorChan
			if !ok {
				break
			}

			extractionErrors++
			log.Printf("err: %s", err)
		}
	}()

	var id int64
	for _, pakFile := range pakFiles {
		id++
		log.Printf("Working: %s", pakFile.GetPath())

		files, err := pakFile.GetFiles()
		if err != nil {
			log.Fatalf("pakFile.GetFiles: %s", err)
		}

		for _, file := range files {
			if match(file.Name) || textureFamilies[textureFamily(relativeFilePath(pakFile.GetPath(), file.Name))] {
				addTask(id, pakFile, file)
			}
		}

		pakFile.Close()
	}

	pool.Wait()
	<-errorsDone

	textureErrors := 0
	if convertDdsTo != "" {
		if extractionErrors == 0 {
			textureErrors = convertTextures(threads)
		} else {
			log.Printf("Skipping DDS conversion because extraction failed")
		}
	}

	if hashSumFile != "" {
		log.Printf("Writing %s", hashSumFile)

		hashes := hashRegistry.Hashes()

		hashSumsFile, err := os.Create(hashSumFile)
		if err != nil {
			log.Fatalf("os.Create: %s", err)
		}
		defer hashSumsFile.Close()

		for _, fileHash := range hashes {
			_, err = hashSumsFile.WriteString(fmt.Sprintf("%x *%s\n", fileHash.Hash, fileHash.FileName))
			if err != nil {
				log.Fatalf("hashSumsFile.WriteString: %s", err)
			}
		}
	}

	log.Printf("PeakMemory: %0.1fMb Duration: %s", float64(pr.GetPeakMemory())/1024/1024, pr.GetDuration().String())
	if extractionErrors > 0 || textureErrors > 0 {
		log.Printf("Failed extractions: %d; failed texture groups: %d", extractionErrors, textureErrors)
		os.Exit(1)
	}
}

func match(fileName string) bool {
	if excludeRe == nil && includeRe != nil {
		return includeRe.MatchString(fileName)
	}

	if excludeRe != nil && includeRe == nil {
		return !excludeRe.MatchString(fileName)
	}

	if excludeRe == nil || includeRe == nil {
		return true
	}

	if excludeRe != nil && includeRe != nil {
		if includePriority {
			if includeRe.MatchString(fileName) {
				return true
			} else {
				return !excludeRe.MatchString(fileName)
			}
		} else {
			if excludeRe.MatchString(fileName) {
				return false
			} else {
				return includeRe.MatchString(fileName)
			}
		}
	}

	if includePriority {
		return includeRe.MatchString(fileName) || !excludeRe.MatchString(fileName)
	} else {
		return !excludeRe.MatchString(fileName) && includeRe.MatchString(fileName)
	}
}

var luacSig = []byte{0x04, 0x00, 0x1b, 0x4c, 0x75, 0x61}

type TaskError struct {
	Pak  string
	Path string
	Err  error
}

func (err *TaskError) Error() string {
	return fmt.Sprintf("[%s:/%s] %s", err.Pak, err.Path, err.Err)
}

func newTaskError(pak string, path string, err error) *TaskError {
	return &TaskError{
		Pak:  pak,
		Path: path,
		Err:  err,
	}
}

var wemSig = []byte("RIFF")

func addTask(id int64, pakFile *pak.Pak, file *pak.File) {
	pool.AddTask(func(ctx context.Context) error {
		var err error

		relFilePath := relativeFilePath(pakFile.GetPath(), file.Name)
		fullFilePath := filepath.ToSlash(filepath.Clean(filepath.Join(outputDir, relFilePath)))
		err = os.MkdirAll(filepath.Dir(fullFilePath), 0755)
		if err != nil {
			return newTaskError(pakFile.GetPath(), file.Name, err)
		}

		dest, err := os.Create(fullFilePath)
		if err != nil {
			return newTaskError(pakFile.GetPath(), file.Name, err)
		}

		decompressReader, err := file.Decompress()
		if err != nil {
			return newTaskError(pakFile.GetPath(), file.Name, err)
		}
		defer decompressReader.Close()

		var r io.Reader

		bufReader := bufio.NewReaderSize(decompressReader, 1024*1024)

		sigData, err := bufReader.Peek(8)
		if err != nil && err != io.EOF {
			return newTaskError(pakFile.GetPath(), file.Name, err)
		}

		r = bufReader

		if decompressAzcs {
			if bytes.Equal(azcs.Signature, sigData[:len(azcs.Signature)]) {
				r, err = azcs.NewReader(r)
				if err != nil {
					return newTaskError(pakFile.GetPath(), file.Name, err)
				}
			}
		}

		if fixLuac {
			if bytes.Equal(luacSig, sigData[:len(luacSig)]) {
				err = reader.SkipBytes(r, 2)
				if err != nil {
					return newTaskError(pakFile.GetPath(), file.Name, err)
				}
			}
		}

		if hashSumFile == "" {
			_, err = io.Copy(dest, r)
			if err != nil {
				return newTaskError(pakFile.GetPath(), file.Name, err)
			}
		} else {
			hasher := sha1.New()
			reader := io.TeeReader(r, hasher)

			_, err = io.Copy(dest, reader)
			if err != nil {
				return newTaskError(pakFile.GetPath(), file.Name, err)
			}

			hashRegistry.Add(relFilePath, hasher.Sum(nil))
		}

		if err := dest.Close(); err != nil {
			return err
		}

		err = os.Chtimes(fullFilePath, time.Now(), file.GetModifiedTime())
		if err != nil {
			return err
		}

		rememberTexture(fullFilePath, relFilePath)

		if extractWem && filepath.Ext(file.Name) == ".bnk" {
			f, err := os.Open(fullFilePath)
			if err != nil {
				return err
			}

			bf, err := wwise.OpenBnk(f, nil)
			if err != nil {
				return err
			}

			wemCount := bf.NumFiles()
			for i := range wemCount {
				rs, err := bf.OpenFile(i)
				if err != nil {
					return err
				}

				buf := bufio.NewReaderSize(rs, 1024*1024)
				sample, err := buf.Peek(4)
				if err != nil {
					return err
				}

				if !bytes.Equal(wemSig, sample) {
					continue
				}

				fileName := filepath.ToSlash(path.Join(filepath.Dir(relFilePath), buildWemName(filepath.Base(relFilePath), i, wemCount, bf.FileID(i))))
				wemPath := filepath.ToSlash(filepath.Clean(filepath.Join(outputDir, fileName)))

				dest, err := os.Create(wemPath)
				if err != nil {
					return err
				}

				if hashSumFile == "" {
					_, err = io.Copy(dest, buf)
					if err != nil {
						return newTaskError(pakFile.GetPath(), fileName, err)
					}
				} else {
					hasher := sha1.New()
					reader := io.TeeReader(buf, hasher)

					_, err = io.Copy(dest, reader)
					if err != nil {
						return newTaskError(pakFile.GetPath(), fileName, err)
					}

					hashRegistry.Add(fileName, hasher.Sum(nil))
				}

				dest.Close()
			}

			f.Close()

			if wemCount > 0 {
				os.Remove(fullFilePath)
				if hashSumFile != "" {
					hashRegistry.Remove(relFilePath)
				}
			}
		}

		return nil
	})
}

func buildWemName(fileName string, index int, maxIndex int, wemId uint32) string {
	width := len(fmt.Sprint(maxIndex))
	if width < 2 {
		width = 2
	}
	return fmt.Sprintf("%s-%0*d-%d.wem", strings.TrimSuffix(fileName, filepath.Ext(fileName)), width, index+1, wemId)
}

func relativeFilePath(pakPath, name string) string {
	basePath := inputPath
	if rePak.MatchString(inputPath) {
		basePath = filepath.Dir(inputPath)
	}
	return filepath.ToSlash(filepath.Join(strings.ReplaceAll(filepath.Dir(pakPath), basePath, ""), name))
}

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

var textureNames = regexp.MustCompile(`(?i)\.dds(?:\.a|\.[0-9]+a?)?$`)
var textureParts = regexp.MustCompile(`(?i)\.dds\.([0-9]+)(a?)$`)

var textureInputs = struct {
	sync.Mutex
	paths map[string]string
}{
	paths: make(map[string]string),
}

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
func convertTextures(threads int64) int {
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

	pool = workerpool.NewPool(threads, 1000)

	go func() {
		errorChan := pool.Errors()

		for {
			err, ok := <-errorChan
			if !ok {
				break
			}

			failures++
			log.Printf("err: %s", err)
		}
	}()

	for _, key := range keys {
		sort.Strings(groups[key])

		pool.AddTask(func(ctx context.Context) error {
			if err := convertTextureGroup(groups[key], missing[key+".a"]); err != nil {
				return fmt.Errorf("Texture %s: %w", key, err)
			}

			return nil
		})
	}

	pool.Wait()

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
			hashRegistry.Remove(name)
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

	hashRegistry.Remove(name)
	hashRegistry.Add(name, hasher.Sum(nil))

	return nil
}

func beginTextureConversion() (func(), error) {
	if runtime.GOOS != "windows" {
		return func() {}, nil
	}

	runtime.LockOSThread()
	err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)
	if err != nil {
		if status, ok := err.(*ole.OleError); !ok || status.Code() != 1 {
			runtime.UnlockOSThread()
			return nil, err
		}
	}

	return func() {
		ole.CoUninitialize()
		runtime.UnlockOSThread()
	}, nil
}
