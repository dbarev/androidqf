package modules

import (
	"errors"
	"slices"
	"testing"

	"github.com/mvt-project/androidqf/acquisition"
)

type fakeLogsDevice struct {
	t            *testing.T
	dmesg        string
	dmesgErr     error
	root         bool
	rootDmesg    string
	rootDmesgErr error
	folders      map[string][]string

	rootChecked bool
	rootCalls   []string
	pulls       map[string]string
}

func (f *fakeLogsDevice) device() logsDevice {
	f.pulls = map[string]string{}
	return logsDevice{
		shell: func(command ...string) (string, error) {
			if !slices.Equal(command, []string{"dmesg"}) {
				f.t.Fatalf("shell command = %#v, want dmesg", command)
			}
			return f.dmesg, f.dmesgErr
		},
		rootShell: func(command string) (string, error) {
			f.rootCalls = append(f.rootCalls, command)
			return f.rootDmesg, f.rootDmesgErr
		},
		hasRoot: func() bool {
			f.rootChecked = true
			return f.root
		},
		listFiles: func(folder string, recursive bool) ([]string, error) {
			return f.folders[folder], nil
		},
		pull: func(remotePath, archivePath string) error {
			f.pulls[remotePath] = archivePath
			return nil
		},
	}
}

func runLogsForTest(t *testing.T, fake *fakeLogsDevice) (map[string]string, error) {
	t.Helper()
	writer := newModuleTestZipWriter(t)
	acq := &acquisition.Acquisition{ZipWriter: writer, StreamingMode: true}
	err := NewLogs().run(acq, fake.device())
	if closeErr := writer.Close(); closeErr != nil {
		t.Fatalf("Close() error = %v", closeErr)
	}
	return readModuleTestZip(t, writer.GetOutputPath()), err
}

func TestLogsNeverPullsProcKmsg(t *testing.T) {
	fake := &fakeLogsDevice{
		t:       t,
		dmesg:   "<6>[    0.000000] Booting Linux",
		folders: map[string][]string{"/data/anr/": {"/data/anr/traces.txt"}},
	}
	if _, err := runLogsForTest(t, fake); err != nil {
		t.Fatalf("Logs.run() error = %v", err)
	}

	if _, ok := fake.pulls["/proc/kmsg"]; ok {
		t.Fatal("logs module pulled /proc/kmsg")
	}
	for _, want := range []string{
		"/data/system/uiderrors.txt",
		"/proc/last_kmsg",
		"/sys/fs/pstore/console-ramoops",
		"/data/anr/traces.txt",
	} {
		if got := fake.pulls[want]; got != "logs"+want {
			t.Errorf("pull of %s archived as %q, want %q", want, got, "logs"+want)
		}
	}
}

func TestLogsCollectsDmesgWithoutRoot(t *testing.T) {
	fake := &fakeLogsDevice{t: t, dmesg: "[    0.000000] Booting Linux"}
	files, err := runLogsForTest(t, fake)
	if err != nil {
		t.Fatalf("Logs.run() error = %v", err)
	}
	if got := files[kernelLogArchivePath]; got != fake.dmesg {
		t.Fatalf("%s = %q, want %q", kernelLogArchivePath, got, fake.dmesg)
	}
	if fake.rootChecked || len(fake.rootCalls) != 0 {
		t.Fatal("root was used although dmesg succeeded as shell")
	}
}

func TestLogsFallsBackToRootDmesg(t *testing.T) {
	fake := &fakeLogsDevice{
		t:         t,
		dmesgErr:  errors.New("exit status 1"),
		root:      true,
		rootDmesg: "[    0.000000] Booting Linux (root)",
	}
	files, err := runLogsForTest(t, fake)
	if err != nil {
		t.Fatalf("Logs.run() error = %v", err)
	}
	if !slices.Equal(fake.rootCalls, []string{"dmesg"}) {
		t.Fatalf("root commands = %#v, want dmesg", fake.rootCalls)
	}
	if got := files[kernelLogArchivePath]; got != fake.rootDmesg {
		t.Fatalf("%s = %q, want %q", kernelLogArchivePath, got, fake.rootDmesg)
	}
}

func TestLogsSkipsKernelLogWhenRestricted(t *testing.T) {
	fake := &fakeLogsDevice{t: t, dmesgErr: errors.New("exit status 1")}
	files, err := runLogsForTest(t, fake)
	if err != nil {
		t.Fatalf("Logs.run() error = %v", err)
	}
	if _, ok := files[kernelLogArchivePath]; ok {
		t.Fatalf("archive contains %s although dmesg was restricted", kernelLogArchivePath)
	}
	if len(fake.rootCalls) != 0 {
		t.Fatal("su was used although root is not available")
	}
	if len(fake.pulls) == 0 {
		t.Fatal("log files were not pulled after the kernel log was skipped")
	}
}
