//go:build windows

package main

import (
	"context"
	"fmt"
	"io"
	"math"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	formatBGRA = 87
	formatNV12 = 103
)

// IMFMediaEngine and IMFMediaError slots from mfmediaengine.h.
const (
	engineGetError          = 3
	engineSetSource         = 6
	engineGetReadyState     = 14
	engineGetDuration       = 19
	enginePlay              = 32
	engineSetMuted          = 35
	engineGetNativeSize     = 40
	engineShutdown          = 42
	engineTransferFrame     = 43
	engineOnVideoStreamTick = 44
)

var (
	engineClass      = guid("{b44392da-499b-446b-a4cb-005fead0e6d5}")
	engineFactory    = guid("{4d645ace-26aa-4688-9be1-df3516990b93}")
	engineNotify     = guid("{fee7c112-e776-42b5-9bbf-0048524e2bd5}")
	unknownIID       = guid("{00000000-0000-0000-c000-000000000046}")
	engineCallback   = guid("{c60381b8-83a4-41f8-a3d0-de05076849a9}")
	engineManager    = guid("{065702da-1094-486d-8617-ee7cc4ee4648}")
	engineFormat     = guid("{5066893c-8cf9-42bc-8b8a-472212e52726}")
	iidKeyedMutex    = guid("{9d8e1289-d7b3-465f-8126-250e349af85d}")
	iidResource1     = guid("{30961379-4609-4a41-998e-54fe567ee0c1}")
	wicClass         = guid("{cacaf262-9370-4615-a13b-9f5539da4c0a}")
	wicFactory       = guid("{ec5ec8a9-c395-4314-9c77-54d7a935ff70}")
	wicBGRA          = guid("{6fddc324-4e03-4bfe-b185-3d77768dc90f}")
	coAllocate       = ole32.NewProc("CoTaskMemAlloc")
	coFree           = ole32.NewProc("CoTaskMemFree")
	allocString      = windows.NewLazySystemDLL("oleaut32.dll").NewProc("SysAllocString")
	freeString       = windows.NewLazySystemDLL("oleaut32.dll").NewProc("SysFreeString")
	user32           = windows.NewLazySystemDLL("user32.dll")
	peekMessage      = user32.NewProc("PeekMessageW")
	translateMessage = user32.NewProc("TranslateMessage")
	dispatchMessage  = user32.NewProc("DispatchMessageW")
)

type notifyState struct {
	vtable    uintptr
	refs      atomic.Uint32
	events    atomic.Uint32
	errorArgs atomic.Uint64
}

var notifyTable = sync.OnceValue(func() *[4]uintptr {
	return &[4]uintptr{
		syscall.NewCallback(func(this, iid, out uintptr) uintptr {
			p := (*uintptr)(cptr(out))
			*p = 0
			g := *(*windows.GUID)(cptr(iid))
			if g != unknownIID && g != engineNotify {
				return 0x80004002 // E_NOINTERFACE
			}
			(*notifyState)(cptr(this)).refs.Add(1)
			*p = this
			return 0
		}),
		syscall.NewCallback(func(this uintptr) uintptr {
			return uintptr((*notifyState)(cptr(this)).refs.Add(1))
		}),
		syscall.NewCallback(func(this uintptr) uintptr {
			n := (*notifyState)(cptr(this)).refs.Add(^uint32(0))
			if n == 0 {
				coFree.Call(this)
			}
			return uintptr(n)
		}),
		syscall.NewCallback(func(this, event, param1, param2 uintptr) uintptr {
			n := (*notifyState)(cptr(this))
			if event == 5 { // MF_MEDIA_ENGINE_EVENT_ERROR
				n.errorArgs.Store(uint64(uint32(param1))<<32 | uint64(uint32(param2)))
			}
			if event < 32 {
				n.events.Or(1 << event)
			}
			return 0
		}),
	}
})

func newNotify() (uintptr, *notifyState) {
	p, _, _ := coAllocate.Call(unsafe.Sizeof(notifyState{}))
	if p == 0 {
		return 0, nil
	}
	n := (*notifyState)(cptr(p))
	*n = notifyState{vtable: uintptr(unsafe.Pointer(notifyTable()))}
	n.refs.Store(1)
	return p, n
}

