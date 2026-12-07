"""Use the same installed libtexconv ABI as go-texconv v0.0.2."""

import atexit
import ctypes
from pathlib import Path
import tempfile

from dds_stream import HDR_FORMATS, SRGB_FORMATS


class ConverterFault(Exception):
    """A native converter fault makes further calls in this process unsafe."""


class Texconv:
    def __init__(self, path=None):
        path = Path(path) if path else Path(tempfile.gettempdir()) / 'go-texconv/texconv.dll'
        if not path.is_file():
            raise FileNotFoundError(f'texconv.dll not found: {path}; use --dll')
        self.library = ctypes.CDLL(str(path.resolve()))
        self.convert = self.library.texconv
        self.convert.argtypes = [
            ctypes.c_int, ctypes.POINTER(ctypes.c_wchar_p),
            ctypes.c_bool, ctypes.c_bool, ctypes.c_bool,
            ctypes.POINTER(ctypes.c_wchar), ctypes.c_int,
        ]
        self.convert.restype = ctypes.c_int
        # Keep COM alive across calls, as go-texconv's Windows loader does.
        # Per-call teardown can invalidate DirectXTex's cached WIC factory.
        self.ole32 = ctypes.WinDLL('ole32')
        self.ole32.CoInitializeEx.argtypes = [ctypes.c_void_p, ctypes.c_ulong]
        self.ole32.CoInitializeEx.restype = ctypes.c_long
        self.ole32.CoUninitialize.argtypes = []
        self.ole32.CoUninitialize.restype = None
        result = self.ole32.CoInitializeEx(None, 0)
        if result not in (0, 1):
            raise RuntimeError(f'COM initialization failed: HRESULT 0x{result & 0xFFFFFFFF:08X}')
        self.com_initialized = True
        atexit.register(self.close)

    def close(self):
        if self.com_initialized:
            self.ole32.CoUninitialize()
            self.com_initialized = False

    def png(self, source, fmt):
        target_format = 'R8G8B8A8_UNORM'
        if fmt == 65:
            target_format = 'R8_UNORM'
        elif fmt in SRGB_FORMATS or fmt in HDR_FORMATS:
            target_format += '_SRGB'
        args = ['-ft', 'png', '-f', target_format, '-m', '1',
                '-sepalpha', '-o', str(source.parent)]
        if fmt in HDR_FORMATS:
            args.append('-tonemap')
        args.append(str(source))
        argv = (ctypes.c_wchar_p * len(args))(*args)
        error = ctypes.create_unicode_buffer(2048)
        try:
            result = self.convert(len(args), argv, False, False, True,
                                  error, len(error))
        except OSError as fault:
            raise ConverterFault(f'Native texconv fault; restart required: {fault}') from fault
        if result != 0:
            raise RuntimeError(f'texconv returned {result}: {error.value.strip()}')
        destination = source.with_suffix('.png')
        if not destination.is_file() or destination.stat().st_size == 0:
            raise RuntimeError('texconv did not produce its requested PNG')
        return destination
