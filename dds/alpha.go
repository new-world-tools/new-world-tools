package dds

import (
	"fmt"
	"math/bits"
	"os"
	"strings"
)

// Some shipped A8 streams use their BC4 parent's shorter mip numbering. Only
// accept the observed layout when every available part has its exact size.
func (t *texture) detectParentNumberedAlpha() {
	if t.format != 65 || t.faces != 1 || t.streamed < 3 ||
		t.streamed != len(t.sizes)-3 || !strings.HasSuffix(strings.ToLower(t.path), ".dds.a") {
		return
	}
	longer, shorter := max(t.width, t.height), min(t.width, t.height)
	if longer&(longer-1) != 0 || shorter&(shorter-1) != 0 ||
		(longer/shorter != 1 && longer/shorter != 2 && longer/shorter != 4) ||
		len(t.sizes) != bits.Len32(longer) {
		return
	}
	gap := 2 + bits.Len32(longer) - bits.Len32(shorter)
	parent, err := readTexture(t.path[:len(t.path)-2])
	if err != nil {
		return
	}
	if parent.format != 80 || parent.faces != 1 || parent.streamed < 1 ||
		parent.width != t.width || parent.height != t.height ||
		len(parent.sizes) != bits.Len32(shorter)-2 ||
		parent.streamed != len(parent.sizes)-3 ||
		len(parent.sizes)+gap != len(t.sizes) || parent.streamed+gap != t.streamed ||
		parent.get(36)&0x400 == 0 {
		return
	}
	for n := parent.streamed + 1; n <= t.streamed; n++ {
		if _, err := os.Lstat(t.part(n)); !os.IsNotExist(err) {
			return
		}
	}
	for mip := 0; mip < parent.streamed; mip++ {
		if err := exactSize(t.part(parent.streamed-mip), t.sizes[mip]); err != nil {
			return
		}
	}
	t.topLevelPart = t.part(parent.streamed)
	t.alphaParts = parent.streamed
	for mip := parent.streamed; mip < t.streamed; mip++ {
		t.missingMips = append(t.missingMips, fmt.Sprintf("%dx%d", max(uint32(1), t.width>>mip), max(uint32(1), t.height>>mip)))
	}
}
