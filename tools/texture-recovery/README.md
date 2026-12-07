# Streamed texture recovery for Windows

This optional utility reconstructs extracted DX10 DDS mip streams before PNG
conversion. It is separate from the Go commands and does not change their
dependencies or release binaries.

## Requirements and usage

Use 64-bit Windows, Python 3.10 or later, and the `texconv.dll` installed by
`pak-extracter` through go-texconv v0.0.2. Run under the same Windows account,
or provide the DLL explicitly with `--dll`. No Python packages are required.

Wait for extraction to finish before starting recovery. Keep the input tree
unchanged throughout a recovery run and any resumes of it.

```powershell
python .\tools\texture-recovery\recover.py `
    --input .\extract `
    --output .\recovered-textures `
    --workers 3 `
    --free-space-gib 30
```

An output directory beneath `input/_conversion` is also supported and excluded
from input discovery. Other nested output directories, an output equal to the
input, and an output containing the input are rejected.

Source files are never modified or removed. Output paths mirror the input:
`texture.dds` becomes `texture.png`; attached `texture.dds.a` becomes
`texture.dds.a.png`. Add `--keep-dds` to retain normalized DDS derivatives too.
BC6H HDR and R32_FLOAT depth derivatives retain their original precision in DDS
regardless of that flag. HDR PNGs are tone-mapped previews. Float-depth previews
are clamped without HDR tone mapping. A8 previews are grayscale masks.

Source sRGB formats remain sRGB. Other PNG outputs use linear UNORM. DirectXTex
converts signed normalized channels with `value * 0.5 + 0.5`, preserving their
negative range with ordinary 8-bit quantization. Normal PNGs expose stored
channels; the tool does not reconstruct Z, merge attached alpha, or reproduce
the game's material/shader processing.

## Supported layout

The base DDS contains persistent low-resolution mip levels. Numbered streams
contain the higher-resolution levels in reverse order: the largest part number
is the full-resolution image. Attached alpha has its own `.dds.a` header and
`.dds.1a`, `.dds.2a`, etc. Every payload size must match its declared layout.

Supported DX10 formats are BC1 through BC7, RGBA8 UNORM/sRGB, A8 UNORM and
R32_FLOAT, for linear 2D textures. Typeless, tiled, volume, texture-array and
unknown formats are rejected. Missing headers or parts are reported without
fabricating a DDS header from PNG dimensions or unrelated files.

For example, `lyshineui/genericui/images/circle.dds` declares 128 x 128 BC3 and
six mip levels but contains only 484 bytes. Its `.1`, `.2`, and `.3` files add
1,024, 4,096, and 16,384 bytes, accounting for the complete declared mip chain.
Passing only the base to texconv produces an end-of-file conversion failure.

