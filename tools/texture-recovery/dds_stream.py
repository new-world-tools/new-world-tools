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
        return texture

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
