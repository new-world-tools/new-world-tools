package dds

import "path/filepath"

// Face order is the standard DDS +X, -X, +Y, -Y, +Z, -Z order. No image
// rotations are applied; consumers choose their rendering coordinate system.
func (t *texture) cubePreviews(stage, source, format string, converter ImageConverter) ([]string, []string, error) {
	var images, targets []string
	for face, name := range []string{"px", "nx", "py", "ny", "pz", "nz"} {
		single := filepath.Join(stage, "face-"+name+".dds")
		if err := t.write(single, face, true); err != nil {
			return nil, nil, err
		}
		image, err := preview(single, format, t, converter)
		if err != nil {
			return nil, nil, err
		}
		images = append(images, image)
		targets = append(targets, source+".face-"+name+"."+format)
	}
	return images, targets, nil
}