The assembly follows Lumberyard's
[DDS loader](https://github.com/aws/lumberyard/blob/master/dev/Code/CryEngine/RenderDll/Common/Textures/Image/DDSImage.cpp)
and [header definitions](https://github.com/aws/lumberyard/blob/master/dev/Code/CryEngine/CryCommon/ImageExtensionHelper.h).
The native adapter uses the
[go-texconv v0.0.2 ABI](https://github.com/zelenin/go-texconv/tree/v0.0.2).

## Progress, resource limits and resuming

`recovery.jsonl` records each completed source and its outputs, dimensions and
format, plus failures. A repeat run skips completed entries whose outputs still
exist. Unjournaled existing output is never overwritten. Changed source data
requires a new output directory.

Each of the 1-8 persistent worker processes owns its COM initialization and DLL
instance. COM remains initialized between calls because DirectXTex caches its
WIC factory. Native faults stop further batches; a faulted worker does not make
another DLL call. Only the parent process writes the journal.

Before a batch, the utility reserves the combined worst-case temporary DDS,
retained DDS and PNG footprint above the free-space floor. External writers can
still consume disk space; ordinary I/O failures remain explicit errors. A new
batch starts only after all current results are journaled.

Create `.stop-recovery` in the output directory to finish the current batch and
stop. Remove it before resuming. An exclusive `.recovery.lock` prevents another
writer from using that output. After an abrupt termination, confirm the prior
processes have ended before removing a stale lock and `.texture-recovery-*`
staging directories. Handled failures and normal completion remove staging.

Exit codes: 0 means no failed sources in this pass; 1 means per-source failures;
2 means the disk floor prevented further work; 3 means a native/worker failure;
4 means a requested stop. Earlier failures remain in the append-only journal,
so use the latest record for each source when reviewing resumed work.

## Production evidence and limits

The original combined implementation recovered 53,535 ordinary 2D sources in
the 2026-12-07 New World extraction, in addition to the separate cubemap and
malformed-alpha extensions. The utility was separated into these focused
changes after that run. This source subset compiles but has not been rerun
against the client. No automated or manual tests were run for submission.

Two blunderbuss textures needed a manual source-layout repair: their headers
were under `blunderbussvt3/texture`, while their uniquely matching numbered
streams were under `blunderbussvt5/texture` in the same PAK. Exact names and all
twelve part lengths established the correspondence before relocation. This
utility deliberately does not guess alternate directories by basename.

## CryEngine cubemaps

Single cubemaps are supported in addition to 2D textures. CryEngine-marked
headers that encode one six-face cube with DX10 `arraySize=6` are normalized to
one cube in derivatives. A genuine six-cube array without that engine marker
is not collapsed. All six face bits and square dimensions are required.

The [DX10 DDS specification](https://learn.microsoft.com/en-us/windows/win32/direct3ddds/dds-header-dxt10)
defines cube array size as the number of cubes. For example,
`environmentprobe_thinpine_b_cm_diff.dds` contains one 32 x 32 BC6H cube in 6,292
bytes, but its source header declares six. Standard readers then expect 36 faces.

Numbered mip streams are interleaved by face; the recovered standard DDS is
written face-major, with each face's full mip chain contiguous. PNG previews
are named `texture.dds.face-px.png`, `-nx`, `-py`, `-ny`, `-pz`, and `-nz`.
Full-precision HDR and depth DDS data is retained. Depth PNG faces are clamped
previews; HDR faces are tone-mapped.

The production journal records 119 completed cubemap sources: 117 BC6H HDR and
two R32_FLOAT depth cubes. No new conversion or visual inspection was performed
when packaging this extension for submission.

## Parent-numbered A8 alpha streams

Some shipped alpha headers declare mip levels that the PAK does not supply.
Their numbered files follow the shorter BC4 parent chain instead. A narrowly
guarded fallback preserves the original full-resolution pixels from these files
without inventing the missing mip levels.

Recognition requires power-of-two 1:1, 2:1, or 4:1 dimensions, a matching BC4
parent, the exact corresponding difference in mip counts, three persistent
levels, absent higher-numbered alpha parts, and the expected byte length of
every supplied part. Other mismatches remain failures.

The journal explicitly records `assembled_mip_levels: 1`, `top_level_part`,
`missing_mip_dimensions`, and `recovery_note`. If retained, the normalized DDS
also contains only that original top level. PNG pixels come directly from the
full-resolution A8 stream; missing lower-resolution levels are not fabricated.

The 2026-12-07 source inventory identified 85 affected textures among 94 A8
sources: 71 square, ten 2:1, and four 4:1. Square examples omit 16 x 16 and
8 x 8 alpha levels; rectangular examples have the corresponding three or four
missing levels. Examples include `impact_environment_01_height.dds.a`,
`jav_char_crackedrock_height.dds.a`, and
`jav_struc_ruins_destruction_decal_d_height.dds.a`.

PAK directory metadata matched the extracted names and sizes. The production
retry recovered all 85 full-resolution images with explicit missing-mip records.
With the ordinary 2D and cubemap support, the combined production total was
53,739 recovered DDS sources. No new conversion runs or tests were performed
when preparing this extension for submission.
