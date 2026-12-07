package main

import (
	"runtime"

	"github.com/go-ole/go-ole"
)

func beginTextureConversion() (func(), error) {
	// Keep WIC's cached factory and every texconv call on one initialized thread.
	runtime.LockOSThread()
	err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)
	if err != nil {
		if status, ok := err.(*ole.OleError); !ok || status.Code() != 1 {
			runtime.UnlockOSThread()
			return nil, err
		}
	}
	return func() {
		ole.CoUninitialize()
		runtime.UnlockOSThread()
	}, nil
}
