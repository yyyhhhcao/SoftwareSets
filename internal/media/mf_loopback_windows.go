//go:build windows

package media

import (
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// A Source Reader opened on a URL resolves it as Media Foundation's network
// source does, through the browser's proxy settings, and a system proxy
// that does not reach this computer fails the loopback proxy's every URL
// (0xc00d0035, #258): the AI subtitles of a TikTok video then reported the
// sound as one Windows cannot decode (#314), and the sound split from the
// picture (#223) went back to the stream's own. mygo's Media Engine opens
// loopback URLs with no proxy since eeb28452; the Source Reader opens them
// alike, through a source resolver whose proxy locator uses none.

var (
	dllMF      = syscall.NewLazyDLL("mf.dll")
	dllPropsys = syscall.NewLazyDLL("propsys.dll")

	procMFCreateSourceResolver              = dllMFPlat.NewProc("MFCreateSourceResolver")
	procMFCreateSourceReaderFromMediaSource = dllMFReadWrite.NewProc("MFCreateSourceReaderFromMediaSource")
	procMFCreateProxyLocator                = dllMF.NewProc("MFCreateProxyLocator")
	procPSCreateMemoryPropertyStore         = dllPropsys.NewProc("PSCreateMemoryPropertyStore")

	iidIUnknown                  = mfGUID{0, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIMFMediaSource            = mfGUID{0x279a808d, 0xaec7, 0x40c8, [8]byte{0x9c, 0x6b, 0xa6, 0xb4, 0x92, 0xc7, 0x8a, 0x66}}
	iidIMFNetProxyLocatorFactory = mfGUID{0xe9cd0384, 0xa268, 0x4bb4, [8]byte{0x82, 0xde, 0x65, 0x8d, 0x53, 0x57, 0x4d, 0x41}}
	iidIPropertyStore            = mfGUID{0x886d8eeb, 0x8cf2, 0x4446, [8]byte{0x8d, 0x02, 0xcd, 0xba, 0x1d, 0xbd, 0xcf, 0x99}}

	mfNetSourceProxyLocatorFactory = mfPropertyKey{mfGUID{0x3cb1f283, 0x0505, 0x4c5d, [8]byte{0xae, 0x71, 0x0a, 0x55, 0x63, 0x44, 0xef, 0xa1}}, 0}
	mfNetSourceProxySettings       = mfPropertyKey{mfGUID{0x3cb1f287, 0x0505, 0x4c5d, [8]byte{0xae, 0x71, 0x0a, 0x55, 0x63, 0x44, 0xef, 0xa1}}, 0}

	directProxyOnce sync.Once
	directProxyVtbl [4]uintptr
	directProxyObj  uintptr // the COM object: a pointer to directProxyVtbl
	directProxy     uintptr // &directProxyObj, the IMFNetProxyLocatorFactory; 0 where the system has none
)

// mfOpenError is a Source Reader that did not open on path, with the
// HRESULT Media Foundation gave.
type mfOpenError struct {
	path string
	hr   uint32
}

func (e *mfOpenError) Error() string {
	return fmt.Sprintf("media: cannot open %s (%#x)", e.path, e.hr)
}

// unsupported tells the source was read and is of no type Media Foundation
// takes (MF_E_UNSUPPORTED_BYTESTREAM_TYPE, MF_E_INVALIDMEDIATYPE,
// MF_E_INVALID_FORMAT), as against one it never reached.
func (e *mfOpenError) unsupported() bool {
	switch e.hr {
	case 0xc00d36c4, 0xc00d36b4, 0xc00d3e8c:
		return true
	}
	return false
}

type mfPropertyKey struct {
	fmtid mfGUID
	pid   uint32
}

const (
	vtI4      = 3
	vtUnknown = 13

	mfNetProxySettingNone = 0

	mfResolutionMediaSource = 0x1
	mfResolutionRead        = 0x10000

	vtResolverCreateObjectFromURL = 3
	vtMediaSourceShutdown         = 12
	vtStoreSetValue               = 6
)

// isLoopbackURL reports whether rawURL is an HTTP URL of a server on this
// computer, as the loopback proxy's are.
func isLoopbackURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	h := u.Hostname()
	if strings.EqualFold(h, "localhost") {
		return true
	}
	a, err := netip.ParseAddr(h)
	return err == nil && a.IsLoopback()
}

// newMFPropertyStore returns an in-memory IPropertyStore holding v under
// key, or 0.
func newMFPropertyStore(key mfPropertyKey, v propVariant) uintptr {
	var store uintptr
	if hr, _, _ := procPSCreateMemoryPropertyStore.Call(uintptr(unsafe.Pointer(&iidIPropertyStore)), uintptr(unsafe.Pointer(&store))); mfFailed(hr) {
		return 0
	}
	if mfFailed(mfCall(store, vtStoreSetValue, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&v)))) {
		mfRelease(&store)
	}
	return store
}

