package dds

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ImageConverter invokes the caller's existing texconv backend.
type ImageConverter func(args []string) (int, error)

// Result identifies published derivatives and source files eligible for cleanup.
// The caller must wait for attached-alpha conversion before deleting a parent DDS.
type Result struct {
	Notice  string
	Outputs []string
	Sources []string
}

// Convert stages a complete texture before replacing any derivative. It never
// removes input files. A non-nil result on error lists already published outputs.
// Calls must be serialized with COM alive on Windows.
func Convert(source, format string, converter ImageConverter) (*Result, error) {
	if converter == nil {
		return nil, fmt.Errorf("image converter is required")
	}

	if format != "png" && format != "jpg" {
		return nil, fmt.Errorf("unsupported output format %q", format)
	}

	t, err := readTexture(source)
	legacy := errors.Is(err, errLegacy)
	if err != nil && !legacy {
		return nil, err
	}
	if !legacy {
		if err := t.validate(); err != nil {
			return nil, err
		}
	}
	stage, err := os.MkdirTemp(filepath.Dir(source), ".dds-convert-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	stem := filepath.Base(source)
	if strings.EqualFold(filepath.Ext(source), ".dds") {
		stem = stem[:len(stem)-4]
	}
	full := filepath.Join(stage, "input.dds")
	result := &Result{Sources: []string{source}}
	var staged []string
	if legacy {
		if err := copyFile(full, source); err != nil {
			return nil, err
		}
	} else {
		result.Sources = t.sources()
		if t.topLevelPart != "" {
			result.Notice = fmt.Sprintf("Recovered original full-resolution A8 from %s; only one mip emitted; missing %s source mips were not fabricated",
				filepath.Base(t.topLevelPart), strings.Join(t.missingMips, ", "))
		}
		if t.retain() || t.faces == 1 {
			if err := t.write(full, -1, !t.retain()); err != nil {
				return nil, err
			}
		}
		if t.retain() {
			staged = append(staged, full)
			result.Outputs = append(result.Outputs, source+".assembled.dds")
		}
	}
	if !legacy && t.faces == 6 {
		images, targets, err := t.cubePreviews(stage, source, format, converter)
		if err != nil {
			return nil, err
		}
		staged = append(staged, images...)
		result.Outputs = append(result.Outputs, targets...)
	} else {
		output, err := preview(full, format, t, converter)
		if err != nil {
			return nil, err
		}
		staged = append(staged, output)
		result.Outputs = append(result.Outputs, filepath.Join(filepath.Dir(source), stem+"."+format))
	}
	for i, path := range staged {
		if err := os.Rename(path, result.Outputs[i]); err != nil {
			result.Outputs = result.Outputs[:i]
			return result, err
		}
	}
	return result, nil
}

// DXGI_FORMAT_BC3_UNORM_SRGB      56468
// DXGI_FORMAT_BC1_UNORM_SRGB      22056
// DXGI_FORMAT_BC4_UNORM           13317
// DXGI_FORMAT_BC5_SNORM           10402
// DXGI_FORMAT_BC2_UNORM           5734
// DXGI_FORMAT_BC7_UNORM           505
// DXGI_FORMAT_BC7_UNORM_SRGB      339
// DXGI_FORMAT_R8G8B8A8_UNORM      132
// DXGI_FORMAT_BC6H_UF16           122
// DXGI_FORMAT_A8_UNORM            94
// DXGI_FORMAT_R8G8B8A8_UNORM_SRGB 87
// legacy                          54
// DXGI_FORMAT_BC1_UNORM           5
// DXGI_FORMAT_R32_FLOAT           2
// DXGI_FORMAT_BC3_UNORM           1
func preview(path, format string, t *texture, converter ImageConverter) (string, error) {
	target := "R8G8B8A8_UNORM_SRGB"
	if t != nil {
		switch DXGI_FORMAT(t.format) {
		case DXGI_FORMAT_R8G8B8A8_UNORM:
			target = "R8G8B8A8_UNORM"
			// for some reason, images from this directory are converted with darker colors
			if strings.Contains(filepath.ToSlash(path), "lyshineui/images/") {
				target = "R8G8B8A8_UNORM_SRGB"
			}
			
		case
			DXGI_FORMAT_BC2_UNORM,
			DXGI_FORMAT_BC7_UNORM,
			DXGI_FORMAT_BC1_UNORM,
			DXGI_FORMAT_BC3_UNORM:
			target = "R8G8B8A8_UNORM"

		case
			DXGI_FORMAT_BC3_UNORM_SRGB,
			DXGI_FORMAT_BC1_UNORM_SRGB,
			DXGI_FORMAT_BC7_UNORM_SRGB,
			DXGI_FORMAT_R8G8B8A8_UNORM_SRGB:
			target = "R8G8B8A8_UNORM_SRGB"

		case DXGI_FORMAT_BC4_UNORM:
			target = "R8_UNORM"

		case DXGI_FORMAT_BC5_SNORM:
			// target = "R8G8_SNORM"
			target = "R8G8B8A8_UNORM"

		case DXGI_FORMAT_BC6H_UF16:
			target = "R16G16B16A16_FLOAT"

		case DXGI_FORMAT_A8_UNORM:
			target = "A8_UNORM"

		case DXGI_FORMAT_R32_FLOAT:
			target = "R32_FLOAT"
		}
	}

	input := path
	if runtime.GOOS == "linux" { // The existing wrapper does not accept absolute Linux paths.
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		input, err = filepath.Rel(cwd, path)
		if err != nil {
			return "", err
		}
	}
	args := []string{"-ft", format, "-f", target, "-m", "1", "-sepalpha", "-y", "-o", filepath.Dir(input)}
	if t != nil && (t.format == 95 || t.format == 96) {
		args = append(args, "-tonemap")
	}
	args = append(args, input)
	code, err := converter(args)
	if err != nil || code != 0 {
		return "", fmt.Errorf("texconv returned %d: %v", code, err)
	}
	output := strings.TrimSuffix(path, filepath.Ext(path)) + "." + format
	info, err := os.Stat(output)
	if err != nil {
		return "", err
	}
	if info.Size() == 0 {
		return "", fmt.Errorf("texconv produced an empty image")
	}
	return output, nil
}

func copyFile(destination, source string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}