type playCase struct {
	Label  string
	Source string
	Device deviceMode
	Format uint32 // 0 leaves MF_MEDIA_ENGINE_VIDEO_OUTPUT_FORMAT unset
	Reader bool
}

type playResult struct {
	ok, firstFrame, tick bool
	stage                string
	code                 uint32
	hr                   hresult
	width, height        uint32
	duration             float64
}

func (r playResult) print(w io.Writer, label string, start time.Time) {
	status := "FAIL"
	if r.ok {
		status = "OK"
	}
	duration := "n/a"
	if r.duration > 0 && !math.IsInf(r.duration, 0) {
		duration = fmt.Sprintf("%.3fs", r.duration)
	}
	fmt.Fprintf(w, "%s %s elapsed=%s stage=%s errorCode=%d extendedErrorCode=%s nativeSize=%dx%d duration=%s firstFrame=%t OnVideoStreamTick=%t\n",
		label, status, time.Since(start).Round(time.Millisecond), r.stage, r.code, r.hr,
		r.width, r.height, duration, r.firstFrame, r.tick)
}

func engineProbe(ctx context.Context, w io.Writer, c playCase) (result playResult) {
	attrs, hr := createAttributes(3)
	if hr.failed() {
		return playResult{stage: "MFCreateAttributes", hr: hr}
	}
	defer release(attrs)
	p, notify := newNotify()
	if p == 0 {
		return playResult{stage: "CoTaskMemAlloc", hr: 0x8007000e}
	}
	defer release(p)
	if hr := setUnknown(attrs, &engineCallback, p); hr.failed() {
		return playResult{stage: "Set callback", hr: hr}
	}
	var dev uintptr
	if c.Device != deviceNone {
		var level uint32
		var err error
		dev, level, err = playbackDevice(c.Device)
		if err != nil {
			fmt.Fprintln(w, err)
			return playResult{stage: "D3D11CreateDevice", hr: nativeHR(err)}
		}
		defer release(dev)
		desc, descHR := deviceAdapter(dev)
		flags := uint32(call(dev, 38)) // ID3D11Device.GetCreationFlags
		fmt.Fprintf(w, "  device=%s featureLevel=0x%04x flags=0x%x adapter=%q adapterHR=%s\n", c.Device, level, flags, windows.UTF16ToString(desc.Name[:]), descHR)
		manager, err := makeManager(dev)
		if err != nil {
			fmt.Fprintln(w, err)
			return playResult{stage: "DXGI manager", hr: nativeHR(err)}
		}
		defer release(manager)
		if hr := setUnknown(attrs, &engineManager, manager); hr.failed() {
			return playResult{stage: "Set DXGI manager", hr: hr}
		}
	}
	if c.Format != 0 {
		if hr := setUint32(attrs, &engineFormat, c.Format); hr.failed() {
			return playResult{stage: "Set output format", hr: hr}
		}
	}
	factory, hr := createInstance(&engineClass, &engineFactory)
	if hr.failed() {
		return playResult{stage: "CoCreateInstance(IMFMediaEngineClassFactory)", hr: hr}
	}
	defer release(factory)
	var engine uintptr
	if hr := call(factory, 3, 0, attrs, uintptr(unsafe.Pointer(&engine))); hr.failed() { // IMFMediaEngineClassFactory.CreateInstance
		return playResult{stage: "IMFMediaEngineClassFactory.CreateInstance", hr: hr}
	}
	defer release(engine)
	defer func() {
		if hr := call(engine, engineShutdown); hr.failed() {
			fmt.Fprintf(w, "  IMFMediaEngine.Shutdown=%s\n", hr)
		}
	}()
	defer func() {
		call(engine, engineGetNativeSize, uintptr(unsafe.Pointer(&result.width)), uintptr(unsafe.Pointer(&result.height)))
		_, xmm0 := callRaw(engine, engineGetDuration)
		result.duration = math.Float64frombits(uint64(xmm0)) // Windows amd64 returns double in XMM0
		if notify.events.Load()&(1<<5) != 0 {
			args := notify.errorArgs.Load()
			result.ok, result.stage = false, "MF_MEDIA_ENGINE_EVENT_ERROR"
			result.code, result.hr = uint32(args>>32), hresult(args)
		}
		var e uintptr
		if hr := call(engine, engineGetError, uintptr(unsafe.Pointer(&e))); !hr.failed() && e != 0 {
			defer release(e)
			if code := uint32(call(e, 3)); code != 0 { // IMFMediaError.GetErrorCode
				result.ok, result.stage = false, "IMFMediaEngine.GetError"
				result.code = code
				result.hr = call(e, 4) // IMFMediaError.GetExtendedErrorCode
			}
		}
	}()
	src, err := windows.UTF16PtrFromString(c.Source)
	if err != nil {
		return playResult{stage: "Invalid source", hr: 0x80070057}
	}
	url, _, _ := allocString.Call(uintptr(unsafe.Pointer(src)))
	if url == 0 {
		return playResult{stage: "SysAllocString", hr: 0x8007000e}
	}
	hr = call(engine, engineSetSource, url)
	freeString.Call(url)
	fmt.Fprintf(w, "  SetSource=%s\n", hr)
	if hr.failed() {
		return playResult{stage: "IMFMediaEngine.SetSource", hr: hr}
	}
	call(engine, engineSetMuted, 1)
	var stamp int64
	var played bool
	timer := time.NewTicker(15 * time.Millisecond)
	defer timer.Stop()
	for {
		pumpSTA()
		if notify.events.Load()&(1<<5) != 0 {
			return playResult{stage: "MF_MEDIA_ENGINE_EVENT_ERROR"}
		}
		hr = call(engine, engineOnVideoStreamTick, uintptr(unsafe.Pointer(&stamp)))
		if hr == 0 { // S_OK means a new frame can be copied. S_FALSE means no new frame.
			fmt.Fprintf(w, "  OnVideoStreamTick=%s pts=%d (100ns)\n", hr, stamp)
			return transferFrame(w, engine, dev, c)
		}
		if !played && call(engine, engineGetReadyState) >= 2 { // HAVE_CURRENT_DATA
			played = true
			playHR := call(engine, enginePlay)
			fmt.Fprintf(w, "  Play=%s\n", playHR)
			if playHR.failed() {
				return playResult{stage: "IMFMediaEngine.Play", hr: playHR}
			}
		}
		select {
		case <-ctx.Done():
			return playResult{stage: "Timeout waiting for first frame", hr: hr}
		case <-timer.C:
		}
	}
}

