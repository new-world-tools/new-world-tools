"""Read New World's linear CryEngine DDS streams."""

from dataclasses import dataclass
from pathlib import Path
import struct


HEADER_SIZE = 148
SPLIT_FLAG = 0x200000
BLOCK_BYTES = {
    71: 8, 72: 8, 74: 16, 75: 16, 77: 16, 78: 16,
    80: 8, 81: 8, 83: 16, 84: 16, 95: 16, 96: 16, 98: 16, 99: 16,
}
PIXEL_BYTES = {28: 4, 29: 4, 41: 4, 65: 1}
SRGB_FORMATS = {29, 72, 75, 78, 99}
HDR_FORMATS = {95, 96}
RETAINED_FORMATS = HDR_FORMATS | {41}


def uint(data, offset):
    return struct.unpack_from('<I', data, offset)[0]


@dataclass
class Texture:
    path: Path
    header: bytes
    width: int
    height: int
    format: int
    faces: int
    sizes: list
    streamed: int
    top_level_part: Path | None = None
    missing_mips: tuple = ()

    @classmethod
    def read(cls, path):
        with path.open('rb') as stream:
            header = stream.read(HEADER_SIZE)
        if (len(header) != HEADER_SIZE or header[:4] != b'DDS '
                or uint(header, 4) != 124 or header[84:88] != b'DX10'):
            raise ValueError('Only complete DX10 DDS headers are supported')
        width, height = uint(header, 16), uint(header, 12)
        mips = max(1, uint(header, 28))
        fmt = uint(header, 128)
        if fmt not in BLOCK_BYTES and fmt not in PIXEL_BYTES:
            raise ValueError(f'Unsupported DXGI format {fmt}')
        if not (0 < width <= 16384 and 0 < height <= 16384 and mips <= 15):
            raise ValueError('Unsupported dimensions or mip count')
        if uint(header, 132) != 3 or uint(header, 24) > 1:
            raise ValueError('Only 2D textures and cubemaps are supported')
        cry = uint(header, 124) == 0x43525946
        flags = uint(header, 36) if cry else 0
        if flags & 0x80000:
            raise ValueError('Tiled textures require an untile implementation')
        faces = 6 if uint(header, 136) & 4 else 1
        array = uint(header, 140)
        if array != 1 and not (cry and faces == 6 and array == 6):
            raise ValueError(f'Unsupported texture array size {array}')
        if faces == 6 and (width != height or uint(header, 112) & 0xFE00 != 0xFE00):
            raise ValueError('Incomplete or nonsquare cubemap')
        persistent = min(mips, max(3, header[116]))
        streamed = mips - persistent if flags & SPLIT_FLAG else 0
        sizes = []
        for mip in range(mips):
            mip_width, mip_height = max(1, width >> mip), max(1, height >> mip)
            if fmt in PIXEL_BYTES:
                sizes.append(mip_width * mip_height * PIXEL_BYTES[fmt])
            else:
                blocks = ((mip_width + 3) // 4) * ((mip_height + 3) // 4)
                sizes.append(blocks * BLOCK_BYTES[fmt])
        texture = cls(path, header, width, height, fmt, faces, sizes, streamed)
        texture.detect_parent_numbered_alpha()
        return texture

    def detect_parent_numbered_alpha(self):
        """Recognize shipped A8 streams numbered against a BC4 parent's mips."""
        if (self.format != 65 or self.faces != 1 or self.streamed < 3
                or self.streamed != len(self.sizes) - 3
                or not self.path.name.lower().endswith('.dds.a')):
            return
        longer, shorter = max(self.width, self.height), min(self.width, self.height)
        if (longer & (longer - 1) or shorter & (shorter - 1)
                or longer // shorter not in (1, 2, 4)
                or len(self.sizes) != longer.bit_length()):
            return
        gap = 2 + longer.bit_length() - shorter.bit_length()
        parent_path = self.path.with_name(self.path.name[:-2])
        try:
            parent = Texture.read(parent_path)
        except (OSError, ValueError):
            return
        if (parent.format != 80 or parent.faces != 1
                or (parent.width, parent.height) != (self.width, self.height)
                or len(parent.sizes) != shorter.bit_length() - 2
                or parent.streamed != len(parent.sizes) - 3
                or len(parent.sizes) + gap != len(self.sizes)
                or parent.streamed + gap != self.streamed
                or not uint(parent.header, 36) & 0x400):
            return
        # A normal alpha chain must use its own numbering. Only accept this
        # alternate layout when all higher-numbered parts are absent and
        # every existing part exactly matches its parent-numbered resolution.
        if any(self.part(n).exists() for n in range(parent.streamed + 1, self.streamed + 1)):
            return
        try:
            for mip in range(parent.streamed):
                if self.part(parent.streamed - mip).stat().st_size != self.sizes[mip]:
                    return
        except OSError:
            return
        # Recover the original top level only; never invent or concatenate
        # across the omitted alpha mips between streamed and persistent data.
        self.top_level_part = self.part(parent.streamed)
        self.missing_mips = tuple(
            f'{max(1, self.width >> mip)}x{max(1, self.height >> mip)}'
            for mip in range(parent.streamed, self.streamed)
        )

    def part(self, number):
        if self.path.name.lower().endswith('.dds.a'):
            return self.path.with_name(self.path.name[:-2] + f'.{number}a')
        return self.path.with_name(self.path.name + f'.{number}')

    def footprint(self, keep_dds):
        """Conservative staging/output allowance, including PNG encoding overhead."""
        compressed = HEADER_SIZE + self.faces * sum(self.sizes)
        png = self.faces * (self.width * self.height * 5 + self.height + 1048576)
        retained = compressed if keep_dds or self.format in RETAINED_FORMATS else 0
        return compressed * 2 + png + retained

    def normalized_header(self, single_face=False, for_png=False):
        header = bytearray(self.header)
        # Remove engine metadata from the standard DDS derivative only.
        header[32:76] = bytes(44)
        header[116:128] = bytes(12)
        struct.pack_into('<I', header, 140, 1)
        struct.pack_into('<I', header, 28, len(self.sizes))
        if self.top_level_part is not None:
            struct.pack_into('<I', header, 28, 1)
            struct.pack_into('<I', header, 8, uint(header, 8) & ~0x20000)
            struct.pack_into('<I', header, 108, 0x1000)
        if self.format in PIXEL_BYTES:
            struct.pack_into('<I', header, 8, (uint(header, 8) | 8) & ~0x80000)
            struct.pack_into('<I', header, 20, self.width * PIXEL_BYTES[self.format])
        if for_png and self.format == 65:
            # A8 and R8 have identical byte layout. Preview the alpha as grayscale
            # without changing its values or the retained/source DDS format.
            struct.pack_into('<I', header, 128, 61)
        if single_face:
            struct.pack_into('<I', header, 112, 0)
            struct.pack_into('<I', header, 136, 0)
        return bytes(header)

    def assemble(self):
        persistent_size = sum(self.sizes[self.streamed:])
        expected = HEADER_SIZE + persistent_size * self.faces
        if self.path.stat().st_size != expected:
            raise ValueError(f'Base size mismatch: expected {expected} bytes')
        if self.top_level_part is not None:
            data = self.top_level_part.read_bytes()
            if len(data) != self.sizes[0]:
                raise ValueError('Parent-numbered alpha top-level size changed')
            return [data]
        raw = self.path.read_bytes()[HEADER_SIZE:]
        face_data = [bytearray() for _ in range(self.faces)]
        for mip, size in enumerate(self.sizes[:self.streamed]):
            part = self.part(self.streamed - mip)
            if part.stat().st_size != size * self.faces:
                raise ValueError(f'Part size mismatch: {part.name}')
            data = part.read_bytes()
            for face in range(self.faces):
                face_data[face].extend(data[face * size:(face + 1) * size])
        for face in range(self.faces):
            face_data[face].extend(raw[face * persistent_size:(face + 1) * persistent_size])
        return face_data

    def write(self, destination, face_data, single_face=False, for_png=False):
        with destination.open('xb') as stream:
            stream.write(self.normalized_header(single_face, for_png))
            for data in face_data:
                stream.write(data)
