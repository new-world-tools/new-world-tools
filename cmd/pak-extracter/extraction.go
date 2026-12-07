package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/new-world-tools/new-world-tools/pak"
	"github.com/new-world-tools/new-world-tools/reader"
	"github.com/new-world-tools/new-world-tools/reader/azcs"
	"github.com/xypwn/filediver/wwise"
)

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
