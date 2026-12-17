package lane

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	kit "github.com/antst/sessionbus/bus/sdk/go"
)

var _ kit.TransferExecutor = (*Wrapper)(nil)

func insideTransferWorkspace(root, file string) bool {
	rel, err := filepath.Rel(root, file)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func scopedTransferPath(workspace, path string, source bool) (string, error) {
	if !filepath.IsAbs(workspace) {
		return "", errors.New("transfer workspace unavailable")
	}
	base := filepath.Base(path)
	if path == "" || strings.ContainsRune(path, 0) || strings.HasSuffix(path, string(filepath.Separator)) || base == "." || base == ".." {
		return "", errors.New("invalid transfer path")
	}
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", err
	}
	candidate := filepath.Clean(path)
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(workspace, candidate)
	}
	outside := errors.New("transfer path outside workspace")
	if !insideTransferWorkspace(workspace, candidate) && !insideTransferWorkspace(root, candidate) {
		return "", outside
	}
	target := candidate
	if !source {
		target = filepath.Dir(candidate)
	}
	actual, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	if !source {
		actual = filepath.Join(actual, base)
	}
	if !insideTransferWorkspace(root, actual) {
		return "", outside
	}
	return actual, nil
}

func (w *Wrapper) transferWorkspace() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.bridgeLost || w.nativeLost || w.closing != nil {
		return ""
	}
	if w.workspaceInfo == nil {
		return ""
	}
	current, err := os.Stat(w.workspace)
	if err != nil || !current.IsDir() || !os.SameFile(w.workspaceInfo, current) {
		w.workspaceInfo = nil
		return ""
	}
	return w.workspace
}

func (w *Wrapper) OpenTransferSource(ctx context.Context, path string) (kit.TransferSource, error) {
	actual, err := scopedTransferPath(w.transferWorkspace(), path, true)
	if err != nil {
		return nil, err
	}
	return (kit.FilesystemTransferExecutor{}).OpenTransferSource(ctx, actual)
}

func (w *Wrapper) OpenTransferDestination(ctx context.Context, path string, overwrite bool) (kit.TransferDestination, error) {
	if overwrite {
		return nil, errors.New("OpenClaw transfers do not overwrite")
	}
	actual, err := scopedTransferPath(w.transferWorkspace(), path, false)
	if err != nil {
		return nil, err
	}
	dst, err := (kit.FilesystemTransferExecutor{}).OpenTransferDestination(ctx, actual, false)
	if err != nil {
		return nil, err
	}
	return checkedTransferDestination{TransferDestination: dst, check: func() error {
		current, err := scopedTransferPath(w.transferWorkspace(), path, false)
		if err == nil && current != actual {
			err = errors.New("transfer destination changed")
		}
		return err
	}}, nil
}

type checkedTransferDestination struct {
	kit.TransferDestination
	check func() error
}

func (d checkedTransferDestination) Commit() (bool, error) {
	if err := d.check(); err != nil {
		return false, err
	}
	return d.TransferDestination.Commit()
}
