// Package fsutil provides atomic file persistence helpers.
package fsutil

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// WriteFileAtomic writes data to path via a synced temporary file in the same
// directory and replaces path atomically while preserving existing file
// permissions (defaulting to 0600 for new files). When createBackup is true and
// path already exists, the previous contents are saved to path + ".bak".
func WriteFileAtomic(path string, data []byte, createBackup bool) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("target path must not be empty")
	}
	dir := filepath.Dir(path)
	tempPath, err := writeTempFile(dir, data)
	if err != nil {
		return err
	}
	defer os.Remove(tempPath)

	exists, err := syncTempPermissions(path, tempPath)
	if err != nil {
		return err
	}
	if !exists {
		if err := os.Rename(tempPath, path); err != nil {
			return fmt.Errorf("replace file: %w", err)
		}
		return nil
	}

	if runtime.GOOS == "windows" {
		return replaceExistingWindows(dir, path, tempPath, createBackup)
	}
	if createBackup {
		if err := copyFile(path, path+".bak"); err != nil {
			return fmt.Errorf("backup file: %w", err)
		}
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("replace file: %w", err)
	}
	return nil
}

func writeTempFile(dir string, data []byte) (string, error) {
	temp, err := os.CreateTemp(dir, ".atomic-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temporary file: %w", err)
	}
	tempPath := temp.Name()
	if _, err = temp.Write(data); err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(tempPath)
		return "", fmt.Errorf("write temporary file: %w", err)
	}
	return tempPath, nil
}

func syncTempPermissions(path, tempPath string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("stat target file: %w", err)
	}
	if err := os.Chmod(tempPath, info.Mode().Perm()); err != nil {
		return true, fmt.Errorf("set temporary file permissions: %w", err)
	}
	return true, nil
}

func replaceExistingWindows(dir, path, tempPath string, createBackup bool) error {
	backup := path + ".bak"
	oldBackupPath := ""
	if createBackup {
		var err error
		oldBackupPath, err = installWindowsBackup(dir, path, backup)
		if err != nil {
			return err
		}
	}
	restoreOldBackup := func() error {
		if oldBackupPath == "" {
			return nil
		}
		return restorePreviousBackup(oldBackupPath, backup)
	}

	oldTargetPath, err := reserveTempPath(dir, ".atomic-old-*.tmp")
	if err != nil {
		return errors.Join(fmt.Errorf("stage current file: %w", err), restoreOldBackup())
	}
	if err := os.Rename(path, oldTargetPath); err != nil {
		return errors.Join(fmt.Errorf("stage current file: %w", err), restoreOldBackup())
	}
	if err := os.Rename(tempPath, path); err != nil {
		rollbackErr := os.Rename(oldTargetPath, path)
		var backupErr error
		if rollbackErr == nil {
			backupErr = restoreOldBackup()
		}
		return errors.Join(fmt.Errorf("replace file: %w", err), rollbackErr, backupErr)
	}
	_ = os.Remove(oldTargetPath)
	if oldBackupPath != "" {
		_ = os.Remove(oldBackupPath)
	}
	return nil
}

func installWindowsBackup(dir, path, backup string) (string, error) {
	stage, err := os.CreateTemp(dir, ".atomic-backup-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temporary file backup: %w", err)
	}
	stagePath := stage.Name()
	defer os.Remove(stagePath)
	if err := stage.Close(); err != nil {
		return "", fmt.Errorf("create temporary file backup: %w", err)
	}
	if err := copyFile(path, stagePath); err != nil {
		return "", fmt.Errorf("write temporary file backup: %w", err)
	}

	oldBackupPath := ""
	if _, backupErr := os.Stat(backup); backupErr == nil {
		oldBackupPath, err = reserveTempPath(dir, ".atomic-backup-old-*.tmp")
		if err != nil {
			return "", fmt.Errorf("preserve file backup: %w", err)
		}
		if err := os.Rename(backup, oldBackupPath); err != nil {
			return "", fmt.Errorf("preserve file backup: %w", err)
		}
	} else if !os.IsNotExist(backupErr) {
		return "", fmt.Errorf("stat file backup: %w", backupErr)
	}

	if err := os.Rename(stagePath, backup); err != nil {
		var restoreErr error
		if oldBackupPath != "" {
			restoreErr = restorePreviousBackup(oldBackupPath, backup)
		}
		return "", errors.Join(fmt.Errorf("install file backup: %w", err), restoreErr)
	}
	return oldBackupPath, nil
}

func reserveTempPath(dir, pattern string) (string, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	p := f.Name()
	if closeErr := f.Close(); closeErr != nil {
		_ = os.Remove(p)
		return "", closeErr
	}
	if removeErr := os.Remove(p); removeErr != nil {
		return "", removeErr
	}
	return p, nil
}

func restorePreviousBackup(source, target string) error {
	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove current file backup: %w", err)
	}
	if err := os.Rename(source, target); err != nil {
		return fmt.Errorf("restore previous file backup: %w", err)
	}
	return nil
}

func copyFile(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	mode := os.FileMode(0o600)
	if info, statErr := in.Stat(); statErr == nil {
		mode = info.Mode().Perm()
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_ = out.Chmod(mode)
	_, copyErr := io.Copy(out, in)
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}
