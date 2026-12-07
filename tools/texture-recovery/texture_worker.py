"""One persistent process owns one native converter and stages each texture."""

from multiprocessing.util import Finalize
from pathlib import Path
import tempfile

from dds_stream import RETAINED_FORMATS
from texconv_adapter import ConverterFault, Texconv


FACE_NAMES = ('px', 'nx', 'py', 'ny', 'pz', 'nz')
_converter = None
_fatal_error = None


def initialize_converter(dll):
    global _converter
    _converter = Texconv(dll)
    # Multiprocessing finalizers also run when ordinary atexit handlers do not.
    Finalize(_converter, _converter.close, exitpriority=10)


def process_texture(texture, relative, output, keep_dds):
    global _fatal_error
    record = {'source': str(relative)}
    if _fatal_error is not None:
        return dict(record, status='fatal_converter', error=_fatal_error)
    try:
        outputs = recover(texture, relative, output, _converter, keep_dds)
        record.update(status='completed', outputs=outputs, width=texture.width,
                      height=texture.height, dxgi_format=texture.format,
                      faces=texture.faces, streamed_mips=texture.streamed)
        if texture.top_level_part is not None:
            record.update(assembled_mip_levels=1, top_level_part=texture.top_level_part.name,
                          missing_mip_dimensions=texture.missing_mips,
                          recovery_note='Full-resolution A8 recovered from parent-numbered stream; '
                                        f'missing {", ".join(texture.missing_mips)} source mips '
                                        'were not fabricated')
    except ConverterFault as error:
        _fatal_error = str(error)
        record.update(status='fatal_converter', error=_fatal_error)
    except (OSError, ValueError, RuntimeError) as error:
        record.update(status='failed', error=str(error))
    return record


def recover(texture, relative, output, converter, keep_dds):
    destination_dir = output / relative.parent
    destination_dir.mkdir(parents=True, exist_ok=True)
    alpha = relative.name.lower().endswith('.dds.a')
    stem = relative.name if alpha else relative.stem
    retain = keep_dds or texture.format in RETAINED_FORMATS
    output_names = ([stem + '.dds'] if retain else [])
    if texture.faces == 6:
        output_names.extend(stem + '.dds.face-' + face + '.png' for face in FACE_NAMES)
    else:
        output_names.append(stem + '.png')
    targets = [destination_dir / name for name in output_names]
    if any(path.exists() for path in targets):
        raise FileExistsError('Output exists without a completed journal entry; use a fresh output directory')
    face_data = texture.assemble()
    with tempfile.TemporaryDirectory(prefix='.texture-recovery-', dir=output) as temp:
        staging = Path(temp)
        full = staging / (stem + '.dds')
        staged = []
        if retain or texture.faces == 1:
            texture.write(full, face_data)
        if retain:
            staged.append(full)
        if texture.faces == 1:
            preview = full
            if texture.format == 65:
                preview_dir = staging / 'preview'
                preview_dir.mkdir()
                preview = preview_dir / full.name
                texture.write(preview, face_data, for_png=True)
            staged.append(converter.png(preview, texture.format))
        else:
            for index, face in enumerate(FACE_NAMES):
                single = staging / (stem + '.dds.face-' + face + '.dds')
                texture.write(single, [face_data[index]], single_face=True, for_png=True)
                staged.append(converter.png(single, texture.format))
        published = []
        try:
            for source, target in zip(staged, targets, strict=True):
                # Windows rename refuses an existing destination.
                source.rename(target)
                published.append(target)
        except Exception:
            for path in published:
                path.unlink()
            raise
    return [str(path.relative_to(output)) for path in targets]
