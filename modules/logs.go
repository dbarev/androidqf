// Copyright (c) 2021-2023 Claudio Guarnieri.
// Use of this source code is governed by the MVT License 1.1
// which can be found in the LICENSE file.

package modules

import (
	"fmt"

	"github.com/botherder/go-savetime/text"
	"github.com/mvt-project/androidqf/acquisition"
	"github.com/mvt-project/androidqf/adb"
	"github.com/mvt-project/androidqf/log"
)

type Logs struct{}

// logFiles are pulled as files. The kernel ring buffer is collected separately
// with dmesg: /proc/kmsg is deliberately absent because reading it blocks for
// new kernel messages instead of reaching end of file, and each read consumes
// the returned messages from the kernel's syslog reader.
var logFiles = []string{
	"/data/system/uiderrors.txt",
	"/proc/last_kmsg",
	"/sys/fs/pstore/console-ramoops",
}

var logFolders = []string{"/data/anr/", "/data/log/", "/sdcard/log/"}

const kernelLogArchivePath = "logs/dmesg.txt"

type logsDevice struct {
	shell     func(...string) (string, error)
	rootShell func(string) (string, error)
	hasRoot   func() bool
	listFiles func(string, bool) ([]string, error)
	pull      func(string, string) error
}

func NewLogs() *Logs {
	return &Logs{}
}

func (l *Logs) Name() string {
	return "logs"
}

func (l *Logs) Run(acq *acquisition.Acquisition, opts *Options) error {
	return l.run(acq, logsDevice{
		shell:     adb.Client.Shell,
		rootShell: adb.Client.RootShell,
		hasRoot:   adb.Client.HasRoot,
		listFiles: adb.Client.ListFiles,
		pull:      acq.PullToZipStaged,
	})
}

func (l *Logs) run(acq *acquisition.Acquisition, device logsDevice) error {
	log.Info("Collecting system logs...")

	kernelLogErr := collectKernelLog(acq, device)

	files := append([]string(nil), logFiles...)
	// FIXME: needed to list files versus pulling folders?
	for _, logFolder := range logFolders {
		folderFiles, err := device.listFiles(logFolder, true)
		if err != nil {
			log.Debugf("Impossible to get files from %s", logFolder)
		}
		if len(folderFiles) == 0 {
			continue
		}

		files = append(files, folderFiles...)
		log.Debugf("Files in %s: %s", logFolder, folderFiles)
	}

	for _, logFile := range files {
		log.Debugf("From: %s", logFile)

		zipPath := fmt.Sprintf("logs%s", logFile)
		log.Debugf("To archive as: %s", zipPath)

		err := device.pull(logFile, zipPath)
		if err != nil {
			if !text.ContainsNoCase(err.Error(), "Permission denied") {
				log.Errorf("Failed to stream log file %s: %v\n", logFile, err)
			}
			continue
		}

		log.Debugf("Staged and archived log file %s", logFile)
	}

	return kernelLogErr
}

// collectKernelLog stores the kernel ring buffer as printed by dmesg. Unlike
// reading /proc/kmsg, dmesg returns the current buffer and exits without
// consuming messages. Most production builds restrict dmesg to privileged
// users, so it is retried through an already-functional su binary; when
// neither works the kernel log is skipped, as /proc/kmsg was before.
func collectKernelLog(acq *acquisition.Acquisition, device logsDevice) error {
	out, err := device.shell("dmesg")
	if err != nil {
		log.Debugf("`adb shell dmesg` failed: %v", err)
		if device.hasRoot == nil || !device.hasRoot() {
			log.Debug("Kernel log not collected: dmesg is restricted and root is not available")
			return nil
		}
		out, err = device.rootShell("dmesg")
		if err != nil {
			log.Warningf("Kernel log not collected: dmesg failed as root: %v", err)
			return nil
		}
		log.Debug("Collected kernel log with dmesg as root")
	} else {
		log.Debug("Collected kernel log with dmesg")
	}

	if err := saveStringToAcquisition(acq, kernelLogArchivePath, out); err != nil {
		return fmt.Errorf("failed to save kernel log: %w", err)
	}
	return nil
}
