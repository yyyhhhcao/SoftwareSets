//go:build windows

package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func main() {
	if runtime.GOARCH != "amd64" {
		fmt.Fprintln(os.Stderr, "mydouyin-hevc-diag requires Windows x64 (amd64).")
		os.Exit(2)
	}
	if len(os.Args) == 2 && os.Args[1] == "-worker" {
		os.Exit(workerMain())
	}
	ep := flag.String("ep", defaultEpisode, "Hongguo episode ID (falls back to a guest Discover episode)")
	file := flag.String("file", "", "also probe a local MP4")
	noLive := flag.Bool("no-live", false, "skip Hongguo network requests")
	out := flag.String("out", filepath.Join(os.TempDir(), "mydouyin-hevc-diag.txt"), "write a copy of the report here")
	timeout := flag.Duration("timeout", 10*time.Second, "time budget per probe")
	flag.Parse()
	if *timeout <= 0 || *timeout > time.Hour || flag.NArg() != 0 || *out == "" {
		flag.Usage()
		os.Exit(2)
	}
	if *file != "" {
		input, inputErr := os.Stat(*file)
		output, outputErr := os.Stat(*out)
		if inputErr == nil && outputErr == nil && os.SameFile(input, output) {
			fmt.Fprintln(os.Stderr, "-out must point to a different file than -file.")
			os.Exit(2)
		}
	}
	f, err := os.Create(*out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Cannot open report: %v\n", err)
		os.Exit(1)
	}
	// The shared client can log upstream diagnostics containing signed request data.
	log.SetOutput(io.Discard)
	status := report(io.MultiWriter(os.Stdout, f), *ep, *file, *noLive, *timeout)
	if err := f.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "Cannot close report: %v\n", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "Report saved to %s\n", *out)
	os.Exit(status)
}

