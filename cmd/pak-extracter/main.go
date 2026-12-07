package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/new-world-tools/new-world-tools/hash"
	"github.com/new-world-tools/new-world-tools/pak"
	"github.com/new-world-tools/new-world-tools/profiler"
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
			textureErrors = convertTextures()
		} else {
			log.Printf("Skipping DDS conversion because extraction failed")
		}
	}

	if hashSumFile != "" {
		log.Printf("Writing %s", hashSumFile)

		hashes := hashRegistry.Hashes()
		sort.Slice(hashes, func(i, j int) bool {
			return hashes[i].FileName < hashes[j].FileName
		})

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
