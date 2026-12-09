package acquisition

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestIsPseudoFilePath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/proc/kmsg", true},
		{"/proc/last_kmsg", true},
		{"/sys/fs/pstore/console-ramoops", true},
		{"/dev/kmsg", true},
		{"/d/tracing/trace_pipe", true},
		{"/proc/../proc/kmsg", true},
		{"/data/system/uiderrors.txt", false},
		{"/data/proc/kmsg", false},
		{"/process/file", false},
		{"/system/../data/anr/traces.txt", false},
		{"/sdcard/log/dumpstate.txt", false},
	}
	for _, tt := range tests {
		if got := isPseudoFilePath(tt.path); got != tt.want {
			t.Errorf("isPseudoFilePath(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

func setPseudoFilePullLimits(t *testing.T, timeout time.Duration, maxBytes int64) {
	t.Helper()
	oldTimeout, oldMax, oldDelay := pseudoFilePullTimeout, pseudoFilePullMaxBytes, pseudoFilePullWaitDelay
	pseudoFilePullTimeout, pseudoFilePullMaxBytes, pseudoFilePullWaitDelay = timeout, maxBytes, time.Second
	t.Cleanup(func() {
		pseudoFilePullTimeout, pseudoFilePullMaxBytes, pseudoFilePullWaitDelay = oldTimeout, oldMax, oldDelay
	})
}

func writeFakeADB(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture is Unix-specific")
	}
	fakeADB := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(fakeADB, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatalf("WriteFile(fake adb) error = %v", err)
	}
	return fakeADB
}

// An endless stream such as /proc/kmsg on a device where adbd runs as root:
// output never stops, so only the size cap can end the pull.
func TestPullToWriterStopsEndlessPseudoFileAtSizeLimit(t *testing.T) {
	setPseudoFilePullLimits(t, time.Minute, 4096)
	fakeADB := writeFakeADB(t, `while :; do printf '<6>[197289.818413] kernel message\n'; done`)

	sp := NewStreamingPuller(fakeADB, "", 1)
	var output bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- sp.PullToWriter("/proc/kmsg", &output) }()

	select {
	case err := <-done:
		if !errors.Is(err, ErrUnboundedPseudoFile) {
			t.Fatalf("PullToWriter() error = %v, want ErrUnboundedPseudoFile", err)
		}
		if !strings.Contains(err.Error(), "/proc/kmsg") {
			t.Fatalf("PullToWriter() error = %q, want remote path in message", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("PullToWriter() did not stop an endless pseudo-file")
	}
	if int64(output.Len()) > 4096 {
		t.Fatalf("output length = %d, want at most the 4096-byte limit", output.Len())
	}
}

// A pseudo-file that blocks without producing output is ended by the timeout.
func TestPullToWriterStopsBlockingPseudoFileAtTimeout(t *testing.T) {
	setPseudoFilePullLimits(t, 200*time.Millisecond, 1<<20)
	fakeADB := writeFakeADB(t, `printf 'backlog\n'; exec sleep 60`)

	sp := NewStreamingPuller(fakeADB, "serial-1", 1)
	started := time.Now()
	err := sp.PullToWriter("/proc/kmsg", &bytes.Buffer{})
	if !errors.Is(err, ErrUnboundedPseudoFile) {
		t.Fatalf("PullToWriter() error = %v, want ErrUnboundedPseudoFile", err)
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Fatalf("PullToWriter() took %s, want it stopped near the timeout", elapsed)
	}
}

func TestPullToWriterBoundsRootPseudoFilePulls(t *testing.T) {
	setPseudoFilePullLimits(t, time.Minute, 1024)
	fakeADB := writeFakeADB(t, `while :; do printf 'line\n'; done`)

	sp := NewStreamingPuller(fakeADB, "", 1)
	err := sp.PullRootToWriter("/proc/kmsg", &bytes.Buffer{})
	if !errors.Is(err, ErrUnboundedPseudoFile) {
		t.Fatalf("PullRootToWriter() error = %v, want ErrUnboundedPseudoFile", err)
	}
}

func TestPullToWriterCompletesBoundedPseudoFile(t *testing.T) {
	setPseudoFilePullLimits(t, time.Minute, 1024)
	fakeADB := writeFakeADB(t, `printf 'ramoops content\n'`)

	sp := NewStreamingPuller(fakeADB, "", 1)
	var output bytes.Buffer
	if err := sp.PullToWriter("/sys/fs/pstore/console-ramoops", &output); err != nil {
		t.Fatalf("PullToWriter() error = %v", err)
	}
	if got := output.String(); got != "ramoops content\n" {
		t.Fatalf("output = %q, want ramoops content", got)
	}
}

func TestPullToWriterDoesNotLimitRegularFiles(t *testing.T) {
	setPseudoFilePullLimits(t, time.Minute, 16)
	content := strings.Repeat("x", 4096)
	fakeADB := writeFakeADB(t, `printf '`+content+`'`)

	sp := NewStreamingPuller(fakeADB, "", 1)
	var output bytes.Buffer
	if err := sp.PullToWriter("/data/anr/traces.txt", &output); err != nil {
		t.Fatalf("PullToWriter() error = %v", err)
	}
	if output.Len() != len(content) {
		t.Fatalf("output length = %d, want %d", output.Len(), len(content))
	}
}

func TestPullToZipStagedSkipsEndlessPseudoFile(t *testing.T) {
	setPseudoFilePullLimits(t, time.Minute, 2048)
	fakeADB := writeFakeADB(t, `while :; do printf 'kernel message\n'; done`)

	writer, err := NewStreamingZipWriter("endless-pseudo-file", t.TempDir())
	if err != nil {
		t.Fatalf("NewStreamingZipWriter() error = %v", err)
	}
	defer writer.Close()
	acq := &Acquisition{
		ZipWriter:       writer,
		StreamingMode:   true,
		StreamingPuller: NewStreamingPuller(fakeADB, "", 1),
	}

	if err := acq.PullToZipStaged("/proc/kmsg", "logs/proc/kmsg"); !errors.Is(err, ErrUnboundedPseudoFile) {
		t.Fatalf("PullToZipStaged() error = %v, want ErrUnboundedPseudoFile", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	reader, err := zip.OpenReader(writer.GetOutputPath())
	if err != nil {
		t.Fatalf("zip.OpenReader() error = %v", err)
	}
	defer reader.Close()
	for _, file := range reader.File {
		if file.Name == "logs/proc/kmsg" {
			t.Fatal("archive contains an entry for a truncated pseudo-file pull")
		}
	}
}