func report(w io.Writer, episode, localFile string, noLive bool, timeout time.Duration) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(w, "Cannot locate executable for probe workers.")
		return 1
	}
	probe := func(task workerTask) { runWorker(w, exe, timeout, task) }
	fmt.Fprintln(w, "# MyDouyin HEVC diagnostics (#52)")
	fmt.Fprintf(w, "\n## 1. Windows and display adapters\n")
	ver := windows.RtlGetVersion()
	fmt.Fprintf(w, "Windows %d.%d.%d arch=%s probeTimeout=%s\n", ver.MajorVersion, ver.MinorVersion, ver.BuildNumber, runtime.GOARCH, timeout)
	printAppX(w)
	probe(workerTask{Kind: "hardware", Label: "SupportsHEVCHardware"})
	probe(workerTask{Kind: "adapters", Label: "DXGI adapters"})

	info, err := extractHEVCInfo(standardMP4)
	if err != nil {
		fmt.Fprintf(w, "Embedded sample could not be parsed: %v\n", err)
		return 1
	}
	fmt.Fprintln(w, "\n## 2. Direct HEVC decoder MFTs")
	for _, es := range []bool{false, true} {
		for _, flags := range []uintptr{mftPlaybackFlags, mftAllFlags} {
			format := mftHEVC.name
			if es {
				format = mftHEVCES.name
			}
			probe(workerTask{Kind: "enumerate", Label: fmt.Sprintf("MFTEnumEx(%s, 0x%02x)", format, flags), ES: es, Flags: flags})
		}
	}
	var live *liveMP4
	if noLive {
		fmt.Fprintln(w, "Hongguo: skipped (-no-live)")
	} else {
		live, err = openLive(w, episode, timeout)
		if err != nil {
			fmt.Fprintf(w, "Hongguo: unavailable (%v)\n", err)
		} else {
			defer live.close()
			s := live.stream
			fmt.Fprintf(w, "Hongguo: %s, progressive CENC MP4, %d bytes, rendition=%dx%d bitrate=%d\n",
				live.label, live.size, s.Width, s.Height, s.Bitrate)
		}
	}
	probeMFT := func(label string, data hevcInfo) {
		fmt.Fprintf(w, "%s: %s %dx%d general_level_idc=%d hvcC=%dB Annex-B=%dB\n",
			label, data.FourCC, data.Width, data.Height, data.Level, len(data.HVCC), len(data.AnnexB))
		for _, mode := range []deviceMode{deviceNone, deviceHardware10, deviceHardware11, deviceWARP} {
			for _, es := range []bool{false, true} {
				sub := "HEVC"
				if es {
					sub = "HEVC_ES"
				}
				probe(workerTask{Kind: "mft", Label: fmt.Sprintf("%s %s %s", label, mode, sub), Mode: mode, ES: es, Info: data})
			}
		}
	}
	probeMFT("synthetic", info)
	if live != nil {
		if live.originalErr != nil {
			fmt.Fprintf(w, "Hongguo original hvcC: skipped (%v)\n", live.originalErr)
		} else {
			probeMFT("Hongguo original", live.original)
		}
		probeMFT("Hongguo cencPlan", live.normalized)
	}

	fmt.Fprintln(w, "\n## 3. IMFMediaEngine and IMFSourceReader playback")
	freeSample, err := injectStsdFreeBox(standardMP4)
	if err != nil {
		fmt.Fprintf(w, "Embedded sample free-box variant could not be built: %v\n", err)
		return 1
	}
	mux := http.NewServeMux()
	addSample := func(path string, data []byte) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "video/mp4")
			http.ServeContent(w, r, "clip.mp4", time.Time{}, bytes.NewReader(data))
		})
	}
	addSample("/synthetic.mp4", standardMP4)
	addSample("/synthetic-free.mp4", freeSample)
	var noFree, noAudio bool
	if live != nil {
		addVariant := func(path, label string, makePrefix func([]byte) ([]byte, int64, error)) bool {
			prefix, delta, err := makePrefix(live.prefix)
			if err != nil || delta == 0 {
				fmt.Fprintf(w, "%s SKIP: variant unavailable (prefix delta=%d, error=%v)\n", label, delta, err)
				return false
			}
			fmt.Fprintf(w, "%s: prefix delta=%+d bytes\n", label, delta)
			mux.Handle(path, patchedRangeServer(live.client, live.url, int64(len(live.prefix)), live.size, prefix))
			return true
		}
		noFree = addVariant("/live-nofree.mp4", "3b-nofree", stripMoovFreeBoxes)
		noAudio = addVariant("/live-noaudio.mp4", "3c-noaudio", stripAudioTrack)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(w, "Cannot listen on loopback for sample playback.")
		return 1
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	defer srv.Close()
	go srv.Serve(ln)
	base := "http://" + ln.Addr().String()
	std := base + "/synthetic.mp4"
	play := func(cases ...playCase) {
		probe(workerTask{Kind: "play", Label: cases[0].Label, Playback: cases})
	}
	for _, c := range []playCase{
		{"1a", std, deviceHardware10, formatBGRA, false},
		{"1b", std, deviceHardware11, formatBGRA, false},
		{"1c-nv12", std, deviceHardware10, formatNV12, false},
		{"1c-unset", std, deviceHardware10, 0, false},
		{"1d-free", base + "/synthetic-free.mp4", deviceHardware10, formatBGRA, false},
		{"2a-warp", std, deviceWARP, formatBGRA, false},
		{"2b-nodxgi", std, deviceNone, formatBGRA, false},
		{"2c-sr", std, deviceNone, 0, true},
	} {
		play(c)
	}
	if live != nil {
		play(playCase{"3a-run1", live.url, deviceHardware10, formatBGRA, false},
			playCase{"3a-run2", live.url, deviceHardware10, formatBGRA, false})
		if noFree {
			play(playCase{"3b-nofree", base + "/live-nofree.mp4", deviceHardware10, formatBGRA, false})
		}
		if noAudio {
			play(playCase{"3c-noaudio", base + "/live-noaudio.mp4", deviceHardware10, formatBGRA, false})
		}
		for _, c := range []playCase{
			{"3d-11_1", live.url, deviceHardware11, formatBGRA, false},
			{"3d-warp", live.url, deviceWARP, formatBGRA, false},
			{"3d-nodxgi", live.url, deviceNone, formatBGRA, false},
			{"3d-sr", live.url, deviceNone, 0, true},
		} {
			play(c)
		}
	}
	if localFile != "" {
		abs, err := filepath.Abs(localFile)
		if err != nil {
			fmt.Fprintln(w, "local-file SKIP: invalid path")
			return 0
		}
		if fi, err := os.Stat(abs); err != nil || !fi.Mode().IsRegular() {
			fmt.Fprintln(w, "local-file SKIP: file missing or not regular")
			return 0
		}
		play(playCase{"local-engine", abs, deviceHardware10, formatBGRA, false})
		play(playCase{"local-sr", abs, deviceNone, 0, true})
	}
	return 0
}

func printAppX(w io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	script := `[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false); $ErrorActionPreference = 'Stop'; Get-AppxPackage -Name 'Microsoft.HEVCVideoExtension*' | ForEach-Object { '{0} | {1} | {2} | {3}' -f $_.Name,$_.Version,$_.SignatureKind,$_.Status }`
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.Output()
	switch {
	case ctx.Err() != nil:
		fmt.Fprintln(w, "AppX: PowerShell timed out (5s)")
	case err != nil:
		fmt.Fprintf(w, "AppX: PowerShell failed (%T)\n", err)
	case len(bytes.TrimSpace(out)) == 0:
		fmt.Fprintln(w, "AppX: no Microsoft.HEVCVideoExtension package returned")
	default:
		fmt.Fprintln(w, "AppX (Name | Version | SignatureKind | Status)")
		fmt.Fprintln(w, strings.TrimSpace(string(out)))
	}
}
