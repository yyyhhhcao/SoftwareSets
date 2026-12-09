//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"douyin/internal/media"
)

const workerCaseMarker = "\x1ehevcdiag case "

var reportURL = regexp.MustCompile(`(?i)\b(?:https?|file)://[^\s"'<>]+`)

type workerTask struct {
	Kind, Label string
	Timeout     time.Duration
	Info        hevcInfo
	ES          bool
	Flags       uintptr
	Mode        deviceMode
	Playback    []playCase
}

// A wedged native codec can block inside a syscall. A parent watchdog can
// terminate the worker without keeping its COM apartment or blocking the matrix.
// The two 3a cases explicitly share a worker and its Media Foundation session.
func runWorker(w io.Writer, exe string, timeout time.Duration, task workerTask) {
	task.Timeout = timeout
	input, err := json.Marshal(task)
	if err != nil {
		fmt.Fprintf(w, "%s FAIL: could not encode probe request\n", task.Label)
		return
	}
	cmd := exec.Command(exe, "-worker")
	cmd.Stdin = bytes.NewReader(input)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		fmt.Fprintf(w, "%s FAIL: could not open probe output\n", task.Label)
		return
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(w, "%s FAIL: could not start probe worker (%T)\n", task.Label, err)
		return
	}
	lines := make(chan string, 32)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(pipe)
		scanner.Buffer(make([]byte, 4096), 256<<10)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	start := time.Now()
	current := task.Label
	const cleanupGrace = 750 * time.Millisecond
	watch := time.NewTimer(timeout + cleanupGrace)
	defer watch.Stop()
	tick := watch.C
	timedOut := false
	for lines != nil {
		select {
		case line, ok := <-lines:
			if !ok {
				lines = nil
				continue
			}
			if label, ok := strings.CutPrefix(line, workerCaseMarker); ok {
				if !timedOut {
					current = label
					start = time.Now()
					watch.Reset(timeout + cleanupGrace)
				}
				continue
			}
			fmt.Fprintln(w, reportURL.ReplaceAllString(line, "[redacted URL]"))
		case <-tick:
			timedOut = true
			tick = nil
			_ = cmd.Process.Kill()
		}
	}
	waitErr := cmd.Wait()
	if timedOut {
		fmt.Fprintf(w, "%s FAIL elapsed=%s stage=watchdog timeout (worker stopped)\n", current, time.Since(start).Round(time.Millisecond))
	} else if waitErr != nil {
		fmt.Fprintf(w, "%s FAIL: probe worker did not finish (%v)\n", current, waitErr)
	}
	if len(task.Playback) == 2 && current == task.Playback[0].Label && (timedOut || waitErr != nil) {
		fmt.Fprintf(w, "%s SKIP: the shared worker exited during %s\n", task.Playback[1].Label, current)
	}
}

func workerMain() int {
	var task workerTask
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 16<<20)).Decode(&task); err != nil || task.Timeout <= 0 {
		fmt.Fprintln(os.Stderr, "Invalid probe request.")
		return 2
	}
	w := os.Stdout
	switch task.Kind {
	case "hardware":
		fmt.Fprintf(w, "SupportsHEVCHardware()=%t\n", media.SupportsHEVCHardware())
	case "adapters":
		printAdapters(w)
	case "enumerate", "mft", "play":
		sta := task.Kind == "play" && len(task.Playback) > 0 && !task.Playback[0].Reader
		err := withMediaFoundation(sta, func() {
			switch task.Kind {
			case "enumerate":
				mftEnumerate(w, task.ES, task.Flags)
			case "mft":
				fmt.Fprintln(w, task.Label)
				mftProbe(w, task.Info, task.ES, task.Mode)
			case "play":
				for _, c := range task.Playback {
					fmt.Fprintln(w, workerCaseMarker+c.Label)
					fmt.Fprintf(w, "%s testing pid=%d device=%s engineFormat=%d sourceReader=%t\n", c.Label, os.Getpid(), c.Device, c.Format, c.Reader)
					start := time.Now()
					ctx, stop := context.WithTimeout(context.Background(), task.Timeout)
					var result playResult
					if c.Reader {
						result = readerProbe(ctx, w, c)
					} else {
						result = engineProbe(ctx, w, c)
					}
					stop()
					result.print(w, c.Label, start)
				}
			}
		})
		if err != nil {
			fmt.Fprintf(w, "%s FAIL: %v\n", task.Label, err)
			if len(task.Playback) == 2 {
				fmt.Fprintf(w, "%s SKIP: the shared worker could not start Media Foundation\n", task.Playback[1].Label)
			}
		}
	default:
		return 2
	}
	return 0
}
