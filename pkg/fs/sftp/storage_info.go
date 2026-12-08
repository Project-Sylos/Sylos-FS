// Copyright 2025 Sylos contributors
// SPDX-License-Identifier: MIT License

package sftp

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/Project-Sylos/Sylos-FS/pkg/types"
	pkgsftp "github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const opensshStatVFSExt = "statvfs@openssh.com"

// GetStorageInfo reports capacity for the volume containing path.
// Prefer OpenSSH StatVFS (filesystem totals). When that extension is missing,
// fall back to a remote `df -Pk` parse and mark Estimated=true. If neither
// works, returns UnavailableStorage (no invented numbers).
func (f *SftpFS) GetStorageInfo(ctx context.Context, path string) (types.StorageInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if f == nil || f.client == nil || f.client.SFTP() == nil {
		return types.UnavailableStorage(), nil
	}

	target := normalizeRemotePath(path)
	if target == "" || target == "root" {
		target = f.rootAbs
	}
	if target == "" {
		target = "/"
	}
	if f.rootAbs != "" {
		if ok, err := withinRoot(f.rootAbs, target); err != nil || !ok {
			target = f.rootAbs
		}
	}

	var info types.StorageInfo
	err := f.withClassifiedRetryCtx(ctx, "GetStorageInfo", func() error {
		cli := f.sftpClient()
		if _, ok := cli.HasExtension(opensshStatVFSExt); ok {
			vfs, err := cli.StatVFS(target)
			if err == nil {
				info = storageFromStatVFS(vfs)
				if info.Available {
					return nil
				}
			}
		}
		est, err := storageFromRemoteDF(f.client.SSH(), target)
		if err != nil || !est.Available {
			info = types.UnavailableStorage()
			return nil
		}
		info = est
		return nil
	})
	if err != nil {
		return types.UnavailableStorage(), err
	}
	return info, nil
}

func storageFromStatVFS(vfs *pkgsftp.StatVFS) types.StorageInfo {
	if vfs == nil || vfs.Frsize == 0 || vfs.Blocks == 0 {
		return types.UnavailableStorage()
	}
	total := mulBlockBytes(vfs.Frsize, vfs.Blocks)
	free := mulBlockBytes(vfs.Frsize, vfs.Bavail)
	if total <= 0 {
		return types.UnavailableStorage()
	}
	if free < 0 {
		free = 0
	}
	if free > total {
		free = total
	}
	return types.StorageInfo{
		Available:  true,
		TotalBytes: total,
		FreeBytes:  free,
		UsedBytes:  total - free,
		Source:     "sftp.statvfs",
		// Volume stats, not an SFTP account quota.
		Estimated: true,
	}
}

func mulBlockBytes(blockSize, blocks uint64) int64 {
	if blockSize == 0 || blocks == 0 {
		return 0
	}
	const maxInt64 = uint64(^uint64(0) >> 1)
	if blocks > maxInt64/blockSize {
		return 0
	}
	return int64(blockSize * blocks)
}

// storageFromRemoteDF runs `df -Pk` over the SSH session and parses 1K-block totals.
// Marked Estimated: shell df is a rough fallback when StatVFS is unavailable.
func storageFromRemoteDF(sshClient *ssh.Client, path string) (types.StorageInfo, error) {
	if sshClient == nil {
		return types.UnavailableStorage(), fmt.Errorf("sftp: no ssh client for df")
	}
	if !safeRemoteDFPath(path) {
		return types.UnavailableStorage(), fmt.Errorf("sftp: unsafe path for df: %q", path)
	}
	session, err := sshClient.NewSession()
	if err != nil {
		return types.UnavailableStorage(), err
	}
	defer session.Close()

	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr
	// -P: POSIX portable format; -k: 1024-byte blocks.
	cmd := "df -Pk -- " + shellSingleQuote(path)
	if err := session.Run(cmd); err != nil {
		return types.UnavailableStorage(), fmt.Errorf("sftp df: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	total, used, free, ok := parseDFPk(stdout.String())
	if !ok || total <= 0 {
		return types.UnavailableStorage(), fmt.Errorf("sftp df: could not parse output")
	}
	if free < 0 {
		free = 0
	}
	if used < 0 {
		used = total - free
		if used < 0 {
			used = 0
		}
	}
	return types.StorageInfo{
		Available:  true,
		TotalBytes: total,
		UsedBytes:  used,
		FreeBytes:  free,
		Source:     "sftp.df",
		Estimated:  true,
	}, nil
}

func safeRemoteDFPath(path string) bool {
	if path == "" || !strings.HasPrefix(path, "/") {
		return false
	}
	for _, r := range path {
		if r > unicode.MaxASCII || (!unicode.IsLetter(r) && !unicode.IsDigit(r) &&
			r != '/' && r != '.' && r != '_' && r != '-' && r != ' ') {
			return false
		}
	}
	return true
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func parseDFPk(out string) (total, used, free int64, ok bool) {
	lines := strings.Split(out, "\n")
	var dataLine string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "filesystem") {
			continue
		}
		dataLine = line
	}
	if dataLine == "" {
		return 0, 0, 0, false
	}
	fields := strings.Fields(dataLine)
	// Filesystem 1024-blocks Used Available Capacity Mounted on
	// Mounted-on may contain spaces; blocks/used/avail are fields 1-3 after fs name.
	if len(fields) < 4 {
		return 0, 0, 0, false
	}
	blocks1k, err1 := strconv.ParseInt(fields[1], 10, 64)
	used1k, err2 := strconv.ParseInt(fields[2], 10, 64)
	avail1k, err3 := strconv.ParseInt(fields[3], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || blocks1k <= 0 {
		return 0, 0, 0, false
	}
	const kib = int64(1024)
	return blocks1k * kib, used1k * kib, avail1k * kib, true
}