func pumpSTA() {
	// MSG is 48 bytes on Windows x64, including hwnd, WPARAM and LPARAM.
	var msg [6]uint64
	for range 32 {
		r, _, _ := peekMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 1) // PM_REMOVE
		if r == 0 {
			return
		}
		translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func transferFrame(w io.Writer, engine, dev uintptr, c playCase) playResult {
	r := playResult{tick: true, stage: "GetNativeVideoSize"}
	r.hr = call(engine, engineGetNativeSize, uintptr(unsafe.Pointer(&r.width)), uintptr(unsafe.Pointer(&r.height)))
	if r.hr.failed() || r.width == 0 || r.height == 0 || r.width > 16384 || r.height > 16384 {
		return r
	}
	var dst uintptr
	format := c.Format
	shared := dev != 0 && c.Device != deviceWARP && format != formatNV12
	if dev != 0 {
		if format == 0 {
			format = formatBGRA // only the transfer target; engine attribute stays unset
		}
		r.stage = "ID3D11Device.CreateTexture2D"
		// D3D11_TEXTURE2D_DESC: W,H,MipLevels,ArraySize,Format,SampleDesc,
		// Usage,BindFlags,CPUAccessFlags,MiscFlags.
		bind, misc := uint32(0x20), uint32(0) // RENDER_TARGET
		if shared {
			bind |= 0x8          // SHADER_RESOURCE
			misc = 0x100 | 0x800 // SHARED_KEYEDMUTEX | SHARED_NTHANDLE, as in mygo
		}
		desc := [11]uint32{r.width, r.height, 1, 1, format, 1, 0, 0, bind, 0, misc}
		r.hr = call(dev, 5, uintptr(unsafe.Pointer(&desc)), 0, uintptr(unsafe.Pointer(&dst)))
	} else {
		r.stage = "CoCreateInstance(IWICImagingFactory)"
		wic, hr := createInstance(&wicClass, &wicFactory)
		if hr.failed() {
			r.hr = hr
			return r
		}
		defer release(wic)
		r.stage = "IWICImagingFactory.CreateBitmap"
		r.hr = call(wic, 17, uintptr(r.width), uintptr(r.height), uintptr(unsafe.Pointer(&wicBGRA)), 2, uintptr(unsafe.Pointer(&dst)))
	}
	defer release(dst)
	if r.hr.failed() {
		return r
	}
	if shared {
		mutex, handle, hr := lockSharedFrame(dst)
		if hr != 0 { // AcquireSync also returns the positive WAIT_TIMEOUT status.
			r.stage, r.hr = "Share/lock BGRA texture", hr
			return r
		}
		defer windows.CloseHandle(handle)
		defer release(mutex)
		defer call(mutex, 9, 0) // IDXGIKeyedMutex.ReleaseSync
	}
	rect := [4]int32{0, 0, int32(r.width), int32(r.height)}
	border := uint32(0xff000000) // MFARGB, opaque black
	r.stage = "TransferVideoFrame"
	r.hr = call(engine, engineTransferFrame, dst, 0, uintptr(unsafe.Pointer(&rect)), uintptr(unsafe.Pointer(&border)))
	r.ok, r.firstFrame = r.hr == 0, r.hr == 0
	fmt.Fprintf(w, "  TransferVideoFrame=%s\n", r.hr)
	return r
}

func lockSharedFrame(texture uintptr) (uintptr, windows.Handle, hresult) {
	resource, hr := query(texture, &iidResource1)
	if hr.failed() {
		return 0, 0, hr
	}
	defer release(resource)
	var handle windows.Handle
	hr = call(resource, 13, 0, 0x80000001, 0, uintptr(unsafe.Pointer(&handle))) // IDXGIResource1.CreateSharedHandle, READ|WRITE
	if hr.failed() {
		return 0, 0, hr
	}
	mutex, hr := query(texture, &iidKeyedMutex)
	if hr.failed() {
		windows.CloseHandle(handle)
		return 0, 0, hr
	}
	hr = call(mutex, 8, 0, 100) // IDXGIKeyedMutex.AcquireSync(key=0, timeout=100ms)
	if hr != 0 {
		release(mutex)
		windows.CloseHandle(handle)
		return 0, 0, hr
	}
	return mutex, handle, 0
}

var (
	createReader = windows.NewLazySystemDLL("mfreadwrite.dll").NewProc("MFCreateSourceReaderFromURL")
	clearVariant = ole32.NewProc("PropVariantClear")
	disableDXVA  = guid("{aa456cfd-3943-4a1e-a77d-1838c0ea2e35}")
	hardwareMFT  = guid("{a634a91c-822b-41b9-a494-4de4643612b0}")
	pdDuration   = guid("{6c990d33-bb8e-477a-8598-0d5d96fcd88a}")
	mfNV12       = guid("{3231564e-0000-0010-8000-00aa00389b71}")
	mfP010       = guid("{30313050-0000-0010-8000-00aa00389b71}")
)

// IMFSourceReader slots from mfreadwrite.h.
const (
	srSetStreamSelection       = 4
	srGetNativeMediaType       = 5
	srGetCurrentMediaType      = 6
	srSetCurrentMediaType      = 7
	srReadSample               = 9
	srGetPresentationAttribute = 12
	srFirstVideo               = 0xfffffffc
	srAllStreams               = 0xfffffffe
	srMediaSource              = 0xffffffff
)

func readerProbe(ctx context.Context, w io.Writer, c playCase) (r playResult) {
	if err := createReader.Find(); err != nil {
		return playResult{stage: "MFCreateSourceReaderFromURL unavailable"}
	}
	attrs, hr := createAttributes(2)
	if hr.failed() {
		return playResult{stage: "MFCreateAttributes", hr: hr}
	}
	defer release(attrs)
	if hr := setUint32(attrs, &disableDXVA, 1); hr.failed() {
		return playResult{stage: "Set MF_SOURCE_READER_DISABLE_DXVA", hr: hr}
	}
	if hr := setUint32(attrs, &hardwareMFT, 0); hr.failed() {
		return playResult{stage: "Disable hardware transforms", hr: hr}
	}
	path, err := windows.UTF16PtrFromString(c.Source)
	if err != nil {
		return playResult{stage: "Invalid source", hr: 0x80070057}
	}
	var reader uintptr
	v, _, _ := createReader.Call(uintptr(unsafe.Pointer(path)), attrs, uintptr(unsafe.Pointer(&reader)))
	if hr := hresult(v); hr.failed() {
		return playResult{stage: "MFCreateSourceReaderFromURL", hr: hr}
	}
	defer release(reader)
	if hr := call(reader, srSetStreamSelection, srAllStreams, 0); hr.failed() {
		return playResult{stage: "Deselect all streams", hr: hr}
	}
	if hr := call(reader, srSetStreamSelection, srFirstVideo, 1); hr.failed() {
		return playResult{stage: "Select video stream", hr: hr}
	}
	var native uintptr
	if hr := call(reader, srGetNativeMediaType, srFirstVideo, 0, uintptr(unsafe.Pointer(&native))); !hr.failed() {
		defer release(native)
		readFrameSize(native, &r)
	}
	// PROPVARIANT on x64: VARTYPE/reserved, then 16 bytes of union storage.
	var pv [3]uint64
	if hr := call(reader, srGetPresentationAttribute, srMediaSource, uintptr(unsafe.Pointer(&pdDuration)), uintptr(unsafe.Pointer(&pv))); !hr.failed() {
		if uint16(pv[0]) == 21 { // VT_UI8, units of 100ns
			r.duration = float64(pv[1]) / 1e7
		}
		clearVariant.Call(uintptr(unsafe.Pointer(&pv)))
	}
	t, hr := createMediaType()
	if hr.failed() {
		r.stage, r.hr = "MFCreateMediaType", hr
		return r
	}
	defer release(t)
	if hr := setGUID(t, &majorType, &videoType); hr.failed() {
		r.stage, r.hr = "Set video major type", hr
		return r
	}
	for _, format := range []*windows.GUID{&mfNV12, &mfP010} {
		r.stage, r.hr = "Set decoder subtype", setGUID(t, &subtype, format)
		if r.hr.failed() {
			return r
		}
		r.stage, r.hr = "SetCurrentMediaType", call(reader, srSetCurrentMediaType, srFirstVideo, 0, t)
		fmt.Fprintf(w, "  SetCurrentMediaType(%s)=%s\n", format, r.hr)
		if !r.hr.failed() {
			break
		}
	}
	if r.hr.failed() {
		return r
	}
	var output uintptr
	if hr := call(reader, srGetCurrentMediaType, srFirstVideo, uintptr(unsafe.Pointer(&output))); !hr.failed() {
		defer release(output)
		readFrameSize(output, &r)
	}
	for ctx.Err() == nil {
		var actual, flags uint32
		var stamp int64
		var sample uintptr
		r.stage = "ReadSample"
		r.hr = call(reader, srReadSample, srFirstVideo, 0, uintptr(unsafe.Pointer(&actual)),
			uintptr(unsafe.Pointer(&flags)), uintptr(unsafe.Pointer(&stamp)), uintptr(unsafe.Pointer(&sample)))
		var length uint32
		if sample != 0 {
			hr := call(sample, 45, uintptr(unsafe.Pointer(&length))) // IMFSample.GetTotalLength
			release(sample)
			if !r.hr.failed() && hr.failed() {
				r.stage, r.hr = "IMFSample.GetTotalLength", hr
			}
		}
		fmt.Fprintf(w, "  ReadSample=%s flags=0x%x sampleBytes=%d pts=%d (100ns)\n", r.hr, flags, length, stamp)
		if r.hr.failed() || flags&1 != 0 { // MF_SOURCE_READERF_ERROR
			return r
		}
		if length > 0 {
			r.ok, r.firstFrame = true, true
			return r
		}
		if flags&2 != 0 { // MF_SOURCE_READERF_ENDOFSTREAM
			r.stage = "End of stream before video sample"
			return r
		}
	}
	r.stage = "Timeout waiting for video sample"
	return r
}

func readFrameSize(mt uintptr, r *playResult) {
	var size uint64
	if hr := getUint64(mt, &frameSize, &size); !hr.failed() {
		r.width, r.height = uint32(size>>32), uint32(size)
	}
}
