// Copyright 2025 Sylos contributors
// SPDX-License-Identifier: MIT License

package sftp

import (
	"context"
	"testing"

	pkgsftp "github.com/pkg/sftp"
)

func TestGetStorageInfoNilClientUnavailable(t *testing.T) {
	f := &SftpFS{}
	info, err := f.GetStorageInfo(context.Background(), "/")
	if err != nil {
		t.Fatal(err)
	}
	if info.Available {
		t.Fatal("nil client should be unavailable")
	}
}

func TestStorageFromStatVFS(t *testing.T) {
	info := storageFromStatVFS(&pkgsftp.StatVFS{
		Frsize: 4096,
		Blocks: 1000,
		Bavail: 250,
	})
	if !info.Available || !info.Estimated {
		t.Fatalf("want available estimated, got %+v", info)
	}
	if info.TotalBytes != 4096*1000 {
		t.Fatalf("total=%d", info.TotalBytes)
	}
	if info.FreeBytes != 4096*250 {
		t.Fatalf("free=%d", info.FreeBytes)
	}
	if info.UsedBytes != info.TotalBytes-info.FreeBytes {
		t.Fatalf("used=%d", info.UsedBytes)
	}
	if info.Source != "sftp.statvfs" {
		t.Fatalf("source=%q", info.Source)
	}
}

func TestStorageFromStatVFSInvalid(t *testing.T) {
	if storageFromStatVFS(nil).Available {
		t.Fatal("nil vfs")
	}
	if storageFromStatVFS(&pkgsftp.StatVFS{}).Available {
		t.Fatal("zero vfs")
	}
}

func TestParseDFPk(t *testing.T) {
	out := `Filesystem     1024-blocks      Used Available Capacity Mounted on
/dev/sda1           1000000    400000    600000      40% /data
`
	total, used, free, ok := parseDFPk(out)
	if !ok {
		t.Fatal("parse failed")
	}
	if total != 1000000*1024 || used != 400000*1024 || free != 600000*1024 {
		t.Fatalf("total=%d used=%d free=%d", total, used, free)
	}
}

func TestSafeRemoteDFPath(t *testing.T) {
	if !safeRemoteDFPath("/home/data") {
		t.Fatal("expected safe")
	}
	if safeRemoteDFPath("relative") || safeRemoteDFPath("/tmp/$(reboot)") || safeRemoteDFPath("/tmp/`id`") {
		t.Fatal("expected unsafe rejected")
	}
}
