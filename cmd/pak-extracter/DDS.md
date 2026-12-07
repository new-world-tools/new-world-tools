# DDS conversion

Use the existing `pak-extracter -convert-dds-to png` or `-convert-dds-to jpg`
option. No additional program or dependency is required beyond go-texconv,
which the extractor already uses. PNG is recommended for masks and data maps;
JPEG is lossy and cannot preserve transparency.

Conversion waits until every extraction task finishes, so streamed mip files
can come from later entries or PAKs. With conversion enabled, filters select texture
families. Selecting any `.dds`, `.dds.a` or numbered part automatically includes
its same-path parent, attached alpha and numbered parts across the input PAKs.
Companion files are included even when the original filter matches only headers.
Unrelated textures remain filtered out; raw extraction keeps its existing filters. An extraction error skips the
conversion pass and makes the command exit nonzero. Missing selected headers,
unsupported layouts and conversion failures are reported and also exit nonzero.

Linear DX10 BC1 through BC7, RGBA8 UNORM/sRGB, A8 and R32_FLOAT 2D textures and single cubemaps are
supported. CryEngine split flags and persistent mip counts determine the tail
in the base file. Numbered streams are read in reverse order and their exact
sizes are checked before assembly. Tiled, volume and other texture arrays
are rejected. Incomplete or nonsquare cubes are also rejected. Unstreamed legacy 2D DDS files keep the existing texconv path.

- `texture.dds` produces `texture.png` (or `.jpg`).
- A cubemap produces six `texture.dds.face-px.png`, `-nx`, `-py`, `-ny`,
  `-pz`, `-nz` images (or JPEGs). Every face retains its stored orientation.
- `texture.dds.a` produces `texture.dds.a.png`, keeping alpha/data separate.
- A8 bytes are previewed as grayscale without changing their values in PNG.
- sRGB formats remain sRGB; other formats use linear UNORM previews.
- BC4/BC5 signed values follow DirectXTex's signed-to-unsigned mapping. Stored
  normal channels are exported without reconstructing a missing Z channel or
  applying the game's material shader.
- BC6H HDR and R32_FLOAT sources additionally retain their assembled original
  precision and mip chain as `texture.dds.assembled.dds`. Only HDR previews are
  tone-mapped; R32_FLOAT previews are clamped to the unit range.

Conversion is serialized. Windows texconv calls stay on one OS thread with
COM initialized for the whole conversion pass. This avoids concurrent native
calls and per-image teardown of WIC's cached factory. Native process faults are
not isolated; rerun extraction after addressing such a fault.

Each texture is staged beside its source, then its derivatives replace existing
output files. A conversion failure keeps its source files. A publication error
can leave some new derivatives, but retains all sources for the group. Parent
and attached-alpha sources are removed only after both selected conversions
and output hashes succeed. An existing unselected alpha or orphan alpha parts keep the parent
sources. Only source files extracted in the current pass are removed. Optional
SHA-1 manifests include generated derivatives and retain entries for sources
that could not be removed.

Assembly streams data to temporary files rather than buffering entire textures
in memory. Allow space for the extracted inputs, derivatives and one staged
texture. Normal failures remove staging directories; an abruptly terminated
process can leave `.dds-convert-*` directories. Remove those only after the
extractor has exited.

The layout follows the CryEngine fields and stream ordering used by Lumberyard:
[DDSImage.cpp](https://github.com/aws/lumberyard/blob/master/dev/Code/CryEngine/RenderDll/Common/Textures/Image/DDSImage.cpp)
and [ImageExtensionHelper.h](https://github.com/aws/lumberyard/blob/master/dev/Code/CryEngine/CryCommon/ImageExtensionHelper.h).
Misplaced streams are not matched by basename or guessed; correct their source
layout or extract the missing files before retrying.

## CryEngine cubemaps

CryEngine-marked single cubes can declare `arraySize=6` even though their
payload contains only six faces. Standard DX10 DDS uses the number of cubes,
so the assembled derivative normalizes this field to one. Each numbered mip
part contains its six faces; the persistent base stores each face's mip tail.
Assembly writes the full mip chain for each face in standard DDS order. HDR
and depth cubes retain their complete original-precision DDS as well as all
six previews. Other arrays are never treated as single cubes.

See Microsoft's [DX10 header specification](https://learn.microsoft.com/en-us/windows/win32/direct3ddds/dds-header-dxt10).

## Parent-numbered attached alpha

Some shipped A8 `.dds.a` headers declare a full mip chain but use a shorter
BC4 parent's part numbering. For power-of-two 1:1, 2:1 and 4:1 layouts, recovery
requires the matching parent dimensions, mip counts, attached-alpha flag,
absent higher-numbered parts and exact sizes for every supplied alpha part.

Only the original full-resolution alpha is recovered in this case. Missing
intermediate mip levels are never synthesized or concatenated across. The
extractor logs the source part, the one-mip result and every omitted dimension.
The original alpha base and its supplied parts are cleaned up only after the
parent/alpha group succeeds. Missing parents and inconsistent layouts remain
errors with their sources preserved. These checks do not guess relationships
between similarly named files in other directories.