// directProxyFactory returns the process's IMFNetProxyLocatorFactory, which
// lives for good, or 0 where the system lacks what it takes.
func directProxyFactory() uintptr {
	directProxyOnce.Do(func() {
		if procMFCreateProxyLocator.Find() != nil || procPSCreateMemoryPropertyStore.Find() != nil {
			return
		}
		addRef := syscall.NewCallback(func(this uintptr) uintptr { return 1 })
		directProxyVtbl = [4]uintptr{
			syscall.NewCallback(func(this, riid, out uintptr) uintptr {
				g := *(*mfGUID)(mfCPtr(riid))
				if g == iidIUnknown || g == iidIMFNetProxyLocatorFactory {
					*(*uintptr)(mfCPtr(out)) = this
					return 0
				}
				*(*uintptr)(mfCPtr(out)) = 0
				return 0x80004002 // E_NOINTERFACE
			}),
			addRef, // AddRef and Release: it is never freed
			addRef,
			syscall.NewCallback(createLoopbackProxyLocator),
		}
		directProxyObj = uintptr(unsafe.Pointer(&directProxyVtbl))
		directProxy = uintptr(unsafe.Pointer(&directProxyObj))
	})
	return directProxy
}

// createLoopbackProxyLocator is IMFNetProxyLocatorFactory.CreateProxyLocator,
// which Media Foundation calls on threads of its own.
func createLoopbackProxyLocator(this, protocol, out uintptr) uintptr {
	config := newMFPropertyStore(mfNetSourceProxySettings, propVariant{vt: vtI4, val: mfNetProxySettingNone})
	if config == 0 {
		return 0x80004005 // E_FAIL
	}
	defer mfRelease(&config)
	hr, _, _ := procMFCreateProxyLocator.Call(protocol, config, out)
	return hr
}

// createLoopbackSourceReader opens a Source Reader on a loopback URL with
// no proxy, or reports ok false where the system lacks what it takes, for
// the caller to open the URL as before.
func createLoopbackSourceReader(path string, attrs uintptr) (reader uintptr, ok bool, err error) {
	factory := directProxyFactory()
	if factory == 0 || procMFCreateSourceResolver.Find() != nil || procMFCreateSourceReaderFromMediaSource.Find() != nil {
		return 0, false, nil
	}
	props := newMFPropertyStore(mfNetSourceProxyLocatorFactory, propVariant{vt: vtUnknown, val: int64(factory)})
	if props == 0 {
		return 0, false, nil
	}
	defer mfRelease(&props)
	var resolver uintptr
	if hr, _, _ := procMFCreateSourceResolver.Call(uintptr(unsafe.Pointer(&resolver))); mfFailed(hr) {
		return 0, false, nil
	}
	defer mfRelease(&resolver)
	u16, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, true, err
	}
	var objectType uint32
	var object uintptr
	hr := mfCall(resolver, vtResolverCreateObjectFromURL, uintptr(unsafe.Pointer(u16)), mfResolutionMediaSource|mfResolutionRead, props,
		uintptr(unsafe.Pointer(&objectType)), uintptr(unsafe.Pointer(&object)))
	if mfFailed(hr) || object == 0 {
		return 0, true, &mfOpenError{path: path, hr: uint32(hr)}
	}
	var source uintptr
	hr = mfCall(object, 0, uintptr(unsafe.Pointer(&iidIMFMediaSource)), uintptr(unsafe.Pointer(&source)))
	mfRelease(&object)
	if mfFailed(hr) || source == 0 {
		return 0, true, &mfOpenError{path: path, hr: uint32(hr)}
	}
	hr, _, _ = procMFCreateSourceReaderFromMediaSource.Call(source, attrs, uintptr(unsafe.Pointer(&reader)))
	if mfFailed(hr) || reader == 0 {
		mfCall(source, vtMediaSourceShutdown)
		mfRelease(&source)
		return 0, true, &mfOpenError{path: path, hr: uint32(hr)}
	}
	mfRelease(&source) // the reader holds it, and shuts it down as it goes
	return reader, true, nil
}
