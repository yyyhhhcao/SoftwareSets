package main

import (
	"errors"
	"strings"
	"testing"
)

func TestFormatStartupError(t *testing.T) {
	t.Parallel()
	msg := formatStartupError(errors.New("boom"), `C:\Users\u\AppData\Roaming\Douyin\logs\app.log`)
	for _, want := range []string{"MyDouyin", "boom", `C:\Users\u\AppData\Roaming\Douyin\logs\app.log`} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message missing %q:\n%s", want, msg)
		}
	}
	noLog := formatStartupError(errors.New("boom"), "")
	if strings.Contains(noLog, "日志") || !strings.Contains(noLog, "boom") {
		t.Fatalf("unexpected message without log path:\n%s", noLog)
	}
}
