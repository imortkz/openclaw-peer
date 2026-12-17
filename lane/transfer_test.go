package lane

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceTransferExecutor(t *testing.T) {
	parent := t.TempDir()
	workspace := filepath.Join(parent, "work")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(workspace, 0o700))
	must(os.WriteFile(filepath.Join(parent, "outside"), []byte("secret"), 0o600))
	must(os.WriteFile(filepath.Join(workspace, "input"), []byte("report"), 0o600))
	must(os.WriteFile(filepath.Join(workspace, "existing"), []byte("old"), 0o600))
	must(os.Symlink(parent, filepath.Join(workspace, "escape")))
	ctx := context.Background()
	w := &Wrapper{}
	if file, err := w.OpenTransferSource(ctx, "input"); err == nil {
		_ = file.Close()
		t.Fatal("unopened lane had a workspace")
	}
	w.workspace = workspace
	w.workspaceInfo, _ = os.Stat(workspace)
	src, err := w.OpenTransferSource(ctx, "input")
	must(err)
	buf, err := io.ReadAll(src)
	must(err)
	must(src.Verify())
	must(src.Close())
	if string(buf) != "report" {
		t.Fatalf("source: %q", buf)
	}
	for _, name := range []string{"../outside", "escape/outside", filepath.Join(parent, "outside")} {
		if file, err := w.OpenTransferSource(ctx, name); err == nil {
			_ = file.Close()
			t.Errorf("opened source outside lane: %s", name)
		}
	}
	for _, name := range []string{"../new", "escape/new"} {
		if dst, err := w.OpenTransferDestination(ctx, name, false); err == nil {
			_ = dst.Abort()
			t.Errorf("opened destination outside lane: %s", name)
		}
	}
	if dst, err := w.OpenTransferDestination(ctx, "existing", true); err == nil {
		_ = dst.Abort()
		t.Fatal("overwrite was permitted")
	}
	for _, name := range []string{"received", "existing"} {
		dst, err := w.OpenTransferDestination(ctx, name, false)
		must(err)
		_, err = dst.Write(buf)
		must(err)
		ok, err := dst.Commit()
		if name == "existing" {
			if ok || err == nil {
				t.Fatalf("replacement: %v, %v", ok, err)
			}
			must(dst.Abort())
		} else {
			must(err)
			if !ok {
				t.Fatal("not published")
			}
		}
	}
	for name, want := range map[string]string{"received": "report", "existing": "old"} {
		got, err := os.ReadFile(filepath.Join(workspace, name))
		must(err)
		if string(got) != want {
			t.Errorf("%s: %q want %q", name, got, want)
		}
	}
	entries, err := os.ReadDir(workspace)
	must(err)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".sessionbus-transfer-") {
			t.Errorf("leftover temp: %s", entry.Name())
		}
	}
	must(os.Rename(workspace, workspace+".old"))
	must(os.Mkdir(workspace, 0o700))
	must(os.WriteFile(filepath.Join(workspace, "input"), []byte("different"), 0o600))
	if _, err := w.OpenTransferSource(context.Background(), "input"); err == nil {
		t.Fatal("read replacement workspace")
	}
}
