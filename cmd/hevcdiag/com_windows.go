//go:build windows

package main

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	mfplat = windows.NewLazySystemDLL("mfplat.dll")
	ole32  = windows.NewLazySystemDLL("ole32.dll")

	coInit     = ole32.NewProc("CoInitializeEx")
	coUninit   = ole32.NewProc("CoUninitialize")
	coCreate   = ole32.NewProc("CoCreateInstance")
	mfStartup  = mfplat.NewProc("MFStartup")
	mfShutdown = mfplat.NewProc("MFShutdown")
	mfAttrs    = mfplat.NewProc("MFCreateAttributes")
	mfType     = mfplat.NewProc("MFCreateMediaType")

	majorType = guid("{48eba18e-f8c9-4687-bf11-0a74c9f96a8f}") // MF_MT_MAJOR_TYPE
	subtype   = guid("{f7e34c9a-42e8-4714-b74b-cb29d72c35e5}") // MF_MT_SUBTYPE
	videoType = guid("{73646976-0000-0010-8000-00aa00389b71}") // MFMediaType_Video
	frameSize = guid("{1652c33d-d6b2-4012-b834-72030849a37d}") // MF_MT_FRAME_SIZE
)

type hresult uint32

func (hr hresult) failed() bool   { return int32(hr) < 0 }
func (hr hresult) String() string { return fmt.Sprintf("0x%08x", uint32(hr)) }

func guid(s string) windows.GUID {
	g, err := windows.GUIDFromString(s)
	if err != nil {
		panic(err)
	}
	return g
}

// cptr reinterprets the address of memory owned by native code.
func cptr(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

//go:uintptrescapes
func callRaw(obj uintptr, index int, args ...uintptr) (uintptr, uintptr) {
	vt := *(*uintptr)(cptr(obj))
	fn := *(*uintptr)(cptr(vt + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	var argv [12]uintptr
	argv[0] = obj
	copy(argv[1:], args)
	r, xmm0, _ := syscall.SyscallN(fn, argv[:1+len(args)]...)
	return r, xmm0
}

//go:uintptrescapes
func call(obj uintptr, index int, args ...uintptr) hresult {
	r, _ := callRaw(obj, index, args...)
	return hresult(r)
}

func release(obj uintptr) {
	if obj != 0 {
		call(obj, 2) // IUnknown.Release
	}
}

func query(obj uintptr, iid *windows.GUID) (uintptr, hresult) {
	var out uintptr
	hr := call(obj, 0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	return out, hr
}

func createInstance(clsid, iid *windows.GUID) (uintptr, hresult) {
	var obj uintptr
	r, _, _ := coCreate.Call(uintptr(unsafe.Pointer(clsid)), 0, 1,
		uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&obj))) // CLSCTX_INPROC_SERVER
	return obj, hresult(r)
}

func createAttributes(count uint32) (uintptr, hresult) {
	var obj uintptr
	r, _, _ := mfAttrs.Call(uintptr(unsafe.Pointer(&obj)), uintptr(count))
	return obj, hresult(r)
}

func createMediaType() (uintptr, hresult) {
	var obj uintptr
	r, _, _ := mfType.Call(uintptr(unsafe.Pointer(&obj)))
	return obj, hresult(r)
}

// IMFAttributes indices from mfobjects.h. IMFMediaType and IMFActivate inherit these.
func getGUID(obj uintptr, key, out *windows.GUID) hresult {
	return call(obj, 10, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(out)))
}

func getUint32(obj uintptr, key *windows.GUID, out *uint32) hresult {
	return call(obj, 7, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(out)))
}

func getUint64(obj uintptr, key *windows.GUID, out *uint64) hresult {
	return call(obj, 8, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(out)))
}

func setGUID(obj uintptr, key, value *windows.GUID) hresult {
	return call(obj, 24, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(value)))
}

func setUint32(obj uintptr, key *windows.GUID, value uint32) hresult {
	return call(obj, 21, uintptr(unsafe.Pointer(key)), uintptr(value))
}

func setUint64(obj uintptr, key *windows.GUID, value uint64) hresult {
	return call(obj, 22, uintptr(unsafe.Pointer(key)), uintptr(value))
}

func setUnknown(obj uintptr, key *windows.GUID, value uintptr) hresult {
	return call(obj, 27, uintptr(unsafe.Pointer(key)), value)
}

func withMediaFoundation(sta bool, run func()) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for _, proc := range []*windows.LazyProc{coInit, coUninit, mfStartup, mfShutdown, coCreate, mfAttrs, mfType} {
		if err := proc.Find(); err != nil {
			return fmt.Errorf("%s: %w", proc.Name, err)
		}
	}
	var apartment uintptr // COINIT_MULTITHREADED
	if sta {
		apartment = 2 // COINIT_APARTMENTTHREADED, as in mygo's IMFMediaEngine
	}
	r, _, _ := coInit.Call(0, apartment)
	if hr := hresult(r); hr.failed() {
		return fmt.Errorf("CoInitializeEx=%s", hr)
	}
	defer coUninit.Call()
	r, _, _ = mfStartup.Call(0x00020070, 0) // MF_VERSION, MFSTARTUP_FULL
	if hr := hresult(r); hr.failed() {
		return fmt.Errorf("MFStartup=%s", hr)
	}
	defer mfShutdown.Call()
	run()
	return nil
}
